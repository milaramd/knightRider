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

// OpenAICompat talks to an OpenAI-compatible /v1/chat/completions endpoint.
// Target: a LOCAL Qwen-VL on the laptop GPU (8 GB VRAM):
//
//	ollama:       ollama pull qwen3-vl:8b      -> BaseURL http://127.0.0.1:11434
//	llama-server: llama-server -m Qwen3-VL-8B-Instruct-Q4_K_M.gguf \
//	                --mmproj mmproj-Qwen3-VL-8B-Instruct-f16.gguf -ngl 99 -c 8192 --port 8081
//	              -> BaseURL http://127.0.0.1:8081
//
// Images go as base64 data URIs (ollama does not fetch image URLs). The schema
// goes in response_format {type: json_schema}; llama-server turns it into a
// grammar. If the server rejects json_schema (HTTP 400) we retry once with
// {type: json_object} and the schema pasted into the prompt. The Go side
// validates the result strictly either way.
type OpenAICompat struct {
	BaseURL string // e.g. http://127.0.0.1:11434 (no /v1)
	APIKey  string // optional ("ollama" ignores it)
	ModelID string
	HTTP    *http.Client
}

func (o *OpenAICompat) Name() string  { return "openai-compat" }
func (o *OpenAICompat) Model() string { return o.ModelID }

type oaPart struct {
	Type     string      `json:"type"`
	Text     string      `json:"text,omitempty"`
	ImageURL *oaImageURL `json:"image_url,omitempty"`
}

type oaImageURL struct {
	URL string `json:"url"`
}

type oaMessage struct {
	Role    string `json:"role"`
	Content any    `json:"content"` // string | []oaPart
}

type oaRequest struct {
	Model          string         `json:"model"`
	Messages       []oaMessage    `json:"messages"`
	MaxTokens      int            `json:"max_tokens,omitempty"`
	Temperature    float64        `json:"temperature"`
	Seed           int            `json:"seed"`
	ResponseFormat map[string]any `json:"response_format,omitempty"`
}

type oaResponse struct {
	Model   string `json:"model"`
	Choices []struct {
		FinishReason string `json:"finish_reason"`
		Message      struct {
			Content string `json:"content"`
		} `json:"message"`
	} `json:"choices"`
	Usage struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
	} `json:"usage"`
}

func (o *OpenAICompat) BuildBody(req Request, jsonSchemaMode bool) ([]byte, error) {
	parts := make([]oaPart, 0, 2*len(req.Images)+1)
	for _, im := range req.Images {
		if im.Label != "" {
			parts = append(parts, oaPart{Type: "text", Text: im.Label})
		}
		parts = append(parts, oaPart{Type: "image_url", ImageURL: &oaImageURL{
			URL: "data:" + im.MediaType + ";base64," + base64.StdEncoding.EncodeToString(im.Data),
		}})
	}
	prompt := req.Prompt
	var rf map[string]any
	if jsonSchemaMode {
		name := req.SchemaName
		if name == "" {
			name = "answer"
		}
		rf = map[string]any{"type": "json_schema", "json_schema": map[string]any{"name": name, "strict": true, "schema": req.Schema}}
	} else {
		sb, _ := json.Marshal(req.Schema)
		prompt += "\n\nAnswer with ONE JSON object only, matching this JSON Schema:\n" + string(sb)
		rf = map[string]any{"type": "json_object"}
	}
	parts = append(parts, oaPart{Type: "text", Text: prompt})
	msgs := []oaMessage{}
	if req.System != "" {
		msgs = append(msgs, oaMessage{Role: "system", Content: req.System})
	}
	msgs = append(msgs, oaMessage{Role: "user", Content: parts})
	maxTok := req.MaxTokens
	if maxTok <= 0 {
		maxTok = 1024
	}
	return json.Marshal(oaRequest{Model: o.ModelID, Messages: msgs, MaxTokens: maxTok, Temperature: 0, Seed: 1, ResponseFormat: rf})
}

func (o *OpenAICompat) Extract(ctx context.Context, req Request) (*Response, error) {
	if o.BaseURL == "" || o.ModelID == "" {
		return nil, fmt.Errorf("openai-compat: RODI_VLM_URL and RODI_VLM_MODEL are required")
	}
	resp, err := o.call(ctx, req, true)
	if err != nil && strings.Contains(err.Error(), "HTTP 400") {
		resp, err = o.call(ctx, req, false)
	}
	return resp, err
}

func (o *OpenAICompat) call(ctx context.Context, req Request, schemaMode bool) (*Response, error) {
	body, err := o.BuildBody(req, schemaMode)
	if err != nil {
		return nil, err
	}
	hreq, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(o.BaseURL, "/")+"/v1/chat/completions", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	hreq.Header.Set("content-type", "application/json")
	if o.APIKey != "" {
		hreq.Header.Set("authorization", "Bearer "+o.APIKey)
	}
	hc := o.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 180 * time.Second} // cold model load on first call
	}
	t0 := time.Now()
	resp, err := doWithRetry(ctx, hc, hreq, body)
	if err != nil {
		return nil, fmt.Errorf("openai-compat: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode/100 != 2 {
		return nil, fmt.Errorf("openai-compat: HTTP %d: %s", resp.StatusCode, truncate(string(bytes.TrimSpace(raw)), 300))
	}
	var or oaResponse
	if err := json.Unmarshal(raw, &or); err != nil {
		return nil, fmt.Errorf("openai-compat: undecodable body %q", truncate(string(raw), 200))
	}
	if len(or.Choices) == 0 {
		return nil, fmt.Errorf("openai-compat: no choices")
	}
	ch := or.Choices[0]
	out := &Response{
		Provider: o.Name(), Model: firstNonEmpty(or.Model, o.ModelID), StopReason: ch.FinishReason,
		Usage:     Usage{InputTokens: or.Usage.PromptTokens, OutputTokens: or.Usage.CompletionTokens},
		LatencyMS: time.Since(t0).Milliseconds(),
	}
	if ch.FinishReason == "length" {
		return out, ErrTruncated
	}
	js, err := ExtractJSONObject(stripThink(ch.Message.Content))
	if err != nil {
		return out, err
	}
	out.JSON = js
	return out, nil
}

// stripThink drops a leading <think>…</think> block (Qwen "thinking" variants).
func stripThink(s string) string {
	if i := strings.Index(s, "</think>"); i >= 0 && strings.Contains(s[:i], "<think>") {
		return s[i+len("</think>"):]
	}
	return s
}

func firstNonEmpty(xs ...string) string {
	for _, x := range xs {
		if x != "" {
			return x
		}
	}
	return ""
}
