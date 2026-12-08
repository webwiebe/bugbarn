package normalize

import (
	"bytes"
	"encoding/json"
)

// StampEnvironment writes env over every spelling of the environment an event
// payload can carry, for an API key that is bound to env. A body that is not a
// JSON object comes back unchanged, and so does every body when env is "".
func StampEnvironment(raw []byte, env string) []byte {
	if env == "" {
		return raw
	}
	var payload map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&payload); err != nil || payload == nil {
		return raw
	}
	attrs := objectValue(payload["attributes"])
	if attrs == nil {
		attrs = map[string]any{}
		payload["attributes"] = attrs
	}
	attrs["environment"] = env
	attrs["deployment.environment"] = env
	if res := objectValue(payload["resource"]); res != nil {
		if _, ok := res["deployment.environment"]; ok {
			res["deployment.environment"] = env
		}
	}
	out, err := json.Marshal(payload)
	if err != nil {
		return raw
	}
	return out
}
