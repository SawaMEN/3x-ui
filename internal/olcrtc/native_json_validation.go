package olcrtc

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
)

// Duplicate object keys make a configuration ambiguous when it is loaded
// into Go structs or serialized again. Reject them before creating a
// migration candidate, including case variants accepted by encoding/json.
func validateRoomDocumentKeys(data []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := validateRoomJSONValue(decoder, 0); err != nil {
		return err
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return errors.New("unexpected data after OlcRTC configuration")
	}
	return nil
}

func validateRoomJSONValue(decoder *json.Decoder, depth int) error {
	if depth > 64 {
		return errors.New("OlcRTC configuration nesting is too deep")
	}
	token, err := decoder.Token()
	if err != nil {
		return err
	}
	switch token {
	case json.Delim('{'):
		keys := make(map[string]bool)
		for decoder.More() {
			key, err := decoder.Token()
			if err != nil {
				return err
			}
			name, ok := key.(string)
			if !ok {
				return errors.New("invalid OlcRTC configuration key")
			}
			name = strings.ToLower(name)
			if keys[name] {
				return errors.New("duplicate OlcRTC configuration key")
			}
			keys[name] = true
			if err := validateRoomJSONValue(decoder, depth+1); err != nil {
				return err
			}
		}
		_, err = decoder.Token()
		return err
	case json.Delim('['):
		for decoder.More() {
			if err := validateRoomJSONValue(decoder, depth+1); err != nil {
				return err
			}
		}
		_, err = decoder.Token()
		return err
	default:
		return nil
	}
}
