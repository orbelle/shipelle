package auth

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/orbelle/shipelle/internal/clerkfake"
)

func client(f *clerkfake.Server) Clerk {
	return Clerk{Issuer: f.Issuer() + "/", ClientID: clerkfake.ClientID, HTTP: f.Client()}
}

type waits struct{ got []time.Duration }

func (w *waits) wait(_ context.Context, d time.Duration) bool {
	w.got = append(w.got, d)
	return true
}

func TestDiscoveryDrivesEndpoints(t *testing.T) {
	f := clerkfake.New(t)
	f.Prefix = "/tenant/x"
	ends, err := Discover(context.Background(), f.Client(), f.Issuer())
	if err != nil {
		t.Fatal(err)
	}
	if ends.Device != f.Issuer()+"/oauth/device_authorization" || ends.Token != f.Issuer()+"/oauth/token" || ends.UserInfo != f.Issuer()+"/oauth/userinfo" || ends.JWKS != f.Issuer()+"/.well-known/jwks.json" {
		t.Fatalf("endpoints %+v", ends)
	}
	d, err := client(f).StartDevice(context.Background())
	if err != nil || d.UserCode != clerkfake.UserCode {
		t.Fatalf("device under a prefixed issuer: %+v %v", d, err)
	}
	if _, err := Discover(context.Background(), f.Client(), f.URL); err == nil {
		t.Fatal("discovery under another issuer path was accepted")
	}
	if _, err := Discover(context.Background(), f.Client(), ""); err == nil {
		t.Fatal("an empty issuer was accepted")
	}
}

func TestDiscoveryIssuerMismatch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"issuer":"https://evil.example","token_endpoint":"https://evil.example/t","jwks_uri":"https://evil.example/j"}`))
	}))
	defer srv.Close()
	if _, err := Discover(context.Background(), srv.Client(), srv.URL); err == nil || !strings.Contains(err.Error(), "evil.example") {
		t.Fatalf("err %v", err)
	}
}

func TestRevoke(t *testing.T) {
	f := clerkfake.New(t)
	if err := client(f).Revoke(context.Background(), "refresh-x"); err != nil {
		t.Fatal(err)
	}
	if got := f.RevokedTokens(); len(got) != 1 || got[0] != "refresh-x" {
		t.Fatalf("revoked %v", got)
	}
}

func TestDeviceGrantPendingSlowDownThenSuccess(t *testing.T) {
	f := clerkfake.New(t)
	f.Device = []string{"authorization_pending", "slow_down", "authorization_pending", "success"}
	w := client(f)
	ctx := context.Background()
	d, err := w.StartDevice(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if d.UserCode != clerkfake.UserCode || d.DeviceCode != clerkfake.DeviceCode || d.Interval != 5 || d.ExpiresIn != 300 || !strings.HasSuffix(d.VerificationURIComplete, "user_code="+clerkfake.UserCode) {
		t.Fatalf("device %+v", d)
	}
	var ws waits
	tok, err := w.PollDevice(ctx, d, ws.wait)
	if err != nil {
		t.Fatal(err)
	}
	if tok.Email() != clerkfake.Email || tok.AccessToken != f.Issued[0] || tok.RefreshToken != f.RefreshToken() {
		t.Fatalf("tokens %+v", tok)
	}
	want := []time.Duration{5 * time.Second, 5 * time.Second, 10 * time.Second, 10 * time.Second}
	if len(ws.got) != len(want) {
		t.Fatalf("waits %v", ws.got)
	}
	for i := range want {
		if ws.got[i] != want[i] {
			t.Fatalf("waits %v, want %v", ws.got, want)
		}
	}
	for _, c := range f.Calls[1:] {
		if c.Form.Get("grant_type") != "urn:ietf:params:oauth:grant-type:device_code" || c.Form.Get("device_code") != clerkfake.DeviceCode || c.Form.Get("client_id") != clerkfake.ClientID {
			t.Fatalf("poll form %v", c.Form)
		}
	}
	if f.Calls[0].Form.Get("client_id") != clerkfake.ClientID || f.Calls[0].Form.Get("scope") != Scopes || f.Calls[0].Path != "/oauth/device_authorization" {
		t.Fatalf("authorize %v", f.Calls[0])
	}
}

func TestDeviceGrantExpired(t *testing.T) {
	f := clerkfake.New(t)
	f.Device = []string{"authorization_pending", "expired_token"}
	w := client(f)
	d, _ := w.StartDevice(context.Background())
	var ws waits
	if _, err := w.PollDevice(context.Background(), d, ws.wait); !errors.Is(err, ErrExpired) {
		t.Fatalf("err %v", err)
	}
}

func TestDeviceGrantDenied(t *testing.T) {
	f := clerkfake.New(t)
	f.Device = []string{"access_denied"}
	w := client(f)
	d, _ := w.StartDevice(context.Background())
	var ws waits
	if _, err := w.PollDevice(context.Background(), d, ws.wait); !errors.Is(err, ErrDenied) {
		t.Fatalf("err %v", err)
	}
	if len(f.Calls) != 2 {
		t.Fatalf("kept polling after a denial: %v", f.Paths())
	}
}

func TestDeviceGrantDeadline(t *testing.T) {
	f := clerkfake.New(t)
	f.ExpiresIn = 12
	f.Device = []string{"authorization_pending", "authorization_pending", "authorization_pending", "authorization_pending"}
	w := client(f)
	d, _ := w.StartDevice(context.Background())
	var ws waits
	if _, err := w.PollDevice(context.Background(), d, ws.wait); !errors.Is(err, ErrExpired) {
		t.Fatalf("err %v", err)
	}
	if len(ws.got) != 3 {
		t.Fatalf("waits %v", ws.got)
	}
}

func TestDeviceGrantCancelled(t *testing.T) {
	f := clerkfake.New(t)
	w := client(f)
	d, _ := w.StartDevice(context.Background())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := w.PollDevice(ctx, d, func(context.Context, time.Duration) bool { return false }); !errors.Is(err, context.Canceled) {
		t.Fatalf("err %v", err)
	}
}

func TestStartDeviceRefusedClient(t *testing.T) {
	f := clerkfake.New(t)
	w := client(f)
	w.ClientID = "other_client"
	if _, err := w.StartDevice(context.Background()); err == nil || !strings.Contains(err.Error(), "invalid_client") {
		t.Fatalf("err %v", err)
	}
}

func TestRefreshSuccess(t *testing.T) {
	f := clerkfake.New(t)
	f.SetRefreshToken("refresh-old")
	tok, err := client(f).Refresh(context.Background(), "refresh-old")
	if err != nil {
		t.Fatal(err)
	}
	if tok.RefreshToken == "refresh-old" || tok.RefreshToken != f.RefreshToken() || tok.AccessToken == "" {
		t.Fatalf("tokens %+v", tok)
	}
	c := f.Calls[0]
	if c.Form.Get("grant_type") != "refresh_token" || c.Form.Get("refresh_token") != "refresh-old" || c.Form.Get("client_id") != clerkfake.ClientID {
		t.Fatalf("form %v", c.Form)
	}
}

func TestRefreshInvalidGrantIsSignedOut(t *testing.T) {
	f := clerkfake.New(t)
	f.SetRefreshToken("refresh-old")
	f.Refresh = []string{"invalid_grant"}
	_, err := client(f).Refresh(context.Background(), "refresh-old")
	if !errors.Is(err, ErrSignedOut) || !strings.Contains(err.Error(), "shipelle login") {
		t.Fatalf("err %v", err)
	}
}
