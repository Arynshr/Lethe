package store

import (
	"errors"
	"strings"
)

// ErrBadKey is the uniform artifact-key rejection (SEC-ART-03).
var ErrBadKey = errors.New("invalid artifact key")

const maxKeyLen = 512

// ValidateKey accepts only server-shaped keys: an ASCII allowlist (no scheme, userinfo, query,
// fragment, backslash, NUL, '%', Unicode), no empty/./.. segments, no absolute path, and a
// prefix match with a trailing separator so "models/a" never matches "models/ab".
func ValidateKey(key string, prefixes ...string) (string, error) {
	if key == "" || len(key) > maxKeyLen || key[0] == '/' || key[len(key)-1] == '/' {
		return "", ErrBadKey
	}
	for i := 0; i < len(key); i++ {
		c := key[i]
		ok := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.' || c == '/'
		if !ok {
			return "", ErrBadKey
		}
	}
	for _, seg := range strings.Split(key, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return "", ErrBadKey
		}
	}
	for _, p := range prefixes {
		p = strings.TrimSuffix(p, "/") + "/"
		if strings.HasPrefix(key, p) && len(key) > len(p) {
			return key, nil
		}
	}
	return "", ErrBadKey
}
