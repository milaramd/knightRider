// Package vlm is a minimal, dependency-free client for vision-language models
// that can be forced to answer in a JSON schema. Two wire protocols:
//
//   - Anthropic Messages API (POST {base}/v1/messages, output_config.format
//     json_schema). Hosted => only enabled with RODI_USE_CLOUD=1.
//   - OpenAI-compatible chat completions (POST {base}/v1/chat/completions,
//     response_format json_schema). Used for a LOCAL Qwen-VL served by
//     llama-server or ollama on the laptop GPU. Not "cloud": no gate needed.
//
// Everything is behind the Provider interface so callers can be tested with
// httptest servers, recorded fixtures (Recorder/Replayer) or an in-memory fake.
// The package knows nothing about tyres.
package vlm

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// Image is one image part of a request. Data is already encoded (JPEG/PNG).
type Image struct {
	Label     string `json:"label"`      // shown to the model before the image, e.g. "IMAGE 2: zoom crop"
	MediaType string `json:"media_type"` // image/jpeg | image/png
	Data      []byte `json:"-"`
}

// Request is a single-turn extraction request.
type Request struct {
	System     string  // system prompt (rules)
	Prompt     string  // user text after the images
	Images     []Image // in order
	SchemaName string  // e.g. "tyre_sidewall_v1"
	Schema     any     // JSON Schema: map or json.RawMessage (keeps property order; additionalProperties:false everywhere)
	MaxTokens  int     // 0 => provider default
}

// Usage is token accounting when the provider reports it.
type Usage struct {
	InputTokens  int `json:"input_tokens"`
	OutputTokens int `json:"output_tokens"`
}

// Response carries the raw JSON object the model produced (already extracted
// from the provider envelope) plus metadata for audit / fixtures.
type Response struct {
	Provider   string          `json:"provider"`
	Model      string          `json:"model"`
	JSON       json.RawMessage `json:"json"`
	StopReason string          `json:"stop_reason"`
	Usage      Usage           `json:"usage"`
	LatencyMS  int64           `json:"latency_ms"`
	RequestKey string          `json:"request_key"`
}

// Provider is implemented by every backend (and by test fakes).
type Provider interface {
	Name() string  // "anthropic" | "openai-compat" | "replay" | ...
	Model() string // model id actually requested
	Extract(ctx context.Context, req Request) (*Response, error)
}

var (
	// ErrRefused: the model declined (stop_reason "refusal") – treat as "no answer".
	ErrRefused = errors.New("vlm: model refused")
	// ErrTruncated: hit max_tokens before closing the JSON – treat as "no answer".
	ErrTruncated = errors.New("vlm: output truncated (max_tokens)")
	// ErrNoFixture: replay mode and no recorded response for this request.
	ErrNoFixture = errors.New("vlm: no recorded fixture for request")
)

// RequestKey is a stable content hash of everything that determines the answer
// (model, prompts, schema, image bytes). Used as fixture file name.
func RequestKey(model string, req Request) string {
	h := sha256.New()
	fmt.Fprintf(h, "model=%s\nsystem=%s\nprompt=%s\nschema=%s\n", model, req.System, req.Prompt, canonicalJSON(req.Schema))
	for _, im := range req.Images {
		s := sha256.Sum256(im.Data)
		fmt.Fprintf(h, "img=%s|%s|%x\n", im.Label, im.MediaType, s)
	}
	return hex.EncodeToString(h.Sum(nil))[:24]
}

func canonicalJSON(v any) string {
	// encoding/json sorts map keys, which is all the canonicalisation we need.
	b, _ := json.Marshal(v)
	return string(b)
}

// ExtractJSONObject returns the first top-level {...} object in s. Local models
// sometimes wrap JSON in ``` fences or add a sentence despite the schema.
func ExtractJSONObject(s string) (json.RawMessage, error) {
	s = strings.TrimSpace(s)
	start := strings.IndexByte(s, '{')
	if start < 0 {
		return nil, fmt.Errorf("vlm: no JSON object in output %q", truncate(s, 120))
	}
	depth, inStr, esc := 0, false, false
	for i := start; i < len(s); i++ {
		c := s[i]
		switch {
		case esc:
			esc = false
		case c == '\\' && inStr:
			esc = true
		case c == '"':
			inStr = !inStr
		case inStr:
		case c == '{':
			depth++
		case c == '}':
			depth--
			if depth == 0 {
				raw := json.RawMessage(s[start : i+1])
				if !json.Valid(raw) {
					return nil, fmt.Errorf("vlm: invalid JSON object %q", truncate(string(raw), 120))
				}
				return raw, nil
			}
		}
	}
	return nil, fmt.Errorf("vlm: unterminated JSON object %q", truncate(s, 120))
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
