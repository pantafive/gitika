package rulesfile

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// YAML does not accept JSON surrogate pairs. Normalize them only after checking every object for duplicates.
func normalizeJSON(data []byte) ([]byte, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	value, err := jsonValue(decoder)
	if err != nil {
		return nil, err
	}
	return json.Marshal(value)
}

func jsonValue(decoder *json.Decoder) (any, error) {
	token, err := decoder.Token()
	if err != nil {
		return nil, err
	}
	switch token {
	case json.Delim('{'):
		return jsonObject(decoder)
	case json.Delim('['):
		values := []any{}
		for decoder.More() {
			value, err := jsonValue(decoder)
			if err != nil {
				return nil, err
			}
			values = append(values, value)
		}
		_, err := decoder.Token()
		return values, err
	default:
		return token, nil
	}
}

func jsonObject(decoder *json.Decoder) (map[string]any, error) {
	object := map[string]any{}
	for decoder.More() {
		key, err := decoder.Token()
		if err != nil {
			return nil, err
		}
		name := key.(string)
		if _, found := object[name]; found {
			return nil, fmt.Errorf("key %q appears twice", name)
		}
		value, err := jsonValue(decoder)
		if err != nil {
			return nil, err
		}
		object[name] = value
	}
	_, err := decoder.Token()
	return object, err
}
