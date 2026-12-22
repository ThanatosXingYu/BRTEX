package llm

import (
	"encoding/json"
	"testing"
)

func TestPromptCacheKeySerialization(t *testing.T) {
	builders := []struct {
		name     string
		build    func(CompletionRequest, bool) ([]byte, error)
		supports bool
	}{
		{"chat", (&openaiProvider{cfg: Config{Model: "test"}}).buildBody, true},
		{"responses", (&openaiResponsesProvider{cfg: Config{Model: "test"}}).buildBody, true},
		{"anthropic", (&anthropicProvider{cfg: Config{Model: "test"}}).buildBody, false},
	}
	for _, b := range builders {
		for _, stream := range []bool{false, true} {
			for _, key := range []string{"", "conversation-42"} {
				body, err := b.build(CompletionRequest{System: []string{"test"}, PromptCacheKey: key}, stream)
				if err != nil {
					t.Fatal(err)
				}
				var got map[string]json.RawMessage
				if err := json.Unmarshal(body, &got); err != nil {
					t.Fatal(err)
				}
				raw, present := got["prompt_cache_key"]
				if present != (b.supports && key != "") {
					t.Fatalf("%s stream=%t key=%q body=%s", b.name, stream, key, body)
				}
				if present {
					var value string
					if json.Unmarshal(raw, &value) != nil || value != key {
						t.Fatalf("cache key changed: %s", raw)
					}
				}
			}
		}
	}
}
func TestResolvedBaseURLMatchesProvider(t *testing.T) {
	t.Setenv("OPENAI_BASE_URL", "https://gateway.example/openai/v1")
	t.Setenv("ANTHROPIC_BASE_URL", "https://gateway.example/anthropic")
	for _, f := range []Format{FormatOpenAI, FormatOpenAIResponses, FormatAnthropic} {
		cfg := Config{Format: f}
		want := "https://gateway.example/openai/v1"
		if f == FormatAnthropic {
			want = "https://gateway.example/anthropic"
		}
		if cfg.ResolvedBaseURL() != want {
			t.Fatal("environment resolution")
		}
		p, err := NewProvider(cfg)
		if err != nil {
			t.Fatal(err)
		}
		var actual string
		switch v := p.(type) {
		case *openaiProvider:
			actual = v.cfg.BaseURL
		case *openaiResponsesProvider:
			actual = v.cfg.BaseURL
		case *anthropicProvider:
			actual = v.cfg.BaseURL
		}
		if actual != want {
			t.Fatalf("provider used %q want %q", actual, want)
		}
		cfg.BaseURL = "https://explicit.example/v1"
		if cfg.ResolvedBaseURL() != cfg.BaseURL {
			t.Fatal("explicit URL lost")
		}
	}
}
