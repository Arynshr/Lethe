package repair

import (
	"errors"
	"strings"
	"testing"

	"lethe/control-plane/internal/registry"
)

func TestNormalizeIDs_Abuse(t *testing.T) {
	long := strings.Repeat("a", MaxIDLen+1)
	big := make([]string, MaxForgetIDs+1)
	for i := range big {
		big[i] = "x" + string(rune('a'+i%26)) + strings.Repeat("0", i%7)
	}
	for name, in := range map[string][]string{
		"empty list": nil, "empty id": {"1", ""}, "too long": {long}, "control char": {"1\n2"}, "nul": {"a\x00"},
		"del": {"a\x7f"}, "bad utf8": {"\xff\xfe"}, "id bomb": big,
	} {
		if _, err := NormalizeIDs(in); !errors.Is(err, registry.ErrValidation) {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestNormalizeIDs_DedupExactBytesSorted(t *testing.T) {
	got, err := NormalizeIDs([]string{"b", "a", "b", "B", "a"})
	if err != nil || strings.Join(got, ",") != "B,a,b" {
		t.Fatalf("got %v %v", got, err)
	}
	if _, err := NormalizeIDs([]string{strings.Repeat("é", MaxIDLen/2)}); err != nil { // exactly 256 bytes
		t.Fatalf("boundary id rejected: %v", err)
	}
}

func TestEncodeIDList_IsPlainJSON(t *testing.T) {
	b, _ := EncodeIDList([]string{"1", "2"})
	if string(b) != `{"ids":["1","2"]}` {
		t.Fatal(string(b))
	}
}
