package llm

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// TestParseSSEStreamClassifiesContentFilter is the regression test for the
// reported failure: a provider refusal delivered inside a well-formed SSE
// event was surfaced as "parse stream response: provider error: Output data
// may contain inappropriate content", which reads like a client parsing bug
// even though the stream parsed fine and the provider simply refused.
func TestParseSSEStreamClassifiesContentFilter(t *testing.T) {
	body := "data: {\"error\":{\"code\":\"1301\",\"message\":\"Output data may contain inappropriate content.\"}}\n\n"

	_, err := parseSSEStream(context.Background(), strings.NewReader(body), nil, nil)
	if err == nil {
		t.Fatal("want error, got nil")
	}
	var mod *ErrProviderModeration
	if !errors.As(err, &mod) {
		t.Fatalf("want ErrProviderModeration, got %T: %v", err, err)
	}
	if mod.Code != "1301" {
		t.Fatalf("code = %q, want 1301", mod.Code)
	}
	msg := err.Error()
	for _, want := range []string{"content filter", "1301", "inappropriate content"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("message %q missing %q", msg, want)
		}
	}
	if strings.Contains(msg, "parse") {
		t.Fatalf("message must not mention parsing: %q", msg)
	}
}

// TestParseSSEStreamNumericCode covers providers that send the code as a JSON
// number rather than a string.
func TestParseSSEStreamNumericCode(t *testing.T) {
	body := "data: {\"error\":{\"code\":1301,\"message\":\"blocked by the safety system\"}}\n\n"

	_, err := parseSSEStream(context.Background(), strings.NewReader(body), nil, nil)
	var mod *ErrProviderModeration
	if !errors.As(err, &mod) {
		t.Fatalf("want ErrProviderModeration, got %T: %v", err, err)
	}
	if mod.Code != "1301" {
		t.Fatalf("numeric code = %q, want 1301", mod.Code)
	}
}

// TestParseSSEStreamKeepsGenericProviderError guards against over-classifying:
// transport and upstream failures must stay generic and retryable-looking.
func TestParseSSEStreamKeepsGenericProviderError(t *testing.T) {
	for _, payload := range []string{
		"{\"error\":{\"message\":\"upstream pool exhausted\"}}",
		"{\"error\":{\"message\":\"invalid request: missing model\"}}",
	} {
		_, err := parseSSEStream(context.Background(), strings.NewReader("data: "+payload+"\n\n"), nil, nil)
		if err == nil {
			t.Fatalf("%s: want error", payload)
		}
		var mod *ErrProviderModeration
		if errors.As(err, &mod) {
			t.Fatalf("%s: must not be classified as moderation: %v", payload, err)
		}
		if !strings.Contains(err.Error(), "provider error") {
			t.Fatalf("%s: want generic provider error, got %q", payload, err.Error())
		}
	}
}

// TestBuildLLMResponseSurfacesProviderError covers providers that answer HTTP
// 200 with an error payload and no choices. Previously this was logged as a
// warning and returned as empty content, hiding the real reason.
func TestBuildLLMResponseSurfacesProviderError(t *testing.T) {
	body := []byte(`{"error":{"code":1301,"message":"Output data may contain inappropriate content."}}`)

	_, err := parseOpenAIJSON(body)
	if err == nil {
		t.Fatal("want error, got nil")
	}
	var mod *ErrProviderModeration
	if !errors.As(err, &mod) {
		t.Fatalf("want ErrProviderModeration, got %T: %v", err, err)
	}
	if mod.Code != "1301" {
		t.Fatalf("code = %q, want 1301", mod.Code)
	}
}

// TestBuildLLMResponseNormalResponseStillWorks protects the happy path from
// the new error check.
func TestBuildLLMResponseNormalResponseStillWorks(t *testing.T) {
	body := []byte(`{"choices":[{"message":{"content":"hello"}}]}`)

	resp, err := parseOpenAIJSON(body)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if resp.Content != "hello" {
		t.Fatalf("content = %q, want hello", resp.Content)
	}
}
