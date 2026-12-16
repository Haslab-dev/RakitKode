package tools

import "testing"

func TestSanitizeToolInput(t *testing.T) {
	schema := map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"file_path":  map[string]interface{}{"type": "string"},
			"old_string": map[string]interface{}{"type": "string"},
			"start_line": map[string]interface{}{"type": "integer"},
		},
	}

	wrapped := map[string]interface{}{
		"arguments": map[string]interface{}{
			"filePath":  "a.go",
			"oldString": "foo",
			"startLine": 10,
		},
	}
	got := SanitizeToolInput(wrapped, schema)
	if got["file_path"] != "a.go" || got["old_string"] != "foo" || got["start_line"] != 10 {
		t.Fatalf("unexpected sanitized output: %+v", got)
	}
}
