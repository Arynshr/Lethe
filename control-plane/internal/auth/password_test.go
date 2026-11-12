package auth

import (
	"errors"
	"strings"
	"testing"
)

var fast = Params{MemoryKiB: 64, Time: 1, Threads: 1}

func newH(t *testing.T, p Params, n int) *Hasher {
	t.Helper()
	h, err := NewHasher(p, n, nil)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestHashVerify(t *testing.T) {
	h := newH(t, fast, 2)
	enc, err := h.Hash("correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	if ok, rehash, err := h.Verify(enc, "correct horse battery"); err != nil || !ok || rehash {
		t.Fatalf("ok=%v rehash=%v err=%v", ok, rehash, err)
	}
	if ok, _, _ := h.Verify(enc, "wrong horse battery!"); ok {
		t.Fatal("wrong password accepted")
	}
}

func TestVerify_RehashWhenParamsUpgrade(t *testing.T) {
	old := newH(t, fast, 1)
	enc, _ := old.Hash("correct horse battery")
	upgraded := newH(t, Params{MemoryKiB: 128, Time: 1, Threads: 1}, 1)
	ok, rehash, err := upgraded.Verify(enc, "correct horse battery")
	if err != nil || !ok || !rehash {
		t.Fatalf("ok=%v rehash=%v err=%v", ok, rehash, err)
	}
}

func TestPasswordLength(t *testing.T) {
	for _, pw := range []string{"", "short", strings.Repeat("a", 11), strings.Repeat("a", 129)} {
		if ValidatePassword(pw) == nil {
			t.Errorf("len %d accepted", len(pw))
		}
	}
	for _, pw := range []string{strings.Repeat("a", 12), strings.Repeat("a", 128)} {
		if err := ValidatePassword(pw); err != nil {
			t.Errorf("len %d rejected", len(pw))
		}
	}
}

func TestVerify_RejectsMalformedAndOversizedParams(t *testing.T) {
	h := newH(t, fast, 1)
	for _, enc := range []string{"", "x", "$argon2id$v=19$m=999999999,t=1,p=1$AAAAAAAAAAAAAAAA$AAAAAAAAAAAAAAAAAAAAAA",
		"$argon2i$v=19$m=64,t=1,p=1$AAAAAAAAAAAAAAAA$AAAAAAAAAAAAAAAAAAAAAA"} {
		if _, _, err := h.Verify(enc, "whatever-password"); err == nil {
			t.Errorf("accepted %q", enc)
		}
	}
}

func TestHash_BusyWhenSemaphoreFull(t *testing.T) {
	h := newH(t, fast, 1)
	h.sem <- struct{}{}
	if _, err := h.Hash("correct horse battery"); !errors.Is(err, ErrBusy) {
		t.Fatalf("got %v", err)
	}
}

func TestVerifyDummy_AlwaysFalse(t *testing.T) {
	h := newH(t, fast, 1)
	if ok, err := h.VerifyDummy("correct horse battery"); ok || err != nil {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
}
