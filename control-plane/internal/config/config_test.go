package config

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"
)

func randKey(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.StdEncoding.EncodeToString(b)
}

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func good(t *testing.T) map[string]string {
	return map[string]string{
		"JWT_SIGNING_KEY": randKey(48), "LETHE_JWT_AUDIENCE": "lethe-test",
		"DATABASE_URL": "postgres://u:" + hex.EncodeToString([]byte(randKey(9))) + "@127.0.0.1:5432/lethe",
	}
}

func TestLoad_AcceptsValid(t *testing.T) {
	if _, err := Load(env(good(t))); err != nil {
		t.Fatal(err)
	}
}

func TestLoad_RefusesBadSecrets(t *testing.T) {
	cases := map[string]func(m map[string]string){
		"empty key":       func(m map[string]string) { delete(m, "JWT_SIGNING_KEY") },
		"short key":       func(m map[string]string) { m["JWT_SIGNING_KEY"] = randKey(16) },
		"placeholder key": func(m map[string]string) { m["JWT_SIGNING_KEY"] = "REPLACE_ME" },
		"low entropy":     func(m map[string]string) { m["JWT_SIGNING_KEY"] = base64.StdEncoding.EncodeToString(make([]byte, 48)) },
		"no audience":     func(m map[string]string) { delete(m, "LETHE_JWT_AUDIENCE") },
		"no db":           func(m map[string]string) { delete(m, "DATABASE_URL") },
		"remote no tls":   func(m map[string]string) { m["DATABASE_URL"] = "postgres://u:x9y8z7w6@db.example.net/lethe" },
		"long lifetime":   func(m map[string]string) { m["LETHE_JWT_MAX_LIFETIME"] = "9h" },
	}
	for name, mut := range cases {
		t.Run(name, func(t *testing.T) {
			m := good(t)
			mut(m)
			if _, err := Load(env(m)); err == nil {
				t.Fatal("expected refusal")
			}
		})
	}
}

func TestSecret_NeverPrints(t *testing.T) {
	const canary = "CANARY-9f3a"
	s := NewSecret(canary)
	j, _ := json.Marshal(struct{ S Secret }{s})
	outs := []string{fmt.Sprint(s), fmt.Sprintf("%v %+v %#v %s", s, s, s, s), string(j), slog.AnyValue(s).String()}
	for _, o := range outs {
		if strings.Contains(o, canary) {
			t.Fatalf("secret leaked: %q", o)
		}
	}
}

func TestErrorsNameVariablesNotValues(t *testing.T) {
	m := good(t)
	m["JWT_SIGNING_KEY"] = "changeme-CANARY"
	_, err := Load(env(m))
	if err == nil || strings.Contains(err.Error(), "CANARY") {
		t.Fatal("error must exist and not echo the value")
	}
}

func TestLoad_NewSettings(t *testing.T) {
	m := good(t)
	good := m
	good["LETHE_ADMISSION_LIMIT"] = "3"
	good["TRUSTED_PROXIES"] = "10.0.0.1, 10.0.0.2"
	c, err := Load(func(k string) string { return good[k] })
	if err != nil || c.AdmissionLimit != 3 || len(c.TrustedProxies) != 2 || c.MaxRuntimeMs["train"] == 0 {
		t.Fatalf("unexpected: %v %+v", err, c.TrustedProxies)
	}
	for _, bad := range []string{"0", "abc", "100000"} {
		good["LETHE_ADMISSION_LIMIT"] = bad
		if _, err := Load(func(k string) string { return good[k] }); err == nil {
			t.Errorf("admission limit %q accepted", bad)
		}
	}
}

func TestLoadBootstrapAndMigrator(t *testing.T) {
	if _, err := LoadBootstrap(func(string) string { return "" }); err == nil {
		t.Error("empty bootstrap accepted")
	}
	b, err := LoadBootstrap(func(k string) string {
		return map[string]string{"LETHE_BOOTSTRAP_ADMIN_EMAIL": "a@b.co", "LETHE_BOOTSTRAP_ADMIN_PASSWORD": "pw-pw-pw-pw-pw"}[k]
	})
	if err != nil || b.Password.String() != "[REDACTED]" {
		t.Errorf("bootstrap: %v", err)
	}
	if _, err := LoadMigrator(func(string) string { return "postgres://m:REPLACE_ME@127.0.0.1/lethe" }); err == nil {
		t.Error("placeholder migrator dsn accepted")
	}
}
