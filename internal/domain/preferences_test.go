// SPDX-License-Identifier: Apache-2.0
package domain

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestValidatePreferenceNamespace(t *testing.T) {
	for _, ns := range []string{"a", "scope", "scope-shell", "a1-b2", "a" + strings.Repeat("b", 62)} {
		if err := ValidatePreferenceNamespace(ns); err != nil {
			t.Errorf("%q: %v", ns, err)
		}
	}
	for _, ns := range []string{"", "1a", "-a", "Scope", "a_b", "a.b", "a/b", "a" + strings.Repeat("b", 63)} {
		if err := ValidatePreferenceNamespace(ns); !errors.Is(err, ErrInvalidPreference) {
			t.Errorf("%q: err = %v", ns, err)
		}
	}
}

func TestDecodePreferenceObject(t *testing.T) {
	for _, raw := range []string{"", "null", "[]", `"x"`, "1", "{", `{} {}`, `{"a":1}x`} {
		if _, err := DecodePreferenceObject([]byte(raw)); !errors.Is(err, ErrInvalidPreference) {
			t.Errorf("%q: err = %v", raw, err)
		}
	}
	v, err := DecodePreferenceObject([]byte(` {"n": 12345678901234567890} `))
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := json.Marshal(v); string(b) != `{"n":12345678901234567890}` {
		t.Errorf("numbers not kept exact: %s", b)
	}
}

// TestMergePatch runs the examples of RFC 7396 appendix A that have object
// targets and patches.
func TestMergePatch(t *testing.T) {
	for _, tc := range []struct{ target, patch, want string }{
		{`{"a":"b"}`, `{"a":"c"}`, `{"a":"c"}`},
		{`{"a":"b"}`, `{"b":"c"}`, `{"a":"b","b":"c"}`},
		{`{"a":"b"}`, `{"a":null}`, `{}`},
		{`{"a":"b","b":"c"}`, `{"a":null}`, `{"b":"c"}`},
		{`{"a":["b"]}`, `{"a":"c"}`, `{"a":"c"}`},
		{`{"a":"c"}`, `{"a":["b"]}`, `{"a":["b"]}`},
		{`{"a":{"b":"c"}}`, `{"a":{"b":"d","c":null}}`, `{"a":{"b":"d"}}`},
		{`{"a":[{"b":"c"}]}`, `{"a":[1]}`, `{"a":[1]}`},
		{`{"e":null}`, `{"a":1}`, `{"a":1,"e":null}`},
		{`{}`, `{"a":{"bb":{"ccc":null}}}`, `{"a":{"bb":{}}}`},
		{`{"a":"x"}`, `{"a":{"b":null,"c":1}}`, `{"a":{"c":1}}`},
	} {
		target, _ := DecodePreferenceObject([]byte(tc.target))
		patch, _ := DecodePreferenceObject([]byte(tc.patch))
		before, _ := json.Marshal(target)
		got, _ := json.Marshal(MergePatch(target, patch))
		if string(got) != tc.want {
			t.Errorf("%s + %s = %s, want %s", tc.target, tc.patch, got, tc.want)
		}
		if after, _ := json.Marshal(target); string(after) != string(before) {
			t.Errorf("target modified: %s -> %s", before, after)
		}
	}
}

func TestEncodePreferenceValue(t *testing.T) {
	if b, err := EncodePreferenceValue(nil); err != nil || string(b) != "{}" {
		t.Fatalf("nil = %s, %v", b, err)
	}
	// {"k":"..."} is 8 bytes of overhead.
	fits := map[string]any{"k": strings.Repeat("x", MaxPreferenceValueBytes-8)}
	if _, err := EncodePreferenceValue(fits); err != nil {
		t.Fatalf("exactly at the limit: %v", err)
	}
	fits["k"] = fits["k"].(string) + "x"
	if _, err := EncodePreferenceValue(fits); !errors.Is(err, ErrPreferenceTooLarge) {
		t.Fatalf("over the limit err = %v", err)
	}
}
