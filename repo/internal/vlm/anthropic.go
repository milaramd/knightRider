package vlm

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Anthropic talks to the Claude Messages API with plain net/http.
//
// Wire format checked against platform.claude.com docs on 2026-11-28:
//   - POST /v1/messages, headers x-api-key, anthropic-version, content-type.
//   - Structured outputs: "output_config": {"format": {"type": "json_schema",
//     "schema": {...}}} — stable, no beta header. Every object in the schema
//     must have additionalProperties:false; minimum/maximum/minLength/oneOf are
//     NOT supported (400), so range checks live in Go, not in the schema.
//   - anthropic-version 2026-10-21 rejects temperature/top_p/top_k with 400:
//     we never send them.
//   - Image block: {"type":"image","source":{"type":"base64","media_type":...,"data":...}}.
type Anthropic struct {
	BaseURL    string // default https://api.anthropic.com
	APIKey     string
	ModelID    string // default DefaultAnthropicModel
	APIVersion string // default DefaultAnthropicVersion
	HTTP       *http.Client
}

const (
	// DefaultAnthropicModel: Sonnet is the speed/quality middle; switch with
	// RODI_VLM_MODEL=claude-opus-5-5 (better reader, 2x price) or
	// claude-haiku-5-5 (cheapest). Verify the id on the day: the Models API
	// (GET /v1/models) lists what the key can use.
	DefaultAnthropicModel   = "claude-sonnet-5-5"
	DefaultAnthropicVersion = "2026-10-21"
	DefaultAnthropicBaseURL = "https://api.anthropic.com"
)

func (a *Anthropic) Name() string { return "anthropic" }

func (a *Anthropic) Model() string {
	if a.ModelID == "" {
		return DefaultAnthropicModel
	}
	return a.ModelID
}

type anthContent struct {
	Type   string      `json:"type"`
	Text   string      `json:"text,omitempty"`
	Source *anthImgSrc `json:"source,omitempty"`
}

type anthImgSrc struct {
	Type      string `json:"type"`
	MediaType string `json:"media_type"`
	Data      string `json:"data"`
}

type anthMessage struct {
	Role    string        `json:"role"`
	Content []anthContent `json:"content"`
}

type anthRequest struct {
	Model        string         `json:"model"`
	MaxTokens    int            `json:"max_tokens"`
	System       string         `json:"system,omitempty"`
	Messages     []anthMessage  `json:"messages"`
	OutputConfig map[string]any `json:"output_config"`
}

type anthResponse struct {
	ID         string `json:"id"`
	Model      string `json:"model"`
	StopReason string `json:"stop_reason"`
	Content    []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
	Usage struct {
		InputTokens  int `json:"input_tokens"`
		OutputTokens int `json:"output_tokens"`
	} `json:"usage"`
	Error *struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	} `json:"error"`
}

// BuildBody is exported for tests and for the fixture recorder.
func (a *Anthropic) BuildBody(req Request) ([]byte, error) {
	content := make([]anthContent, 0, 2*len(req.Images)+1)
	for _, im := range req.Images {
		if im.Label != "" {
			content = append(content, anthContent{Type: "text", Text: im.Label})
		}
		content = append(content, anthContent{Type: "image", Source: &anthImgSrc{
			Type: "base64", MediaType: im.MediaType, Data: base64.StdEncoding.EncodeToString(im.Data),
		}})
	}
	content = append(content, anthContent{Type: "text", Text: req.Prompt})
	maxTok := req.MaxTokens
	if maxTok <= 0 {
		// Thinking is adaptive (always on for Opus 5.5) and counts against
		// max_tokens; leave generous headroom over the ~300-token JSON.
		maxTok = 4096
	}
	body := anthRequest{
		Model:     a.Model(),
		MaxTokens: maxTok,
		System:    req.System,
		Messages:  []anthMessage{{Role: "user", Content: content}},
		OutputConfig: map[string]any{
			"format": map[string]any{"type": "json_schema", "schema": req.Schema},
		},
	}
	return json.Marshal(body)
}

func (a *Anthropic) Extract(ctx context.Context, req Request) (*Response, error) {
	if a.APIKey == "" {
		return nil, fmt.Errorf("anthropic: no API key (ANTHROPIC_API_KEY)")
	}
	body, err := a.BuildBody(req)
	if err != nil {
		return nil, err
	}
	base := a.BaseURL
	if base == "" {
		base = DefaultAnthropicBaseURL
	}
	ver := a.APIVersion
	if ver == "" {
		ver = DefaultAnthropicVersion
	}
	hreq, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(base, "/")+"/v1/messages", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	hreq.Header.Set("content-type", "application/json")
	hreq.Header.Set("x-api-key", a.APIKey)
	hreq.Header.Set("anthropic-version", ver)
	hc := a.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 120 * time.Second}
	}
	t0 := time.Now()
	resp, err := doWithRetry(ctx, hc, hreq, body)
	if err != nil {
		return nil, fmt.Errorf("anthropic: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, fmt.Errorf("anthropic: read: %w", err)
	}
	var ar anthResponse
	if err := json.Unmarshal(raw, &ar); err != nil {
		return nil, fmt.Errorf("anthropic: HTTP %d, undecodable body %q", resp.StatusCode, truncate(string(raw), 200))
	}
	if resp.StatusCode/100 != 2 {
		msg := truncate(string(raw), 300)
		if ar.Error != nil {
			msg = ar.Error.Type + ": " + ar.Error.Message
		}
		return nil, fmt.Errorf("anthropic: HTTP %d: %s", resp.StatusCode, msg)
	}
	out := &Response{
		Provider: a.Name(), Model: ar.Model, StopReason: ar.StopReason,
		Usage:     Usage{InputTokens: ar.Usage.InputTokens, OutputTokens: ar.Usage.OutputTokens},
		LatencyMS: time.Since(t0).Milliseconds(),
	}
	switch ar.StopReason {
	case "refusal":
		return out, ErrRefused
	case "max_tokens":
		return out, ErrTruncated
	}
	var text strings.Builder
	for _, c := range ar.Content { // skip thinking blocks; JSON lives in text blocks
		if c.Type == "text" {
			text.WriteString(c.Text)
		}
	}
	js, err := ExtractJSONObject(text.String())
	if err != nil {
		return out, err
	}
	out.JSON = js
	return out, nil
}

// doWithRetry retries 429/5xx/529 (overloaded) twice with backoff. The body
// is re-sent from the byte slice.
func doWithRetry(ctx context.Context, hc *http.Client, req *http.Request, body []byte) (*http.Response, error) {
	var last error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(time.Duration(attempt*attempt) * 800 * time.Millisecond):
			}
			req.Body = io.NopCloser(bytes.NewReader(body))
		}
		resp, err := hc.Do(req)
		if err != nil {
			last = err
			continue
		}
		if resp.StatusCode == 429 || resp.StatusCode >= 500 {
			b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
			resp.Body.Close()
			last = fmt.Errorf("HTTP %d: %s", resp.StatusCode, bytes.TrimSpace(b))
			continue
		}
		return resp, nil
	}
	return nil, last
}
