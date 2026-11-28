package vlm

import (
	"fmt"
	"os"
)

// Env variables (all optional; nothing set => no VLM, OCR-only path):
//
//	RODI_USE_CLOUD=1          allow hosted providers (Anthropic). Without it a
//	                          hosted provider is never constructed, even if a key exists.
//	RODI_VLM_PROVIDER         anthropic | openai-compat | replay | none
//	                          default: anthropic if RODI_USE_CLOUD=1, else none.
//	ANTHROPIC_API_KEY         key for anthropic
//	RODI_VLM_MODEL            model id (anthropic default claude-sonnet-5-5;
//	                          openai-compat e.g. qwen3-vl:8b)
//	RODI_VLM_URL              base URL (anthropic: override for mocks;
//	                          openai-compat: http://127.0.0.1:11434 for ollama)
//	RODI_VLM_API_VERSION      anthropic-version header (default 2026-10-21)
//	RODI_VLM_RECORD=DIR       write every exchange to DIR (fixtures)
//	RODI_VLM_REPLAY=DIR       answer only from fixtures in DIR (provider=replay)
type Config struct {
	UseCloud   bool
	Provider   string
	Model      string
	URL        string
	APIKey     string
	APIVersion string
	RecordDir  string
	ReplayDir  string
}

func ConfigFromEnv() Config {
	c := Config{
		UseCloud:   os.Getenv("RODI_USE_CLOUD") == "1",
		Provider:   os.Getenv("RODI_VLM_PROVIDER"),
		Model:      os.Getenv("RODI_VLM_MODEL"),
		URL:        os.Getenv("RODI_VLM_URL"),
		APIKey:     os.Getenv("ANTHROPIC_API_KEY"),
		APIVersion: os.Getenv("RODI_VLM_API_VERSION"),
		RecordDir:  os.Getenv("RODI_VLM_RECORD"),
		ReplayDir:  os.Getenv("RODI_VLM_REPLAY"),
	}
	if c.Provider == "" {
		switch {
		case c.ReplayDir != "":
			c.Provider = "replay"
		case c.UseCloud:
			c.Provider = "anthropic"
		default:
			c.Provider = "none"
		}
	}
	return c
}

// New builds the provider. Returns (nil, nil) when no VLM is configured.
// A hosted provider without RODI_USE_CLOUD=1 is an error, not a silent call.
func New(c Config) (Provider, error) {
	var p Provider
	switch c.Provider {
	case "", "none":
		return nil, nil
	case "anthropic":
		if !c.UseCloud {
			return nil, fmt.Errorf("vlm: provider anthropic is hosted; set RODI_USE_CLOUD=1 to allow it")
		}
		if c.APIKey == "" {
			return nil, fmt.Errorf("vlm: ANTHROPIC_API_KEY not set")
		}
		p = &Anthropic{BaseURL: c.URL, APIKey: c.APIKey, ModelID: c.Model, APIVersion: c.APIVersion}
	case "openai-compat", "openai", "ollama", "llama-server":
		if c.URL == "" || c.Model == "" {
			return nil, fmt.Errorf("vlm: %s needs RODI_VLM_URL and RODI_VLM_MODEL", c.Provider)
		}
		p = &OpenAICompat{BaseURL: c.URL, ModelID: c.Model, APIKey: os.Getenv("RODI_VLM_API_KEY")}
	case "replay":
		if c.ReplayDir == "" {
			return nil, fmt.Errorf("vlm: replay needs RODI_VLM_REPLAY=DIR")
		}
		m := c.Model
		if m == "" {
			m = DefaultAnthropicModel
		}
		return &Replayer{Dir: c.ReplayDir, ModelID: m}, nil
	default:
		return nil, fmt.Errorf("vlm: unknown RODI_VLM_PROVIDER %q", c.Provider)
	}
	if c.RecordDir != "" {
		p = &Recorder{Inner: p, Dir: c.RecordDir}
	}
	return p, nil
}
