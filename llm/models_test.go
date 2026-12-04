package llm

import "testing"

func TestContextWindowFor(t *testing.T) {
	tests := map[string]int{
		"anthropic/claude-sonnet-4": 200_000,
		"gpt-4o":                    128_000,
		"gpt-4.1":                   1_000_000,
		"gpt-5":                     1_000_000,
		"deepseek-chat":             128_000,
		"zhipu/glm-4.6":             200_000,
		"glm-5.3-flash":             200_000,
		"glm-4.5":                   128_000,
		"gemini-2.5-pro":            1_000_000,
		"custom/my-model-1m":        1_000_000,
		"unknown-model":             512_000,
	}
	for model, want := range tests {
		if got := ContextWindowFor(model); got != want {
			t.Fatalf("%s: got %d, want %d", model, got, want)
		}
	}

	RegisterModelContextWindow("custom/learned-model", 1_048_576)
	if got := ContextWindowFor("custom/learned-model"); got != 1_048_576 {
		t.Fatalf("learned model: got %d, want 1048576", got)
	}
}
