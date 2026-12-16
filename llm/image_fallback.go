package llm

import "strings"

const ImageWithheldPlaceholder = "[image omitted: provider does not support or refused image input]"

// StripImagesFromMessages replaces image_url parts in multipart LLMMessage.Content
// with a compact text placeholder on the wire without mutating stored history.
// Returns the updated slice and the number of image parts withheld.
func StripImagesFromMessages(msgs []LLMMessage) ([]LLMMessage, int) {
	if len(msgs) == 0 {
		return msgs, 0
	}
	out := make([]LLMMessage, len(msgs))
	copy(out, msgs)
	withheld := 0
	for i := range out {
		parts, ok := out[i].Content.([]map[string]interface{})
		if !ok {
			continue
		}
		replaced := make([]map[string]interface{}, 0, len(parts))
		msgChanged := false
		for _, p := range parts {
			if t, _ := p["type"].(string); t == "image_url" || t == "image" {
				withheld++
				msgChanged = true
				replaced = append(replaced, map[string]interface{}{
					"type": "text",
					"text": ImageWithheldPlaceholder,
				})
				continue
			}
			replaced = append(replaced, p)
		}
		if msgChanged {
			out[i].Content = replaced
		}
	}
	return out, withheld
}

// IsImageRefusalError reports whether a provider 400/422 error is likely caused
// by unsupported or oversized image content in the request body.
func IsImageRefusalError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "image") &&
		(strings.Contains(msg, "not support") ||
			strings.Contains(msg, "unsupported") ||
			strings.Contains(msg, "invalid") ||
			strings.Contains(msg, "too large") ||
			strings.Contains(msg, "vision") ||
			strings.Contains(msg, "status 400") ||
			strings.Contains(msg, "status 422"))
}
