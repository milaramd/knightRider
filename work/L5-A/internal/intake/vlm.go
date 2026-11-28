package intake

// VLM stage (option A): Anthropic Messages API over plain net/http.
//
// Strict JSON: every request declares exactly one tool with a JSON Schema and
// forces it with tool_choice, so the answer is a tool_use block whose `input`
// is an object of that schema. Go then re-validates every field (enums, ranges)
// and drops invalid items — the model output is never trusted as-is.
//
// Layers:
//   ToolCaller   raw "send images + prompt, get tool input JSON"
//     anthropicCaller  real HTTP (only when RODI_USE_CLOUD=1 and ANTHROPIC_API_KEY set)
//     cacheCaller      record/replay by request hash (RODI_REPLAY=1 = cache only, for the demo)
//     MockCaller       func-backed, for tests and the offline oracle run
//   ClaudeVLM    prompts + schemas + validation on top of any ToolCaller

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ---------- raw tool calls ----------

type ToolImage struct {
	Label string // e.g. "frame 3 (t=12.5s)"; sent as a text block before the image
	JPEG  []byte
}

type ToolRequest struct {
	Tool        string
	Description string
	Schema      map[string]any
	System      string
	Prompt      string
	Images      []ToolImage
	MaxTokens   int
}

type ToolCaller interface {
	CallTool(ctx context.Context, req ToolRequest) (json.RawMessage, error)
}

// ErrNoVLM means proposals are disabled (no RODI_USE_CLOUD, no replay, no mock).
var ErrNoVLM = errors.New("no VLM configured (set RODI_USE_CLOUD=1 + ANTHROPIC_API_KEY, or RODI_REPLAY=1)")

// DefaultModel is overridable with RODI_VLM_MODEL. Verify the id against the
// current Anthropic model list before the event.
const DefaultModel = "claude-sonnet-4-5"

type anthropicCaller struct {
	Key, Model, BaseURL string
	HTTP                *http.Client
}

func NewAnthropicCaller(key, model string) ToolCaller {
	if model == "" {
		model = DefaultModel
	}
	base := os.Getenv("ANTHROPIC_BASE_URL")
	if base == "" {
		base = "https://api.anthropic.com"
	}
	return &anthropicCaller{Key: key, Model: model, BaseURL: strings.TrimRight(base, "/"), HTTP: &http.Client{Timeout: 120 * time.Second}}
}

type msgContent struct {
	Type   string         `json:"type"`
	Text   string         `json:"text,omitempty"`
	Source *imageSource   `json:"source,omitempty"`
	Name   string         `json:"name,omitempty"`
	Input  map[string]any `json:"input,omitempty"`
}

type imageSource struct {
	Type      string `json:"type"`
	MediaType string `json:"media_type"`
	Data      string `json:"data"`
}

func (a *anthropicCaller) CallTool(ctx context.Context, req ToolRequest) (json.RawMessage, error) {
	var content []msgContent
	for _, im := range req.Images {
		if im.Label != "" {
			content = append(content, msgContent{Type: "text", Text: im.Label})
		}
		content = append(content, msgContent{Type: "image", Source: &imageSource{Type: "base64", MediaType: "image/jpeg", Data: base64.StdEncoding.EncodeToString(im.JPEG)}})
	}
	content = append(content, msgContent{Type: "text", Text: req.Prompt})
	maxTok := req.MaxTokens
	if maxTok == 0 {
		maxTok = 4096
	}
	body := map[string]any{
		"model":       a.Model,
		"max_tokens":  maxTok,
		"temperature": 0,
		"system":      req.System,
		"messages":    []any{map[string]any{"role": "user", "content": content}},
		"tools":       []any{map[string]any{"name": req.Tool, "description": req.Description, "input_schema": req.Schema}},
		"tool_choice": map[string]any{"type": "tool", "name": req.Tool},
	}
	b, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	var lastErr error
	for attempt := 0; attempt < 4; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(time.Duration(1<<attempt) * time.Second):
			}
		}
		hr, err := http.NewRequestWithContext(ctx, http.MethodPost, a.BaseURL+"/v1/messages", bytes.NewReader(b))
		if err != nil {
			return nil, err
		}
		hr.Header.Set("x-api-key", a.Key)
		hr.Header.Set("anthropic-version", "2023-06-01")
		hr.Header.Set("content-type", "application/json")
		resp, err := a.HTTP.Do(hr)
		if err != nil {
			lastErr = err
			continue
		}
		rb, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		resp.Body.Close()
		if resp.StatusCode == 429 || resp.StatusCode == 529 || resp.StatusCode >= 500 {
			lastErr = fmt.Errorf("anthropic %d: %s", resp.StatusCode, truncate(string(rb), 300))
			continue
		}
		if resp.StatusCode != 200 {
			return nil, fmt.Errorf("anthropic %d: %s", resp.StatusCode, truncate(string(rb), 500))
		}
		return extractToolInput(rb, req.Tool)
	}
	return nil, lastErr
}

