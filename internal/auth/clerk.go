package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	deviceGrant     = "urn:ietf:params:oauth:grant-type:device_code"
	refreshGrant    = "refresh_token"
	slowDownBackoff = 5 * time.Second
	Scopes          = "openid profile email offline_access"
	discoveryPath   = "/.well-known/openid-configuration"
)

var (
	ErrDenied  = errors.New("sign-in was denied")
	ErrExpired = errors.New("the sign-in code expired: run `shipelle login` again")
)

type Endpoints struct {
	Issuer        string `json:"issuer"`
	Authorization string `json:"authorization_endpoint"`
	Token         string `json:"token_endpoint"`
	Revocation    string `json:"revocation_endpoint"`
	Device        string `json:"device_authorization_endpoint"`
	UserInfo      string `json:"userinfo_endpoint"`
	JWKS          string `json:"jwks_uri"`
}

func Discover(ctx context.Context, hc *http.Client, issuer string) (Endpoints, error) {
	issuer = strings.TrimRight(strings.TrimSpace(issuer), "/")
	if issuer == "" {
		return Endpoints{}, errors.New("clerk: no issuer configured")
	}
	if hc == nil {
		hc = http.DefaultClient
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, issuer+discoveryPath, nil)
	if err != nil {
		return Endpoints{}, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := hc.Do(req)
	if err != nil {
		return Endpoints{}, fmt.Errorf("clerk discovery: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Endpoints{}, fmt.Errorf("clerk discovery %s: %s", issuer+discoveryPath, resp.Status)
	}
	var e Endpoints
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&e); err != nil {
		return Endpoints{}, fmt.Errorf("clerk discovery: unreadable metadata: %w", err)
	}
	if strings.TrimRight(e.Issuer, "/") != issuer {
		return Endpoints{}, fmt.Errorf("clerk discovery: the metadata names issuer %q, not %q", e.Issuer, issuer)
	}
	if e.Token == "" || e.JWKS == "" {
		return Endpoints{}, errors.New("clerk discovery: the metadata has no token endpoint or jwks_uri")
	}
	return e, nil
}

type Clerk struct {
	Issuer   string
	ClientID string
	HTTP     *http.Client
}

type Device struct {
	DeviceCode              string `json:"device_code"`
	UserCode                string `json:"user_code"`
	VerificationURI         string `json:"verification_uri"`
	VerificationURIComplete string `json:"verification_uri_complete"`
	ExpiresIn               int    `json:"expires_in"`
	Interval                int    `json:"interval"`
	ends                    Endpoints
}

func (d Device) URL() string {
	if d.VerificationURIComplete != "" {
		return d.VerificationURIComplete
	}
	return d.VerificationURI
}

type Tokens struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	IDToken      string `json:"id_token"`
	ExpiresIn    int    `json:"expires_in"`
}

func (t Tokens) Email() string {
	if c, ok := readClaims(t.IDToken); ok && c.Email != "" {
		return c.Email
	}
	return ""
}

type oauthError struct {
	Code        string `json:"error"`
	Description string `json:"error_description"`
}

func (e oauthError) Error() string {
	if e.Description != "" {
		return "clerk: " + e.Code + ": " + e.Description
	}
	return "clerk: " + e.Code
}

func (c Clerk) client() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return http.DefaultClient
}

func (c Clerk) Endpoints(ctx context.Context) (Endpoints, error) {
	return Discover(ctx, c.client(), c.Issuer)
}

func PostForm(ctx context.Context, hc *http.Client, endpoint string, form url.Values, out any) error {
	if endpoint == "" {
		return errors.New("clerk: the discovery metadata has no endpoint for this step")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("clerk: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("clerk: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		var e oauthError
		if json.Unmarshal(raw, &e) == nil && e.Code != "" {
			return e
		}
		return fmt.Errorf("clerk: %s", resp.Status)
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("clerk: unreadable response: %w", err)
	}
	return nil
}

func (c Clerk) StartDevice(ctx context.Context) (Device, error) {
	ends, err := c.Endpoints(ctx)
	if err != nil {
		return Device{}, err
	}
	var d Device
	if err := PostForm(ctx, c.client(), ends.Device, url.Values{"client_id": {c.ClientID}, "scope": {Scopes}}, &d); err != nil {
		return Device{}, err
	}
	if d.DeviceCode == "" || d.UserCode == "" || d.URL() == "" {
		return Device{}, errors.New("clerk: no device code in the response")
	}
	if d.Interval <= 0 {
		d.Interval = 5
	}
	if d.ExpiresIn <= 0 {
		d.ExpiresIn = 300
	}
	d.ends = ends
	return d, nil
}

func (c Clerk) token(ctx context.Context, ends Endpoints, form url.Values) (Tokens, error) {
	form.Set("client_id", c.ClientID)
	var t Tokens
	if err := PostForm(ctx, c.client(), ends.Token, form, &t); err != nil {
		return Tokens{}, err
	}
	if t.AccessToken == "" || t.RefreshToken == "" {
		return Tokens{}, errors.New("clerk: no access and refresh token in the response (the client needs the offline_access scope)")
	}
	return t, nil
}

func (c Clerk) PollDevice(ctx context.Context, d Device, wait func(context.Context, time.Duration) bool) (Tokens, error) {
	interval := time.Duration(d.Interval) * time.Second
	left := time.Duration(d.ExpiresIn) * time.Second
	for {
		if left <= 0 {
			return Tokens{}, ErrExpired
		}
		if !wait(ctx, interval) {
			return Tokens{}, ctx.Err()
		}
		left -= interval
		t, err := c.token(ctx, d.ends, url.Values{"grant_type": {deviceGrant}, "device_code": {d.DeviceCode}})
		var e oauthError
		if !errors.As(err, &e) {
			return t, err
		}
		switch e.Code {
		case "authorization_pending":
		case "slow_down":
			interval += slowDownBackoff
		case "access_denied":
			return Tokens{}, ErrDenied
		case "expired_token":
			return Tokens{}, ErrExpired
		default:
			return Tokens{}, err
		}
	}
}

func (c Clerk) Refresh(ctx context.Context, refreshToken string) (Tokens, error) {
	ends, err := c.Endpoints(ctx)
	if err != nil {
		return Tokens{}, err
	}
	t, err := c.token(ctx, ends, url.Values{"grant_type": {refreshGrant}, "refresh_token": {refreshToken}})
	var e oauthError
	if errors.As(err, &e) && e.Code == "invalid_grant" {
		return Tokens{}, fmt.Errorf("%w (the stored sign-in was refused)", ErrSignedOut)
	}
	return t, err
}

func (c Clerk) Revoke(ctx context.Context, refreshToken string) error {
	ends, err := c.Endpoints(ctx)
	if err != nil {
		return err
	}
	return PostForm(ctx, c.client(), ends.Revocation, url.Values{"client_id": {c.ClientID}, "token": {refreshToken}, "token_type_hint": {"refresh_token"}}, nil)
}
