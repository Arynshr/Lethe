package store

import (
	"bytes"
	"context"
	"os"
	"testing"
	"time"
)

func TestFSAlias_IdempotentAndWriteOnce(t *testing.T) {
	fsys, err := NewFS(t.TempDir(), time.Now)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	pre := []string{"datasets"}
	src, dst, other := "datasets/a/b/data.safetensors", "datasets/a/c/data.safetensors", "datasets/a/d/data.safetensors"
	if _, _, err := fsys.Put(ctx, src, pre, bytes.NewReader([]byte("base")), 64, 0); err != nil {
		t.Fatal(err)
	}
	if _, _, err := fsys.Put(ctx, other, pre, bytes.NewReader([]byte("different")), 64, 0); err != nil {
		t.Fatal(err)
	}
	if err := fsys.Alias(src, dst, pre); err != nil {
		t.Fatalf("first alias: %v", err)
	}
	if err := fsys.Alias(src, dst, pre); err != nil {
		t.Fatalf("repeating the same alias must succeed (repeated approval attempts reuse one object): %v", err)
	}
	if err := fsys.Alias(other, dst, pre); err == nil {
		t.Fatal("a different object under an existing key must be refused (write-once)")
	}
	p, _ := fsys.path(dst)
	if b, _ := os.ReadFile(p); string(b) != "base" {
		t.Fatalf("alias content changed: %q", b)
	}
}
