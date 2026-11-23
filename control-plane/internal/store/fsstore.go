package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Upload errors mapped by the API layer.
var (
	ErrTooLarge = errors.New("upload too large")
	ErrTooSlow  = errors.New("upload too slow")
)

// FS is the dev/test filesystem artifact backend: root-confined, symlink-refusing, write-once,
// dirs 0700, files 0600 (SEC-ART-05/07). It must never be used with a production config.
type FS struct {
	root string
	now  func() time.Time
}

// NewFS creates the backend root.
func NewFS(root string, now func() time.Time) (*FS, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(abs, ".tmp"), 0o700); err != nil {
		return nil, err
	}
	if abs, err = filepath.EvalSymlinks(abs); err != nil {
		return nil, err
	}
	return &FS{root: abs, now: now}, nil
}

func (f *FS) path(key string) (string, error) {
	p := filepath.Join(f.root, filepath.FromSlash(key))
	if rel, err := filepath.Rel(f.root, p); err != nil || strings.HasPrefix(rel, "..") {
		return "", ErrBadKey
	}
	cur := f.root
	parts := strings.Split(key, "/")
	for _, seg := range parts[:len(parts)-1] {
		cur = filepath.Join(cur, seg)
		if fi, err := os.Lstat(cur); err == nil && fi.Mode()&os.ModeSymlink != 0 {
			return "", ErrBadKey
		}
	}
	return p, nil
}

type guardReader struct {
	r        io.Reader
	h        interface{ Write([]byte) (int, error) }
	n, max   int64
	start    time.Time
	now      func() time.Time
	minRate  int64 // bytes/second after grace
	grace    time.Duration
	exceeded error
}

func (g *guardReader) Read(p []byte) (int, error) {
	n, err := g.r.Read(p)
	if n > 0 {
		g.n += int64(n)
		_, _ = g.h.Write(p[:n])
		if g.n > g.max {
			return n, ErrTooLarge
		}
		if el := g.now().Sub(g.start); el > g.grace && g.n < int64(el.Seconds())*g.minRate {
			return n, ErrTooSlow
		}
	}
	return n, err
}

// Put streams r into key, hashing while streaming, enforcing the byte cap and a minimum
// throughput (slowloris, SEC-API-04/12). The object appears atomically and only if the key is new;
// any failure removes the partial temp file.
func (f *FS) Put(ctx context.Context, key string, prefixes []string, r io.Reader, max, minRate int64) (int64, string, error) {
	if _, err := ValidateKey(key, prefixes...); err != nil {
		return 0, "", err
	}
	dst, err := f.path(key)
	if err != nil {
		return 0, "", err
	}
	tmp := filepath.Join(f.root, ".tmp", uuid.NewString())
	fh, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return 0, "", err
	}
	defer func() { _ = os.Remove(tmp) }()
	h := sha256.New()
	g := &guardReader{r: r, h: h, max: max, start: f.now(), now: f.now, minRate: minRate, grace: 10 * time.Second}
	n, cerr := io.Copy(fh, &ctxReader{ctx: ctx, r: g})
	if err := fh.Close(); cerr == nil {
		cerr = err
	}
	if cerr != nil {
		return 0, "", cerr
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return 0, "", err
	}
	if err := os.Link(tmp, dst); err != nil { // fails if key exists: write-once
		return 0, "", fmt.Errorf("write-once violation or io error: %w", err)
	}
	return n, hex.EncodeToString(h.Sum(nil)), nil
}

// Discard removes an object this process just created (rollback of a failed registration).
func (f *FS) Discard(key string) {
	if p, err := f.path(key); err == nil {
		_ = os.Remove(p)
	}
}

type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c *ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

// Alias gives an existing object a second key without copying bytes (hard link, write-once). A derived dataset
// version needs its own unique key for the same data object; the hosted backend would use a server-side copy.
func (f *FS) Alias(src, dst string, prefixes []string) error {
	if _, err := ValidateKey(src, prefixes...); err != nil {
		return err
	}
	if _, err := ValidateKey(dst, prefixes...); err != nil {
		return err
	}
	sp, err := f.path(src)
	if err != nil {
		return err
	}
	dp, err := f.path(dst)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dp), 0o700); err != nil {
		return err
	}
	if err := os.Link(sp, dp); err != nil {
		// Idempotent: the destination already being a link to the same object (an earlier approval attempt of the
		// same candidate) is success. Anything else, including a different object under that key, is refused.
		if errors.Is(err, fs.ErrExist) {
			si, e1 := os.Stat(sp)
			di, e2 := os.Stat(dp)
			if e1 == nil && e2 == nil && os.SameFile(si, di) {
				return nil
			}
		}
		return err
	}
	return nil
}