// extractToolInput pulls the forced tool_use input out of a Messages response.
func extractToolInput(body []byte, tool string) (json.RawMessage, error) {
	var r struct {
		Content []struct {
			Type  string          `json:"type"`
			Name  string          `json:"name"`
			Input json.RawMessage `json:"input"`
		} `json:"content"`
		StopReason string `json:"stop_reason"`
	}
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, fmt.Errorf("anthropic response: %w", err)
	}
	for _, c := range r.Content {
		if c.Type == "tool_use" && c.Name == tool {
			return c.Input, nil
		}
	}
	return nil, fmt.Errorf("anthropic: no %s tool_use block (stop_reason=%s)", tool, r.StopReason)
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n] + "…"
	}
	return s
}

// ---------- record / replay ----------

type cacheCaller struct {
	Inner      ToolCaller // nil in replay-only mode
	Dir        string
	ReplayOnly bool
	Model      string
}

// NewCacheCaller wraps inner: hits are served from dir, misses go to inner and
// are recorded. With inner == nil every miss is an error (RODI_REPLAY=1).
func NewCacheCaller(inner ToolCaller, dir, model string) ToolCaller {
	return &cacheCaller{Inner: inner, Dir: dir, ReplayOnly: inner == nil, Model: model}
}

func requestKey(model string, req ToolRequest) string {
	h := sha256.New()
	sch, _ := json.Marshal(req.Schema)
	fmt.Fprintf(h, "%s\x00%s\x00%s\x00%s\x00%s\x00", model, req.Tool, sch, req.System, req.Prompt)
	for _, im := range req.Images {
		ih := sha256.Sum256(im.JPEG)
		fmt.Fprintf(h, "%s\x00%x\x00", im.Label, ih)
	}
	return hex.EncodeToString(h.Sum(nil))[:32]
}

func (c *cacheCaller) CallTool(ctx context.Context, req ToolRequest) (json.RawMessage, error) {
	key := requestKey(c.Model, req)
	p := filepath.Join(c.Dir, req.Tool, key+".json")
	if b, err := os.ReadFile(p); err == nil {
		return b, nil
	}
	if c.ReplayOnly {
		return nil, fmt.Errorf("replay miss %s/%s (record it once with RODI_USE_CLOUD=1)", req.Tool, key)
	}
	out, err := c.Inner.CallTool(ctx, req)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err == nil {
		_ = os.WriteFile(p, out, 0o644)
	}
	return out, nil
}

// MockCaller answers from a function (tests, oracle run). Calls are recorded.
type MockCaller struct {
	Fn    func(req ToolRequest) (any, error)
	Calls []ToolRequest
}

func (m *MockCaller) CallTool(ctx context.Context, req ToolRequest) (json.RawMessage, error) {
	m.Calls = append(m.Calls, req)
	v, err := m.Fn(req)
	if err != nil {
		return nil, err
	}
	return json.Marshal(v)
}

// CallerFromEnv applies the gating rules:
//
//	RODI_REPLAY=1                          -> cache only (no network), dir RODI_VLM_CACHE
//	RODI_USE_CLOUD=1 + ANTHROPIC_API_KEY   -> Anthropic, recorded into the cache
//	otherwise                              -> nil (no AI proposals; manual flow)
func CallerFromEnv(useCloud bool) (ToolCaller, string) {
	model := os.Getenv("RODI_VLM_MODEL")
	if model == "" {
		model = DefaultModel
	}
	dir := os.Getenv("RODI_VLM_CACHE")
	if dir == "" {
		dir = "data/vlm-cache"
	}
	if os.Getenv("RODI_REPLAY") == "1" {
		return NewCacheCaller(nil, dir, model), "replay:" + model
	}
	key := os.Getenv("ANTHROPIC_API_KEY")
	if useCloud && key != "" {
		return NewCacheCaller(NewAnthropicCaller(key, model), dir, model), "anthropic:" + model
	}
	return nil, ""
}
