package secretname

import (
	"errors"
	"strings"
	"testing"
)

func TestNames(t *testing.T) {
	for _, ok := range []string{"web", "orders-api", "a1"} {
		if CheckApp(ok) != nil {
			t.Errorf("app %q refused", ok)
		}
	}
	for _, bad := range []string{"", "a", "Web", "a--b", "-web", "web/x"} {
		if CheckApp(bad) == nil {
			t.Errorf("app %q accepted", bad)
		}
	}
	for _, ok := range []string{"x", "db-password", "a1"} {
		if CheckSecret(ok) != nil {
			t.Errorf("secret %q refused", ok)
		}
	}
	for _, bad := range []string{"", "DB_PASSWORD", "b--c", "-x", "x-", "a/b", "a.b"} {
		if CheckSecret(bad) == nil {
			t.Errorf("secret %q accepted", bad)
		}
	}
	if Vault("web", "db-password") != "web--db-password" {
		t.Fatal("vault name")
	}
}

func TestNormalizeAndEnvName(t *testing.T) {
	for in, want := range map[string]string{"DATABASE_URL": "database-url", "A": "a", "API_KEY2": "api-key2", "db-password": "db-password", "1x": "1x"} {
		got, err := Normalize(in)
		if err != nil || got != want {
			t.Errorf("Normalize(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "db_password", "Database_Url", "DATABASE__URL", "DATABASE_", "_X", "1X", "a--b", "X-Y", strings.Repeat("A", 65)} {
		if _, err := Normalize(bad); err != ErrName {
			t.Errorf("Normalize(%q) accepted: %v", bad, err)
		}
	}
	for stored, want := range map[string]string{"database-url": "DATABASE_URL", "greeting": "GREETING", "clerk-client-secret": "CLERK_CLIENT_SECRET"} {
		got, ok := EnvName(stored)
		if !ok || got != want {
			t.Errorf("EnvName(%q) = %q, %v", stored, got, ok)
		}
		back, _ := Normalize(got)
		if back != stored {
			t.Errorf("round trip %q -> %q -> %q", stored, got, back)
		}
	}
	for _, bad := range []string{"1x", "a--b", "Bad", ""} {
		if _, ok := EnvName(bad); ok {
			t.Errorf("EnvName(%q) gave an env name", bad)
		}
	}
}

func TestGlobalReserved(t *testing.T) {
	if err := CheckApp(Global); err != ErrGlobal {
		t.Fatalf("global accepted as an app: %v", err)
	}
	if err := CheckApp("global-api"); err != nil {
		t.Fatalf("global-api refused: %v", err)
	}
}

func TestClerkNamesReserved(t *testing.T) {
	for _, app := range []string{"clerk", "accounts", "clkmail", "clk", "clk2", "clk._domainkey", "clk2._domainkey"} {
		if err := CheckApp(app); err == nil {
			t.Errorf("%s accepted as an app name", app)
		}
	}
	for _, app := range []string{"clerk", "accounts", "clkmail", "clk", "clk2"} {
		if err := CheckApp(app); !errors.Is(err, ErrReserved) {
			t.Errorf("%s: %v, want the Clerk reservation", app, err)
		}
	}
	for _, app := range []string{"clerks", "my-accounts", "clk3", "web"} {
		if err := CheckApp(app); err != nil {
			t.Errorf("%s refused: %v", app, err)
		}
	}
}
