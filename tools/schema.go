package tools

import (
	"encoding/json"
	"fmt"
	"strings"
)

// ParseJSONSchema parses an output_schema string into a schema object.
func ParseJSONSchema(raw string) (map[string]any, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, fmt.Errorf("empty schema")
	}
	var schema map[string]any
	if err := json.Unmarshal([]byte(raw), &schema); err != nil {
		return nil, err
	}
	return schema, nil
}

// ValidateJSONSchema performs a pragmatic subset of JSON Schema validation:
// type, required, properties (type-checked) and arrays/items. It is enough to
// catch malformed sub-agent structured output without pulling in a full
// validator.
func ValidateJSONSchema(value any, schema map[string]any) error {
	if schema == nil {
		return nil
	}
	if enumVals, ok := schema["enum"].([]any); ok && len(enumVals) > 0 {
		matched := false
		for _, ev := range enumVals {
			if fmt.Sprint(ev) == fmt.Sprint(value) {
				matched = true
				break
			}
		}
		if !matched {
			return fmt.Errorf("value %v is not one of allowed enum values", value)
		}
	}
	if t, ok := schema["type"].(string); ok && t != "" {
		if err := validateType(value, t); err != nil {
			return err
		}
	}
	switch v := value.(type) {
	case map[string]any:
		if req, ok := schema["required"].([]any); ok {
			for _, r := range req {
				name, _ := r.(string)
				if name == "" {
					continue
				}
				if _, exists := v[name]; !exists {
					return fmt.Errorf("missing required field %q", name)
				}
			}
		}
		if props, ok := schema["properties"].(map[string]any); ok {
			for name, rawProp := range props {
				prop, ok := rawProp.(map[string]any)
				if !ok {
					continue
				}
				child, exists := v[name]
				if !exists {
					continue
				}
				if err := ValidateJSONSchema(child, prop); err != nil {
					return fmt.Errorf("field %q: %w", name, err)
				}
			}
		}
		if addProps, ok := schema["additionalProperties"].(bool); ok && !addProps {
			if props, ok := schema["properties"].(map[string]any); ok {
				for k := range v {
					if _, allowed := props[k]; !allowed {
						return fmt.Errorf("unexpected additional property %q", k)
					}
				}
			}
		}
	case []any:
		if items, ok := schema["items"].(map[string]any); ok {
			for i, item := range v {
				if err := ValidateJSONSchema(item, items); err != nil {
					return fmt.Errorf("item %d: %w", i, err)
				}
			}
		}
	}
	return nil
}

// validateType reports whether value matches the JSON Schema type name want.
// Unknown type keywords are accepted rather than rejected.
func validateType(value any, want string) error {
	ok := false
	switch want {
	case "object":
		_, ok = value.(map[string]any)
	case "array":
		_, ok = value.([]any)
	case "string":
		_, ok = value.(string)
	case "boolean":
		_, ok = value.(bool)
	case "number":
		switch value.(type) {
		case float64, float32, int, int64:
			ok = true
		}
	case "integer":
		switch n := value.(type) {
		case float64:
			ok = n == float64(int64(n))
		case int, int64:
			ok = true
		}
	case "null":
		ok = value == nil
	default:
		return nil // unknown keyword: don't reject
	}
	if !ok {
		return fmt.Errorf("expected %s, got %T", want, value)
	}
	return nil
}

// ExtractJSON extracts a JSON object or array from raw model output, stripping
// markdown code fences and surrounding prose when present.
func ExtractJSON(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("empty output")
	}
	if json.Valid([]byte(trimmed)) {
		return trimmed, nil
	}

	// Strip fenced code blocks anywhere in the text.
	if start := strings.Index(trimmed, "```"); start >= 0 {
		rest := trimmed[start+3:]
		if nl := strings.IndexByte(rest, '\n'); nl >= 0 {
			rest = rest[nl+1:]
		}
		if end := strings.Index(rest, "```"); end >= 0 {
			candidate := strings.TrimSpace(rest[:end])
			if json.Valid([]byte(candidate)) {
				return candidate, nil
			}
		}
	}

	// Scan for the first balanced {...} or [...] block.
	for i := 0; i < len(trimmed); i++ {
		ch := trimmed[i]
		if ch != '{' && ch != '[' {
			continue
		}
		openCh := ch
		closeCh := byte('}')
		if openCh == '[' {
			closeCh = ']'
		}
		depth := 0
		inStr := false
		escaped := false
		for j := i; j < len(trimmed); j++ {
			c := trimmed[j]
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' && inStr {
				escaped = true
				continue
			}
			if c == '"' {
				inStr = !inStr
				continue
			}
			if inStr {
				continue
			}
			if c == openCh {
				depth++
			} else if c == closeCh {
				depth--
				if depth == 0 {
					candidate := strings.TrimSpace(trimmed[i : j+1])
					if json.Valid([]byte(candidate)) {
						return candidate, nil
					}
					break
				}
			}
		}
	}

	return "", fmt.Errorf("output is not valid JSON")
}
