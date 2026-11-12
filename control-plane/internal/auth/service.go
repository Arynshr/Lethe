package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"lethe/control-plane/internal/store"
)

var (
	// ErrInvalidCredentials is the single uniform login failure (SEC-AUTH-03).
	ErrInvalidCredentials = errors.New("invalid credentials")
	// ErrThrottled maps to 429 (SEC-AUTH-04).
	ErrThrottled = errors.New("throttled")
	// ErrRevokedToken distinguishes revoked worker tokens for audit only; the wire answer is still 401.
	ErrRevokedToken = errors.New("revoked token")
)

const (
	workerPrefix   = "lw_"
	workerTokenLen = len(workerPrefix) + 64
	maxEmailLen    = 254
)

// Identity is the authenticated user; Role is read from the DB, never from the token (SEC-AUTH-05).
type Identity struct {
	UserID uuid.UUID
	Role   string
}

// Service ties hashing, tokens, throttling and the user directory together.
type Service struct {
	Tokens   *TokenService
	Hasher   *Hasher
	Throttle *Throttle
	DB       *store.DB
}

// LoginResult is returned on success.
type LoginResult struct {
	Token     string
	ExpiresAt time.Time
	UserID    uuid.UUID
	Role      string
}

// Login verifies credentials through one code path for unknown, disabled, hashless and wrong-password
// accounts (dummy hash burns equal work).
func (s *Service) Login(ctx context.Context, email, password, source string) (LoginResult, error) {
	email = store.NormalizeEmail(email)
	if len(email) > maxEmailLen || len(password) > 4*maxPasswordRunes {
		email, password = "", ""
	}
	acct := hashKey(email)
	if err := s.Throttle.Check(acct, source); err != nil {
		return LoginResult{}, err
	}
	u, uerr := store.UserForLogin(ctx, s.DB.Pool(), email)
	if uerr != nil && !errors.Is(uerr, store.ErrNotFound) {
		return LoginResult{}, uerr // DB trouble → 503, never a cached decision
	}
	ok, rehash := false, false
	var verr error
	if uerr == nil && u.Enabled && u.PasswordHash != nil {
		ok, rehash, verr = s.Hasher.Verify(*u.PasswordHash, password)
	} else {
		_, verr = s.Hasher.VerifyDummy(password)
	}
	if errors.Is(verr, ErrBusy) {
		return LoginResult{}, ErrBusy
	}
	if !ok {
		s.Throttle.Fail(acct, source)
		return LoginResult{}, ErrInvalidCredentials
	}
	s.Throttle.Reset(acct)
	if rehash {
		if h, err := s.Hasher.Hash(password); err == nil {
			_ = store.UpdatePasswordHash(ctx, s.DB.Pool(), u.ID, h)
		}
	}
	tok, exp, err := s.Tokens.Issue(u.ID, u.Role)
	if err != nil {
		return LoginResult{}, err
	}
	return LoginResult{Token: tok, ExpiresAt: exp, UserID: u.ID, Role: u.Role}, nil
}

// Authenticate verifies a bearer JWT and loads the enabled user; the DB role wins.
func (s *Service) Authenticate(ctx context.Context, bearer string) (Identity, error) {
	p, err := s.Tokens.Parse(bearer)
	if err != nil {
		return Identity{}, ErrInvalidToken
	}
	u, err := store.UserByID(ctx, s.DB.Pool(), p.UserID)
	if errors.Is(err, store.ErrNotFound) {
		return Identity{}, ErrInvalidToken
	}
	if err != nil {
		return Identity{}, err
	}
	if !u.Enabled {
		return Identity{}, ErrInvalidToken
	}
	return Identity{UserID: u.ID, Role: u.Role}, nil
}

// NewWorkerToken returns lw_ + 64 hex chars (32 CSPRNG bytes) and its SHA-256 (SEC-WRK-01).
func NewWorkerToken() (raw string, hash []byte, err error) {
	b := make([]byte, 32)
	if _, err = rand.Read(b); err != nil {
		return "", nil, err
	}
	raw = workerPrefix + hex.EncodeToString(b)
	return raw, HashWorkerToken(raw), nil
}

// HashWorkerToken is the at-rest form. The digest of a 256-bit secret is looked up by equality;
// the preimage is unguessable so lookup timing leaks nothing usable.
func HashWorkerToken(raw string) []byte {
	h := sha256.Sum256([]byte(raw))
	return h[:]
}

// AuthenticateWorker looks the token up on every request; revoked → ErrRevokedToken (wire: 401).
func (s *Service) AuthenticateWorker(ctx context.Context, bearer string) (store.Worker, error) {
	if len(bearer) != workerTokenLen || !strings.HasPrefix(bearer, workerPrefix) {
		return store.Worker{}, ErrInvalidToken
	}
	w, revoked, err := store.WorkerByTokenHash(ctx, s.DB.Pool(), HashWorkerToken(bearer))
	if errors.Is(err, store.ErrNotFound) {
		return store.Worker{}, ErrInvalidToken
	}
	if err != nil {
		return store.Worker{}, err
	}
	if revoked {
		return w, ErrRevokedToken
	}
	return w, nil
}

func hashKey(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:8])
}

type entry struct {
	fails int
	last  time.Time
}

// Throttle applies decaying exponential backoff per account and per source; no permanent lockout.
// State is in-process (single replica; documented in deploy/README.md) and bounded.
type Throttle struct {
	mu         sync.Mutex
	now        func() time.Time
	acct, src  map[string]*entry
	freeAcct   int
	freeSrc    int
	maxDelay   time.Duration
	decay      time.Duration
	maxEntries int
}

// NewThrottle builds a throttle with OWASP-style defaults.
func NewThrottle(now func() time.Time) *Throttle {
	return &Throttle{now: now, acct: map[string]*entry{}, src: map[string]*entry{}, freeAcct: 5, freeSrc: 20,
		maxDelay: 15 * time.Minute, decay: 15 * time.Minute, maxEntries: 10000}
}

func (t *Throttle) blocked(e *entry, free int) bool {
	if e == nil || e.fails <= free {
		return false
	}
	if t.now().Sub(e.last) > t.decay {
		return false
	}
	shift := e.fails - free
	if shift > 20 {
		shift = 20
	}
	d := time.Duration(1<<uint(shift)) * time.Second
	if d > t.maxDelay {
		d = t.maxDelay
	}
	return t.now().Sub(e.last) < d
}

// Check returns ErrThrottled if the account or source is in backoff.
func (t *Throttle) Check(acct, src string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.blocked(t.acct[acct], t.freeAcct) || t.blocked(t.src[src], t.freeSrc) {
		return ErrThrottled
	}
	return nil
}

func (t *Throttle) bump(m map[string]*entry, k string) {
	e := m[k]
	now := t.now()
	if e == nil || now.Sub(e.last) > t.decay {
		if len(m) >= t.maxEntries {
			for kk, ee := range m {
				if now.Sub(ee.last) > t.decay {
					delete(m, kk)
				}
			}
			if len(m) >= t.maxEntries { // never disable: evict arbitrary entry
				for kk := range m {
					delete(m, kk)
					break
				}
			}
		}
		e = &entry{}
		m[k] = e
	}
	e.fails++
	e.last = now
}

// Fail records a failed attempt.
func (t *Throttle) Fail(acct, src string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.bump(t.acct, acct)
	t.bump(t.src, src)
}

// Reset clears the account counter after a success (the source counter keeps decaying).
func (t *Throttle) Reset(acct string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.acct, acct)
}
