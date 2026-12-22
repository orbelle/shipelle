package auth

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

var ErrSignedOut = errors.New("not signed in: run `shipelle login`")

func SignedOut(env string, err error) error {
	if env == "" || !errors.Is(err, ErrSignedOut) {
		return err
	}
	return signedOut{env: env, err: err}
}

type signedOut struct {
	env string
	err error
}

func (s signedOut) Error() string {
	return strings.Replace(s.err.Error(), "`shipelle login`", "`shipelle login --env "+s.env+"`", 1)
}

func (s signedOut) Unwrap() error { return s.err }

type TokenSource interface {
	Token(ctx context.Context) (string, error)
}

type Static string

func (s Static) Token(context.Context) (string, error) {
	return string(s), nil
}

type claims struct {
	Email string `json:"email"`
	Exp   int64  `json:"exp"`
}

func readClaims(token string) (claims, bool) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return claims{}, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return claims{}, false
	}
	var c claims
	if json.Unmarshal(raw, &c) != nil {
		return claims{}, false
	}
	return c, true
}

func Account(token string) string {
	if c, ok := readClaims(token); ok && c.Email != "" {
		return c.Email
	}
	return "unknown"
}

func Expiry(token string) time.Time {
	c, ok := readClaims(token)
	if !ok || c.Exp == 0 {
		return time.Time{}
	}
	return time.Unix(c.Exp, 0)
}
