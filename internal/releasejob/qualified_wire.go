package releasejob

import (
	"bytes"
	"encoding/json"
)

// All v4 wire values consist of bounded ASCII strings, booleans and small
// integers. Check the original JSON against its typed representation before a
// host and a control plane hash it. This rejects duplicate names, case aliases,
// omitted non-optional fields and explicit nulls in place of omitted fields.
func exactWireJSON(raw []byte, value any) bool {
	encoded, err := json.Marshal(value)
	var expected any
	if err != nil || json.Unmarshal(encoded, &expected) != nil {
		return false
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	return matchJSON(d, expected)
}

func matchJSON(d *json.Decoder, expected any) bool {
	token, err := d.Token()
	if err != nil {
		return false
	}
	switch v := expected.(type) {
	case map[string]any:
		if token != json.Delim('{') {
			return false
		}
		for d.More() {
			t, err := d.Token()
			name, ok := t.(string)
			child, exists := v[name]
			if err != nil || !ok || !exists || !matchJSON(d, child) {
				return false
			}
			delete(v, name)
		}
		token, err = d.Token()
		return err == nil && token == json.Delim('}') && len(v) == 0
	case []any:
		if token != json.Delim('[') {
			return false
		}
		for _, child := range v {
			if !d.More() || !matchJSON(d, child) {
				return false
			}
		}
		token, err = d.Token()
		return err == nil && token == json.Delim(']')
	default:
		return token == expected
	}
}
