package auth

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/orbelle/shipelle/internal/clerkfake"
)

const alphaServer = "https://alpha.example.com"

var clock = time.Date(2026, 11, 23, 6, 0, 0, 0, time.UTC)

func storedWith(t *testing.T, exp time.Time) (Stored, *clerkfake.Server, string) {
	f := clerkfake.New(t)
	f.Now = func() time.Time { return clock }
	f.SetRefreshToken("refresh-old")
	old := f.Token(clerkfake.Email, exp, 0)
	s := Stored{Path: CredentialsPath(t.TempDir()), Server: alphaServer, Clerk: client(f), Now: func() time.Time { return clock }}
	if err := SaveCredentials(s.Path, alphaServer, Credentials{AccessToken: old, RefreshToken: "refresh-old", Email: clerkfake.Email}); err != nil {
		t.Fatal(err)
	}
	return s, f, old
}

func checkRefreshed(t *testing.T, s Stored, f *clerkfake.Server, old string) {
	t.Helper()
	tok, err := s.Token(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if tok == old || len(f.Issued) != 1 || tok != f.Issued[0] {
		t.Fatalf("token not refreshed: %q", tok)
	}
	c, _ := LoadCredentials(s.Path, alphaServer)
	if c.AccessToken != tok || c.RefreshToken != f.RefreshToken() || c.RefreshToken == "refresh-old" {
		t.Fatalf("stored %+v", c)
	}
	again, err := s.Token(context.Background())
	if err != nil || again != tok || len(f.Calls) != 1 {
		t.Fatalf("fresh token refreshed again: %q %v %v", again, err, f.Paths())
	}
}

func TestStoredRefreshesExpiredToken(t *testing.T) {
	s, f, old := storedWith(t, clock.Add(-time.Minute))
	checkRefreshed(t, s, f, old)
}

func TestStoredRefreshesWithinAMinute(t *testing.T) {
	s, f, old := storedWith(t, clock.Add(59*time.Second))
	checkRefreshed(t, s, f, old)
}

func TestStoredFreshTokenNoRefresh(t *testing.T) {
	s, f, old := storedWith(t, clock.Add(2*time.Minute))
	tok, err := s.Token(context.Background())
	if err != nil || tok != old || len(f.Calls) != 0 {
		t.Fatalf("%q %v %v", tok, err, f.Paths())
	}
}

func TestStoredRefusedRefresh(t *testing.T) {
	s, f, _ := storedWith(t, clock.Add(-time.Minute))
	f.Refresh = []string{"invalid_grant"}
	_, err := s.Token(context.Background())
	if !errors.Is(err, ErrSignedOut) || !strings.Contains(err.Error(), "run `shipelle login`") {
		t.Fatalf("err %v", err)
	}
}

func TestStoredOpaqueTokenUsesSavedExpiry(t *testing.T) {
	s, f, _ := storedWith(t, clock)
	if err := SaveCredentials(s.Path, alphaServer, Credentials{AccessToken: "oat_opaque", RefreshToken: "refresh-old", Expires: clock.Add(time.Hour).Unix()}); err != nil {
		t.Fatal(err)
	}
	if tok, err := s.Token(context.Background()); err != nil || tok != "oat_opaque" || len(f.Calls) != 0 {
		t.Fatalf("fresh opaque token: %q %v %v", tok, err, f.Paths())
	}
	if err := SaveCredentials(s.Path, alphaServer, Credentials{AccessToken: "oat_opaque", RefreshToken: "refresh-old", Expires: clock.Add(30 * time.Second).Unix()}); err != nil {
		t.Fatal(err)
	}
	if tok, err := s.Token(context.Background()); err != nil || tok == "oat_opaque" || len(f.Issued) != 1 {
		t.Fatalf("expiring opaque token not refreshed: %q %v", tok, err)
	}
	c, _ := LoadCredentials(s.Path, alphaServer)
	if c.Expires != clock.Add(300*time.Second).Unix() || c.Email != clerkfake.Email {
		t.Fatalf("stored %+v", c)
	}
}

func TestStoredSignedOut(t *testing.T) {
	s := Stored{Path: CredentialsPath(t.TempDir())}
	if _, err := s.Token(context.Background()); !errors.Is(err, ErrSignedOut) {
		t.Fatalf("err %v", err)
	}
}
