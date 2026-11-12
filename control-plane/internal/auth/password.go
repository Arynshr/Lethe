// Package auth: password hashing and JWT handling (SEC-AUTH-01..05).
package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"
)

// Params are argon2id parameters (memory in KiB). Defaults follow OWASP's minimum profile.
type Params struct {
	MemoryKiB, Time uint32
	Threads         uint8
}

// DefaultParams is the OWASP argon2id minimum (m=19 MiB, t=2, p=1).
var DefaultParams = Params{MemoryKiB: 19456, Time: 2, Threads: 1}

const (
	minPasswordRunes = 12
	maxPasswordRunes = 128
	saltLen          = 16
	keyLen           = 32
	maxMemKiB        = 262144 // cap against tampered hashes (DoS)
	maxTime          = 10
	maxThreads       = 16
)

var (
	// ErrBusy means the hashing semaphore is full; callers return 429 (SEC-AUTH-02).
	ErrBusy = errors.New("hasher busy")
	// ErrPasswordLength is returned for passwords outside 12–128 characters.
	ErrPasswordLength = errors.New("password length out of range")
	errBadHash        = errors.New("malformed hash")
)

// Hasher hashes and verifies passwords with bounded concurrency.
type Hasher struct {
	p     Params
	sem   chan struct{}
	rnd   io.Reader
	dummy string
}

// NewHasher builds a Hasher; rnd defaults to crypto/rand when nil.
func NewHasher(p Params, maxConcurrent int, rnd io.Reader) (*Hasher, error) {
	if maxConcurrent < 1 || p.MemoryKiB == 0 || p.Time == 0 || p.Threads == 0 {
		return nil, errors.New("invalid hasher config")
	}
	if rnd == nil {
		rnd = rand.Reader
	}
	h := &Hasher{p: p, sem: make(chan struct{}, maxConcurrent), rnd: rnd}
	d, err := h.encode("dummy-password-for-timing")
	if err != nil {
		return nil, err
	}
	h.dummy = d
	return h, nil
}

// ValidatePassword enforces length only (no composition rules).
func ValidatePassword(pw string) error {
	n := utf8.RuneCountInString(pw)
	if !utf8.ValidString(pw) || n < minPasswordRunes || n > maxPasswordRunes {
		return ErrPasswordLength
	}
	return nil
}

func (h *Hasher) acquire() error {
	select {
	case h.sem <- struct{}{}:
		return nil
	default:
		return ErrBusy
	}
}

func (h *Hasher) release() { <-h.sem }

// Hash returns a PHC-encoded argon2id hash.
func (h *Hasher) Hash(pw string) (string, error) {
	if err := ValidatePassword(pw); err != nil {
		return "", err
	}
	if err := h.acquire(); err != nil {
		return "", err
	}
	defer h.release()
	return h.encode(pw)
}

func (h *Hasher) encode(pw string) (string, error) {
	salt := make([]byte, saltLen)
	if _, err := io.ReadFull(h.rnd, salt); err != nil {
		return "", err
	}
	k := argon2.IDKey([]byte(pw), salt, h.p.Time, h.p.MemoryKiB, h.p.Threads, keyLen)
	e := base64.RawStdEncoding
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s", argon2.Version,
		h.p.MemoryKiB, h.p.Time, h.p.Threads, e.EncodeToString(salt), e.EncodeToString(k)), nil
}

// Verify checks pw against an encoded hash; needsRehash is true when params are outdated.
func (h *Hasher) Verify(encoded, pw string) (ok, needsRehash bool, err error) {
	p, salt, want, err := decode(encoded)
	if err != nil {
		return false, false, err
	}
	if err := h.acquire(); err != nil {
		return false, false, err
	}
	defer h.release()
	got := argon2.IDKey([]byte(pw), salt, p.Time, p.MemoryKiB, p.Threads, uint32(len(want)))
	ok = subtle.ConstantTimeCompare(got, want) == 1
	return ok, ok && p != h.p, nil
}

// VerifyDummy burns equivalent work for unknown users and always returns false (SEC-AUTH-03).
func (h *Hasher) VerifyDummy(pw string) (bool, error) {
	_, _, err := h.Verify(h.dummy, pw)
	return false, err
}

func decode(s string) (Params, []byte, []byte, error) {
	parts := strings.Split(s, "$")
	if len(parts) != 6 || parts[1] != "argon2id" || parts[2] != fmt.Sprintf("v=%d", argon2.Version) {
		return Params{}, nil, nil, errBadHash
	}
	var p Params
	var th uint32
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &p.MemoryKiB, &p.Time, &th); err != nil {
		return Params{}, nil, nil, errBadHash
	}
	if p.MemoryKiB == 0 || p.MemoryKiB > maxMemKiB || p.Time == 0 || p.Time > maxTime || th == 0 || th > maxThreads {
		return Params{}, nil, nil, errBadHash
	}
	p.Threads = uint8(th)
	e := base64.RawStdEncoding
	salt, err1 := e.DecodeString(parts[4])
	key, err2 := e.DecodeString(parts[5])
	if err1 != nil || err2 != nil || len(salt) < 8 || len(key) < 16 || len(key) > 64 {
		return Params{}, nil, nil, errBadHash
	}
	return p, salt, key, nil
}
