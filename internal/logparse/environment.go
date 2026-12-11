package logparse

import (
	"bytes"
	"encoding/json"
)

// SetEnvironment writes env into every raw log entry, for an API key that is
// bound to env. "" changes nothing.
func SetEnvironment(entries []map[string]any, env string) {
	if env == "" {
		return
	}
	for _, entry := range entries {
		if entry != nil {
			entry["environment"] = env
		}
	}
}

// StampEnvironment is SetEnvironment over a log request body that has not been
// parsed yet. A body or NDJSON line that does not parse is kept as it is, so the
// writer refuses or skips it the same way as before.
func StampEnvironment(body []byte, contentType, env string) []byte {
	if env == "" {
		return body
	}
	if IsNDJSON(contentType) {
		lines := bytes.Split(body, []byte("\n"))
		for i, line := range lines {
			var obj map[string]any
			if err := json.Unmarshal(line, &obj); err != nil || obj == nil {
				continue
			}
			SetEnvironment([]map[string]any{obj}, env)
			if out, err := json.Marshal(obj); err == nil {
				lines[i] = out
			}
		}
		return bytes.Join(lines, []byte("\n"))
	}
	entries, err := DecodeJSONBody(body)
	if err != nil {
		return body
	}
	SetEnvironment(entries, env)
	out, err := json.Marshal(map[string]any{"logs": entries})
	if err != nil {
		return body
	}
	return out
}
