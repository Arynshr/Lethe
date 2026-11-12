package auth

import (
	"crypto/rand"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

var t0 = time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

func key() []byte {
	b := make([]byte, 48)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return b
}

func svc(t *testing.T, k []byte, now *time.Time) *TokenService {
	t.Helper()
	s, err := NewTokenService(TokenConfig{Key: k, Issuer: "lethe", Audience: "aud-test",
		MaxLifetime: 8 * time.Hour, Leeway: 30 * time.Second, Now: func() time.Time { return *now }})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func sign(t *testing.T, m jwt.SigningMethod, k any, cl Claims) string {
	t.Helper()
	s, err := jwt.NewWithClaims(m, cl).SignedString(k)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func base(now time.Time) Claims {
	return Claims{Role: "admin", RegisteredClaims: jwt.RegisteredClaims{
		Issuer: "lethe", Audience: jwt.ClaimStrings{"aud-test"}, Subject: uuid.NewString(),
		IssuedAt: jwt.NewNumericDate(now), ExpiresAt: jwt.NewNumericDate(now.Add(time.Hour))}}
}

func TestRoundTrip(t *testing.T) {
	now, k := t0, key()
	s := svc(t, k, &now)
	id := uuid.New()
	tok, _, err := s.Issue(id, "operator")
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.Parse(tok)
	if err != nil || p.UserID != id {
		t.Fatalf("p=%v err=%v", p, err)
	}
}

func TestParse_Negatives(t *testing.T) {
	k := key()
	mut := func(f func(c *Claims)) string { c := base(t0); f(&c); return sign(t, jwt.SigningMethodHS256, k, c) }
	cases := map[string]string{
		"empty":           "",
		"garbage":         "a.b.c",
		"wrong alg HS512": sign(t, jwt.SigningMethodHS512, k, base(t0)),
		"none alg":        sign(t, jwt.SigningMethodNone, jwt.UnsafeAllowNoneSignatureType, base(t0)),
		"wrong key":       sign(t, jwt.SigningMethodHS256, key(), base(t0)),
		"expired":         mut(func(c *Claims) { c.ExpiresAt = jwt.NewNumericDate(t0.Add(-time.Hour)) }),
		"not yet valid":   mut(func(c *Claims) { c.IssuedAt = jwt.NewNumericDate(t0.Add(time.Hour)) }),
		"wrong iss":       mut(func(c *Claims) { c.Issuer = "evil" }),
		"wrong aud":       mut(func(c *Claims) { c.Audience = jwt.ClaimStrings{"prod"} }),
		"no exp":          mut(func(c *Claims) { c.ExpiresAt = nil }),
		"no iat":          mut(func(c *Claims) { c.IssuedAt = nil }),
		"lifetime > max":  mut(func(c *Claims) { c.ExpiresAt = jwt.NewNumericDate(t0.Add(9 * time.Hour)) }),
		"bad sub":         mut(func(c *Claims) { c.Subject = "not-a-uuid" }),
		"nil uuid sub":    mut(func(c *Claims) { c.Subject = uuid.Nil.String() }),
	}
	now := t0
	s := svc(t, k, &now)
	for name, tok := range cases {
		if _, err := s.Parse(tok); err != ErrInvalidToken {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

func TestParse_TamperedPayload(t *testing.T) {
	now, k := t0, key()
	s := svc(t, k, &now)
	tok, _, _ := s.Issue(uuid.New(), "viewer")
	b := []byte(tok)
	b[len(b)/2] ^= 0x01
	if _, err := s.Parse(string(b)); err == nil {
		t.Fatal("tampered token accepted")
	}
}

func TestNewTokenService_RejectsWeakConfig(t *testing.T) {
	now := t0
	good := TokenConfig{Key: key(), Issuer: "i", Audience: "a", MaxLifetime: time.Hour, Now: func() time.Time { return now }}
	for name, f := range map[string]func(*TokenConfig){
		"short key": func(c *TokenConfig) { c.Key = c.Key[:8] }, "lifetime 9h": func(c *TokenConfig) { c.MaxLifetime = 9 * time.Hour },
		"leeway 1m": func(c *TokenConfig) { c.Leeway = time.Minute }, "no aud": func(c *TokenConfig) { c.Audience = "" },
	} {
		c := good
		f(&c)
		if _, err := NewTokenService(c); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}
