package explain

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// Rephraser makes a templated sentence sound more natural. It may NOT decide
// content: whatever it returns goes through Check (guard.go) and is dropped on
// any violation. Implementations must be safe to call concurrently.
type Rephraser interface {
	Rephrase(ctx context.Context, lang, text string) (string, error)
}

// RephraseAudit records one attempt, for the debug view / README evidence.
type RephraseAudit struct {
	Code      string   `json:"code"`
	Lang      string   `json:"lang"`
	Template  string   `json:"template"`
	Candidate string   `json:"candidate,omitempty"`
	Accepted  bool     `json:"accepted"`
	Reasons   []string `json:"reasons,omitempty"`
	Error     string   `json:"error,omitempty"`
}

// ConstrainedRephrase returns the rephrase if it passes the post-filter,
// otherwise the original template text. It never fails.
func ConstrainedRephrase(ctx context.Context, r Rephraser, lang, code, text string) (string, RephraseAudit) {
	a := RephraseAudit{Code: code, Lang: lang, Template: text}
	if r == nil {
		return text, a
	}
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cand, err := r.Rephrase(cctx, lang, text)
	if err != nil {
		a.Error = err.Error()
		return text, a
	}
	a.Candidate = cand
	v := Check(lang, text, cand)
	a.Accepted, a.Reasons = v.OK, v.Reasons
	if !v.OK {
		return text, a
	}
	return strings.TrimSpace(cand), a
}

// ---------- OpenAI-compatible chat client (Ollama, llama.cpp server, vLLM,
// or a hosted API). Disabled unless RODI_LLM_URL is set. ----------

type ChatRephraser struct {
	URL    string // base, e.g. http://127.0.0.1:11434/v1 (Ollama) — POST {URL}/chat/completions
	Model  string // e.g. "qwen2.5:7b-instruct"
	APIKey string
	HTTP   *http.Client
}

// RephraserFromEnv returns nil (LLM disabled) unless RODI_LLM_URL is set.
// RODI_LLM_MODEL, RODI_LLM_KEY optional. Declare any hosted API in the README.
func RephraserFromEnv() Rephraser {
	u := os.Getenv("RODI_LLM_URL")
	if u == "" {
		return nil
	}
	m := os.Getenv("RODI_LLM_MODEL")
	if m == "" {
		m = "qwen2.5:7b-instruct"
	}
	return &ChatRephraser{URL: strings.TrimRight(u, "/"), Model: m, APIKey: os.Getenv("RODI_LLM_KEY"), HTTP: &http.Client{Timeout: 30 * time.Second}}
}

const systemPromptES = `Reescribe la frase para un cliente de taller, en español, más natural y amable.
Reglas estrictas: conserva TODOS los números exactamente como están (mismas cifras, misma coma decimal, mismas unidades);
no añadas números, marcas, precios, consejos, causas ni advertencias nuevas; no quites ninguna recomendación ni negación;
mantén las palabras "Estimación" y "no es una medida" si aparecen. Responde solo con la frase.`

const systemPromptCA = `Reescriu la frase per a un client de taller, en català, més natural i amable.
Regles estrictes: conserva TOTS els números exactament (mateixes xifres, mateixa coma decimal, mateixes unitats);
no hi afegeixis números, marques, preus, consells, causes ni advertències noves; no treguis cap recomanació ni negació;
mantén les paraules "Estimació" i "no és una mesura" si hi apareixen. Respon només amb la frase.`

func (c *ChatRephraser) Rephrase(ctx context.Context, lang, text string) (string, error) {
	sys := systemPromptES
	if lang == "ca" {
		sys = systemPromptCA
	}
	body, _ := json.Marshal(map[string]any{
		"model":       c.Model,
		"temperature": 0.2,
		"messages": []map[string]string{
			{"role": "system", "content": sys},
			{"role": "user", "content": text},
		},
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.URL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.APIKey)
	}
	hc := c.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode/100 != 2 {
		return "", fmt.Errorf("llm: %s: %s", resp.Status, strings.TrimSpace(string(b)))
	}
	var out struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(b, &out); err != nil {
		return "", fmt.Errorf("llm: bad json: %w", err)
	}
	if len(out.Choices) == 0 {
		return "", fmt.Errorf("llm: no choices")
	}
	return strings.Trim(strings.TrimSpace(out.Choices[0].Message.Content), "\"«»"), nil
}

// MapRephraser is a deterministic mock: returns M[text] (or text unchanged).
// Used by tests and by the demo to show the post-filter rejecting outputs.
type MapRephraser map[string]string

func (m MapRephraser) Rephrase(_ context.Context, _ string, text string) (string, error) {
	if v, ok := m[text]; ok {
		return v, nil
	}
	return text, nil
}

// FuncRephraser adapts a function.
type FuncRephraser func(ctx context.Context, lang, text string) (string, error)

func (f FuncRephraser) Rephrase(ctx context.Context, lang, text string) (string, error) {
	return f(ctx, lang, text)
}
