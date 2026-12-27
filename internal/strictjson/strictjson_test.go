package strictjson

import (
	"strings"
	"testing"
)

func TestValidateObjectRejectsDuplicateKeysAndSanitizesErrors(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{"valid", `{"a":1,"b":{"c":2}}`, ""},
		{"duplicate root", `{"a":1,"a":2}`, "duplicate"},
		{"duplicate nested object", `{"a":{"MARKER_DUP":1,"MARKER_DUP":2}}`, "duplicate"},
		{"duplicate nested in array", `{"rules":[{"type":"token","type":"secret"}]}`, "duplicate"},
		{"duplicate case-variant root", `{"a":1,"A":2}`, "duplicate"},
		{"duplicate case-variant nested", `{"rules":[{"pattern":"ACME_[A-Za-z0-9]{16,}","Pattern":"token-probe-[A-Za-z0-9-]+"}]}`, "duplicate"},
		{"duplicate unicode case-fold nested", `{"a":{"é":1,"É":2}}`, "duplicate"},
		{"trailing data", `{"a":1} {}`, "trailing data"},
		{"root array", `[1,2]`, "JSON object"},
		{"empty", ``, "empty"},
		{"malformed char marker", "\x01", "malformed JSON"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateObject([]byte(tc.body))
			if tc.want == "" {
				if err != nil {
					t.Fatalf("valid JSON rejected: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("invalid JSON accepted: %s", tc.body)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %q, want %q", err.Error(), tc.want)
			}
			for _, leak := range []string{"MARKER_DUP", "\x01"} {
				if strings.Contains(err.Error(), leak) {
					t.Errorf("error leaked untrusted value %q: %q", leak, err.Error())
				}
			}
		})
	}
}

func TestDecodeRejectsUnknownAndDuplicateFieldsValueFree(t *testing.T) {
	type doc struct {
		Type string `json:"type"`
	}
	for _, tc := range []struct {
		name string
		body string
		want string
		leak string
	}{
		{"unknown field marker", `{"type":"token","MARKER_UNKNOWN_FIELD":1}`, "unknown field", "MARKER_UNKNOWN_FIELD"},
		{"wrong type", `{"type":123}`, "wrong type", ""},
		{"duplicate field marker", `{"type":"token","MARKER_DUP":1,"MARKER_DUP":2}`, "duplicate", "MARKER_DUP"},
		{"duplicate case-variant field marker", `{"type":"token","Type":"secret"}`, "duplicate", "Type"},
		{"malformed syntax marker", `{"type":"MARKER_SYNTAX`, "malformed JSON", "MARKER_SYNTAX"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var d doc
			err := Decode([]byte(tc.body), &d)
			if err == nil {
				t.Fatalf("invalid JSON accepted: %s", tc.body)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %q, want %q", err.Error(), tc.want)
			}
			if tc.leak != "" && strings.Contains(err.Error(), tc.leak) {
				t.Errorf("error leaked untrusted value %q: %q", tc.leak, err.Error())
			}
		})
	}
	var d doc
	if err := Decode([]byte(`{"type":"token"}`), &d); err != nil || d.Type != "token" {
		t.Errorf("valid decode = (%+v, %v)", d, err)
	}
}
