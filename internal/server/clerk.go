package server

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"

	"github.com/orbelle/shipelle/internal/auth"
	"github.com/orbelle/shipelle/internal/front"
)

var (
	ErrNoVerifiedEmail = front.ErrNoVerifiedEmail
	ErrImpersonated    = front.ErrImpersonated
)

type SignIn struct {
	Issuer   string
	ClientID string
}

func (s *Server) authConfig(w http.ResponseWriter, _ *http.Request) {
	if s.SignIn.Issuer == "" || s.SignIn.ClientID == "" {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": ErrNoClerk.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"issuer": s.SignIn.Issuer, "clientId": s.SignIn.ClientID})
}

type Clerk struct {
	Issuer, ClientID, Secret string
	HTTP                     *http.Client
	Auth                     *Authenticator
	mu                       sync.Mutex
	ends                     auth.Endpoints
}

type Identity = front.Identity

func (c *Clerk) client() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return http.DefaultClient
}

func (c *Clerk) endpoints(ctx context.Context) (auth.Endpoints, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ends.Token != "" {
		return c.ends, nil
	}
	e, err := auth.Discover(ctx, c.client(), c.Issuer)
	if err != nil {
		return auth.Endpoints{}, err
	}
	if e.Authorization == "" {
		return auth.Endpoints{}, fmt.Errorf("clerk discovery for %s names no authorization_endpoint", c.Issuer)
	}
	c.ends = e
	return e, nil
}

func pkceChallenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func (c *Clerk) AuthURL(ctx context.Context, state, verifier, redirectURI string) (string, error) {
	e, err := c.endpoints(ctx)
	if err != nil {
		return "", err
	}
	q := url.Values{"client_id": {c.ClientID}, "redirect_uri": {redirectURI}, "response_type": {"code"}, "scope": {auth.Scopes},
		"state": {state}, "code_challenge": {pkceChallenge(verifier)}, "code_challenge_method": {"S256"}, "prompt": {"login"}}
	sep := "?"
	if strings.Contains(e.Authorization, "?") {
		sep = "&"
	}
	return e.Authorization + sep + q.Encode(), nil
}

func (c *Clerk) Origins(ctx context.Context) []string {
	e, err := c.endpoints(ctx)
	if err != nil {
		return nil
	}
	var out []string
	for _, raw := range []string{c.Issuer, e.Authorization} {
		if u, err := url.Parse(raw); err == nil && u.Scheme != "" && u.Host != "" {
			out = append(out, u.Scheme+"://"+u.Host)
		}
	}
	return out
}

func (c *Clerk) grant(ctx context.Context, form url.Values) (Identity, error) {
	e, err := c.endpoints(ctx)
	if err != nil {
		return Identity{}, err
	}
	form.Set("client_id", c.ClientID)
	form.Set("client_secret", c.Secret)
	var t auth.Tokens
	if err := auth.PostForm(ctx, c.client(), e.Token, form, &t); err != nil {
		return Identity{}, err
	}
	if t.AccessToken == "" || t.RefreshToken == "" {
		return Identity{}, errors.New("clerk: no access and refresh token in the response")
	}
	return c.identity(ctx, t)
}

func (c *Clerk) identity(ctx context.Context, t auth.Tokens) (Identity, error) {
	claims, u, err := c.Auth.verify(ctx, t.AccessToken)
	if errors.Is(err, errImpersonatedToken) {
		return Identity{}, ErrImpersonated
	}
	if err != nil {
		return Identity{}, err
	}
	if u.Sub == "" || strings.TrimSpace(u.Email) == "" || !u.EmailVerified {
		return Identity{}, ErrNoVerifiedEmail
	}
	id := Identity{UserID: u.Sub, Email: strings.ToLower(strings.TrimSpace(u.Email)), RefreshToken: t.RefreshToken}
	if claims.ExpiresAt != nil {
		id.Expires = claims.ExpiresAt.Time
	}
	if sid, ok := claims.Sid(); ok {
		id.SessionID = sid
	}
	return id, nil
}

func (c *Clerk) Authenticate(ctx context.Context, code, verifier, redirectURI string) (Identity, error) {
	return c.grant(ctx, url.Values{"grant_type": {"authorization_code"}, "code": {code}, "code_verifier": {verifier}, "redirect_uri": {redirectURI}})
}

func (c *Clerk) Refresh(ctx context.Context, refreshToken string) (Identity, error) {
	return c.grant(ctx, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refreshToken}})
}

func (c *Clerk) Revoke(ctx context.Context, refreshToken string) error {
	e, err := c.endpoints(ctx)
	if err != nil {
		return err
	}
	return auth.PostForm(ctx, c.client(), e.Revocation, url.Values{"client_id": {c.ClientID}, "client_secret": {c.Secret}, "token": {refreshToken}, "token_type_hint": {"refresh_token"}}, nil)
}

func (c *Clerk) CheckClient(ctx context.Context) error {
	e, err := c.endpoints(ctx)
	if err != nil {
		return err
	}
	err = auth.PostForm(ctx, c.client(), e.Token, url.Values{"grant_type": {"authorization_code"}, "code": {"shipelle-check-not-a-code"}, "code_verifier": {"shipelle-check-not-a-verifier-0123456789-0123456789"},
		"redirect_uri": {"https://shipelle-check.invalid/"}, "client_id": {c.ClientID}, "client_secret": {c.Secret}}, nil)
	if err == nil {
		return errors.New("Clerk accepted a made-up code")
	}
	if strings.Contains(err.Error(), "invalid_grant") {
		return nil
	}
	return err
}
