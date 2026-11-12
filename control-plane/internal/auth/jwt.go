package auth

import (
	"errors"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

// ErrInvalidToken is the single uniform failure; callers return 401 with no detail (SEC-AUTH-05).
var ErrInvalidToken = errors.New("invalid token")

const (
	maxTokenBytes     = 4096
	maxLifetimeCap    = 8 * time.Hour
	maxLeewayCap      = 30 * time.Second
	minSigningKeySize = 32
)

// TokenConfig configures a TokenService. Now is injected for deterministic tests.
type TokenConfig struct {
	Key                 []byte
	Issuer, Audience    string
	MaxLifetime, Leeway time.Duration
	Now                 func() time.Time
}

// Claims carries the registered claims plus an informational role (DB role is authoritative).
type Claims struct {
	jwt.RegisteredClaims
	Role string `json:"role"`
}

// Principal is the parsed identity; the caller must still load the enabled user from the DB.
type Principal struct {
	UserID    uuid.UUID
	RoleClaim string
}

// TokenService issues and verifies HS256 user tokens.
type TokenService struct {
	cfg    TokenConfig
	parser *jwt.Parser
}

// NewTokenService validates the config and pins HS256 with required exp/iat/iss/aud.
func NewTokenService(c TokenConfig) (*TokenService, error) {
	if len(c.Key) < minSigningKeySize || c.Issuer == "" || c.Audience == "" || c.Now == nil ||
		c.MaxLifetime <= 0 || c.MaxLifetime > maxLifetimeCap || c.Leeway < 0 || c.Leeway > maxLeewayCap {
		return nil, errors.New("invalid token config")
	}
	p := jwt.NewParser(
		jwt.WithValidMethods([]string{"HS256"}),
		jwt.WithIssuer(c.Issuer), jwt.WithAudience(c.Audience),
		jwt.WithExpirationRequired(), jwt.WithIssuedAt(),
		jwt.WithLeeway(c.Leeway), jwt.WithTimeFunc(c.Now),
	)
	return &TokenService{cfg: c, parser: p}, nil
}

// Issue signs a token valid for MaxLifetime.
func (s *TokenService) Issue(sub uuid.UUID, role string) (string, time.Time, error) {
	now := s.cfg.Now()
	exp := now.Add(s.cfg.MaxLifetime)
	cl := Claims{Role: role, RegisteredClaims: jwt.RegisteredClaims{
		Issuer: s.cfg.Issuer, Audience: jwt.ClaimStrings{s.cfg.Audience}, Subject: sub.String(),
		IssuedAt: jwt.NewNumericDate(now), ExpiresAt: jwt.NewNumericDate(exp),
	}}
	tok, err := jwt.NewWithClaims(jwt.SigningMethodHS256, cl).SignedString(s.cfg.Key)
	return tok, exp, err
}

// Parse verifies a bearer token and returns its principal.
func (s *TokenService) Parse(raw string) (Principal, error) {
	if raw == "" || len(raw) > maxTokenBytes {
		return Principal{}, ErrInvalidToken
	}
	cl := &Claims{}
	if _, err := s.parser.ParseWithClaims(raw, cl, func(*jwt.Token) (any, error) { return s.cfg.Key, nil }); err != nil {
		return Principal{}, ErrInvalidToken
	}
	if cl.IssuedAt == nil || cl.ExpiresAt == nil || cl.ExpiresAt.Sub(cl.IssuedAt.Time) > s.cfg.MaxLifetime {
		return Principal{}, ErrInvalidToken
	}
	id, err := uuid.Parse(cl.Subject)
	if err != nil || id == uuid.Nil {
		return Principal{}, ErrInvalidToken
	}
	return Principal{UserID: id, RoleClaim: cl.Role}, nil
}
