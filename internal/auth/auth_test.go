package auth

import (
	"context"
	"encoding/base64"
	"testing"
	"time"
)

func jwt(payload string) string {
	enc := base64.RawURLEncoding.EncodeToString
	return enc([]byte(`{"alg":"none"}`)) + "." + enc([]byte(payload)) + ".sig"
}

func TestAccountEmail(t *testing.T) {
	cases := map[string]string{
		jwt(`{"email":"dev@example.com","upn":"x"}`): "dev@example.com",
		jwt(`{"upn":"dev@example.com"}`):             "unknown",
		jwt(`{}`):                                    "unknown",
		"not-a-token":                                "unknown",
		"a.!!!.c":                                    "unknown",
		jwt("nope"):                                  "unknown",
	}
	for tok, want := range cases {
		if got := Account(tok); got != want {
			t.Fatalf("Account(%q) = %q, want %q", tok, got, want)
		}
	}
}

func TestExpiry(t *testing.T) {
	if got := Expiry(jwt(`{"exp":1800000000}`)); !got.Equal(time.Unix(1800000000, 0)) {
		t.Fatalf("exp %v", got)
	}
	for _, tok := range []string{jwt(`{}`), "opaque"} {
		if !Expiry(tok).IsZero() {
			t.Fatalf("%q has an expiry", tok)
		}
	}
}

func TestStatic(t *testing.T) {
	tok, err := Static("t").Token(context.Background())
	if err != nil || tok != "t" {
		t.Fatalf("%q %v", tok, err)
	}
}
