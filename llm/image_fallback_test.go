package llm

import (
	"errors"
	"testing"
)

func TestStripImagesFromMessages(t *testing.T) {
	msgs := []LLMMessage{
		{Role: RoleUser, Content: "hello"},
		{
			Role: RoleUser,
			Content: []map[string]interface{}{
				{"type": "text", "text": "inspect this"},
				{"type": "image_url", "image_url": map[string]interface{}{"url": "data:image/png;base64,AAA"}},
			},
		},
	}

	cleaned, n := StripImagesFromMessages(msgs)
	if n != 1 {
		t.Fatalf("expected 1 withheld image, got %d", n)
	}
	parts := cleaned[1].Content.([]map[string]interface{})
	if parts[1]["type"] != "text" || parts[1]["text"] != ImageWithheldPlaceholder {
		t.Fatalf("expected placeholder text part, got %+v", parts[1])
	}
	// Original slice must remain untouched.
	origParts := msgs[1].Content.([]map[string]interface{})
	if origParts[1]["type"] != "image_url" {
		t.Fatal("original message slice was mutated")
	}
	if !IsImageRefusalError(errors.New("status 400: model does not support image input")) {
		t.Fatal("expected IsImageRefusalError to match")
	}
}
