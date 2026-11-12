package store

import (
	"strings"
	"testing"
)

func TestValidateKey_AdversarialTable(t *testing.T) {
	pre := []string{"models/abc"}
	bad := []string{"", "/models/abc/x", "models/abc", "models/abc/", "models/abcd/x", "models/ab/x", "models/abc/../x",
		"models/abc/./x", "models/abc//x", "models\\abc\\x", "models/abc/x\x00", "models/abc/%2e%2e/x", "models/abc/%252e%252e/x",
		"s3://bucket/models/abc/x", "user@models/abc/x", "models/abc/x?y=1", "models/abc/x#f", "models/abc/é", "MODELS/abc/x",
		"models/abc/" + strings.Repeat("a", 600), "file:models/abc/x", "models/abc/x y"}
	for _, k := range bad {
		if _, err := ValidateKey(k, pre...); err == nil {
			t.Errorf("accepted %q", k)
		}
	}
	for _, k := range []string{"models/abc/m-1/model.safetensors", "models/abc/x"} {
		if _, err := ValidateKey(k, pre...); err != nil {
			t.Errorf("rejected %q: %v", k, err)
		}
	}
}

func FuzzValidateKey(f *testing.F) {
	f.Add("models/abc/x")
	f.Add("models/abc/../x")
	f.Fuzz(func(t *testing.T, k string) {
		out, err := ValidateKey(k, "models/abc")
		if err == nil && (!strings.HasPrefix(out, "models/abc/") || strings.Contains(out, "..") || strings.ContainsAny(out, "%\\\x00:?#@")) {
			t.Fatalf("unsafe key accepted: %q", k)
		}
	})
}
