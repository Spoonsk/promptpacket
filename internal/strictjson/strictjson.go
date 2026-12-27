// Package strictjson provides strict, value-free JSON decoding helpers for the
// security-sensitive documents promptreceipts parses (custom rules files, the
// orgRules pointer, cache metadata and committed config). It rejects duplicate
// JSON object keys at every nesting level, unknown struct fields, non-object
// roots and trailing data, and deliberately sanitizes errors so untrusted JSON
// field names/values, raw syntax characters or OS details are never echoed.
package strictjson

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

const maxDepth = 128

var (
	// ErrDuplicateKey is returned when any JSON object in the document has a
	// duplicate key (encoding/json would otherwise accept last-wins).
	ErrDuplicateKey = errors.New("duplicate JSON object key")
	// ErrTrailingData is returned when extra JSON tokens follow the root object.
	ErrTrailingData = errors.New("unexpected trailing data after JSON object")
)

// ValidateObject strictly validates that data is exactly one JSON object with
// no duplicate keys at any nesting level, bounded nesting depth and no trailing
// tokens. Errors are value-free.
func ValidateObject(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return errors.New("JSON input is empty")
	}
	if trimmed[0] != '{' {
		// Distinguish syntactically invalid input (sanitized malformed-JSON
		// error) from valid non-object JSON values (root-shape error).
		var v any
		if err := json.Unmarshal(trimmed, &v); err != nil {
			return classify(err)
		}
		return errors.New("JSON root must be a JSON object")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	if err := scanValue(dec, 1); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		if err == nil {
			return ErrTrailingData
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		return classify(err)
	}
	return nil
}

// Decode validates data as a single duplicate-free JSON object and decodes it
// into dst with unknown fields rejected. All errors are value-free: duplicate
// key names, unknown field names, offending values and raw decoder strings are
// never included.
func Decode(data []byte, dst any) error {
	if err := ValidateObject(data); err != nil {
		return err
	}
	trimmed := bytes.TrimSpace(data)
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return classify(err)
	}
	return nil
}

func scanValue(dec *json.Decoder, depth int) error {
	if depth > maxDepth {
		return errors.New("JSON nesting is too deep")
	}
	tok, err := dec.Token()
	if err != nil {
		return classify(err)
	}
	delim, ok := tok.(json.Delim)
	if !ok {
		return nil
	}
	switch delim {
	case '{':
		// Track keys with strings.EqualFold so case-variant duplicates (for
		// example "pattern" + "Pattern", which encoding/json would decode
		// case-insensitively into the same struct field last-wins) are also
		// rejected. Objects in these documents have few keys, so a slice scan
		// is deterministic and allocation-light.
		seen := make([]string, 0)
		for dec.More() {
			keyTok, err := dec.Token()
			if err != nil {
				return classify(err)
			}
			key, ok := keyTok.(string)
			if !ok {
				return errors.New("malformed JSON object key")
			}
			for _, existing := range seen {
				if strings.EqualFold(existing, key) {
					return ErrDuplicateKey
				}
			}
			seen = append(seen, key)
			if err := scanValue(dec, depth+1); err != nil {
				return err
			}
		}
		endTok, err := dec.Token()
		if err != nil {
			return classify(err)
		}
		if d, ok := endTok.(json.Delim); !ok || d != '}' {
			return errors.New("malformed JSON object")
		}
		return nil
	case '[':
		for dec.More() {
			if err := scanValue(dec, depth+1); err != nil {
				return err
			}
		}
		endTok, err := dec.Token()
		if err != nil {
			return classify(err)
		}
		if d, ok := endTok.(json.Delim); !ok || d != ']' {
			return errors.New("malformed JSON array")
		}
		return nil
	default:
		return errors.New("malformed JSON")
	}
}

func classify(err error) error {
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return errors.New("malformed JSON (unexpected end of input)")
	}
	var syn *json.SyntaxError
	if errors.As(err, &syn) {
		return fmt.Errorf("malformed JSON syntax at byte offset %d", syn.Offset)
	}
	var typ *json.UnmarshalTypeError
	if errors.As(err, &typ) {
		return errors.New("JSON value has the wrong type")
	}
	if strings.HasPrefix(err.Error(), "json: unknown field ") {
		return errors.New("unknown field in JSON object")
	}
	return errors.New("malformed JSON")
}
