package v2

import (
	"net/url"
	"strings"
)

// RedactStartupConfig is intentionally shared as source by both independent
// modules. It never changes runtime credentials, only the diagnostic projection.
func RedactStartupConfig(input map[string]any) map[string]any {
	if input == nil {
		return nil
	}
	return redactConfigMap(input, 0)
}
func redactConfigMap(input map[string]any, depth int) map[string]any {
	result := make(map[string]any, len(input))
	for name, value := range input {
		normalized := strings.NewReplacer("_", "", "-", "", " ", "").Replace(strings.ToLower(name))
		if normalized == "hubpublickey" {
			text, ok := value.(string)
			if ok && text == "" {
				result[name] = ""
				continue
			}
			if !ok || len(text) > 128 {
				result[name] = "[redacted]"
				continue
			}
			if _, err := ParsePublicKey(text); err != nil {
				result[name] = "[redacted]"
			} else {
				result[name] = text
			}
			continue
		}
		if strings.Contains(normalized, "token") || strings.Contains(normalized, "password") || strings.Contains(normalized, "secret") || strings.Contains(normalized, "credential") || strings.Contains(normalized, "privatekey") || strings.HasSuffix(normalized, "key") || normalized == "session" || normalized == "authorization" {
			if text, ok := value.(string); ok && text == "" {
				result[name] = ""
			} else {
				result[name] = "[redacted]"
			}
			continue
		}
		result[name] = redactConfigValue(value, depth+1)
	}
	return result
}
func redactConfigValue(value any, depth int) any {
	if depth > 8 {
		return "[redacted]"
	}
	switch typed := value.(type) {
	case map[string]any:
		return redactConfigMap(typed, depth)
	case []any:
		out := make([]any, len(typed))
		for i, item := range typed {
			out[i] = redactConfigValue(item, depth+1)
		}
		return out
	case string:
		if strings.Contains(typed, "://") {
			parsed, err := url.Parse(typed)
			if err != nil {
				return "[redacted]"
			}
			parsed.User = nil
			parsed.RawQuery = ""
			parsed.ForceQuery = false
			parsed.Fragment = ""
			parsed.RawFragment = ""
			return parsed.String()
		}
		return typed
	case bool, float64, float32, int, int64, uint64, nil:
		return value
	default:
		return "[redacted]"
	}
}
