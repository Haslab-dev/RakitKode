package tools

import "unicode"

// SanitizeToolInput normalizes common small LLM JSON argument quirks before
// invoking a tool handler:
//  1. Unwraps extra {"arguments": {...}} or {"input": {...}} wrapper objects
//     when the tool's schema does not declare "arguments" or "input".
//  2. Converts camelCase keys to snake_case when the schema declares the
//     snake_case property (e.g. filePath -> file_path, oldString -> old_string).
func SanitizeToolInput(args map[string]interface{}, schema map[string]interface{}) map[string]interface{} {
	if len(args) == 0 {
		return args
	}

	props, _ := schema["properties"].(map[string]interface{})

	// 1. Unwrap {"arguments": {...}} or {"input": {...}} if not a schema property.
	if len(args) == 1 {
		for _, wrapperKey := range []string{"arguments", "input"} {
			if inner, ok := args[wrapperKey].(map[string]interface{}); ok {
				if props == nil || props[wrapperKey] == nil {
					args = inner
					break
				}
			}
		}
	}

	if len(props) == 0 {
		return args
	}

	// 2. Map camelCase keys to snake_case when the schema defines the snake_case key.
	out := make(map[string]interface{}, len(args))
	for k, v := range args {
		if _, exists := props[k]; exists {
			out[k] = v
			continue
		}
		snake := camelToSnake(k)
		if snake != k {
			if _, hasSnake := props[snake]; hasSnake {
				if _, alreadySet := out[snake]; !alreadySet {
					out[snake] = v
					continue
				}
			}
		}
		out[k] = v
	}
	return out
}

func camelToSnake(s string) string {
	var out []rune
	for i, r := range s {
		if unicode.IsUpper(r) {
			if i > 0 {
				out = append(out, '_')
			}
			out = append(out, unicode.ToLower(r))
		} else {
			out = append(out, r)
		}
	}
	return string(out)
}
