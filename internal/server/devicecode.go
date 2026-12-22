package server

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
	PostgresUserScope  = "https://ossrdbms-aad.database.windows.net/user_impersonation"
	DefaultEntraLogin  = "https://login.microsoftonline.com"
	deviceCodeGrant    = "urn:ietf:params:oauth:grant-type:device_code"
	defaultDeviceWait  = 5 * time.Second
	slowDownWait       = 5 * time.Second
	maxDeviceBodyBytes = 64 * 1024
)

var (
	errSignInDeclined = errors.New("the Entra sign-in was declined")
	errSignInExpired  = errors.New("the Entra sign-in code expired before it was used")
)

type DeviceSignIn struct {
	ClientID string
	TenantID string
	LoginURL string
	HTTP     *http.Client
	Wait     func(ctx context.Context, d time.Duration) bool
}

type deviceCode struct {
	DeviceCode      string `json:"device_code"`
	UserCode        string `json:"user_code"`
	VerificationURI string `json:"verification_uri"`
	ExpiresIn       int    `json:"expires_in"`
	Interval        int    `json:"interval"`
	Message         string `json:"message"`
}

type tokenAnswer struct {
	AccessToken      string `json:"access_token"`
	Error            string `json:"error"`
	ErrorDescription string `json:"error_description"`
}

func (d DeviceSignIn) endpoint(path string) string {
	base := strings.TrimRight(d.LoginURL, "/")
	if base == "" {
		base = DefaultEntraLogin
	}
	return base + "/" + url.PathEscape(d.TenantID) + "/oauth2/v2.0/" + path
}

func (d DeviceSignIn) post(ctx context.Context, path string, form url.Values, out any) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.endpoint(path), strings.NewReader(form.Encode()))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	hc := d.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxDeviceBodyBytes))
	if err != nil {
		return resp.StatusCode, err
	}
	if err := json.Unmarshal(b, out); err != nil {
		return resp.StatusCode, fmt.Errorf("Entra %s answered %d with no JSON", path, resp.StatusCode)
	}
	return resp.StatusCode, nil
}

func (d DeviceSignIn) wait(ctx context.Context, w time.Duration) bool {
	if d.Wait != nil {
		return d.Wait(ctx, w)
	}
	t := time.NewTimer(w)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func (d DeviceSignIn) Token(ctx context.Context, scope string, prompt func(message string) error) (string, error) {
	var dc deviceCode
	status, err := d.post(ctx, "devicecode", url.Values{"client_id": {d.ClientID}, "scope": {scope}}, &dc)
	if err != nil {
		return "", err
	}
	if status != http.StatusOK || dc.DeviceCode == "" {
		return "", fmt.Errorf("Entra refused to start a sign-in (status %d)", status)
	}
	msg := dc.Message
	if msg == "" {
		msg = "To sign in, open " + dc.VerificationURI + " and enter the code " + dc.UserCode
	}
	if err := prompt(msg); err != nil {
		return "", err
	}
	interval := time.Duration(dc.Interval) * time.Second
	if interval <= 0 {
		interval = defaultDeviceWait
	}
	expires := 15 * time.Minute
	if dc.ExpiresIn > 0 {
		expires = time.Duration(dc.ExpiresIn) * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, expires)
	defer cancel()
	form := url.Values{"grant_type": {deviceCodeGrant}, "client_id": {d.ClientID}, "device_code": {dc.DeviceCode}}
	for {
		if !d.wait(ctx, interval) {
			if ctx.Err() == context.DeadlineExceeded {
				return "", errSignInExpired
			}
			return "", ctx.Err()
		}
		var ta tokenAnswer
		status, err := d.post(ctx, "token", form, &ta)
		if err != nil {
			return "", err
		}
		switch {
		case status == http.StatusOK && ta.AccessToken != "":
			return ta.AccessToken, nil
		case ta.Error == "authorization_pending":
		case ta.Error == "slow_down":
			interval += slowDownWait
		case ta.Error == "authorization_declined" || ta.Error == "access_denied":
			return "", errSignInDeclined
		case ta.Error == "expired_token" || ta.Error == "code_expired":
			return "", errSignInExpired
		case ta.Error != "":
			return "", fmt.Errorf("Entra sign-in failed: %s", ta.Error)
		default:
			return "", fmt.Errorf("Entra answered the sign-in with status %d and no token", status)
		}
	}
}
