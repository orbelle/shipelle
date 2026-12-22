package front

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const publicURL = "https://shipelle.example.com"

func TestFromSameOrigin(t *testing.T) {
	for _, c := range []struct {
		origin, site string
		want         bool
	}{
		{"null", "same-origin", true},
		{publicURL, "same-origin", true},
		{"", "same-origin", true},
		{publicURL, "", true},
		{"", "", true},
		{publicURL, "none", true},
		{"", "none", true},
		{publicURL, "cross-site", false},
		{publicURL, "same-site", false},
		{"null", "cross-site", false},
		{"https://evil.example", "cross-site", false},
		{"", "cross-site", false},
		{"", "same-site", false},
		{"null", "", false},
		{"null", "none", false},
		{"https://evil.example", "", false},
		{"https://shipelle.dev.example.com.evil.example", "", false},
		{publicURL + "/", "", false},
		{"http://shipelle.dev.example.com", "", false},
	} {
		if got := fromSameOrigin(publicURL, c.origin, c.site); got != c.want {
			t.Errorf("Origin %q, Sec-Fetch-Site %q: %v, want %v", c.origin, c.site, got, c.want)
		}
	}
}

func TestFavicon(t *testing.T) {
	mux := http.NewServeMux()
	f := &Front{}
	f.Register(mux)
	for _, c := range []struct{ path, ctype, sum string }{
		{"/favicon.svg", "image/svg+xml", "2e80ede44929e6e21e31ba0f7bea4d07db61e04f628baf915a11d26ee7b5fbd2"},
		{"/favicon.ico", "image/x-icon", "40b7f82debfadc88a95f23494fad06c9237a052d44a97c79c61b14902ef24c8a"},
		{"/static/favicon.ico", "image/x-icon", "40b7f82debfadc88a95f23494fad06c9237a052d44a97c79c61b14902ef24c8a"},
	} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("GET", c.path, nil))
		body, _ := io.ReadAll(rec.Body)
		sum := sha256.Sum256(body)
		if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != c.ctype || hex.EncodeToString(sum[:]) != c.sum {
			t.Errorf("%s: %d %s %x", c.path, rec.Code, rec.Header().Get("Content-Type"), sum)
		}
	}
	for _, p := range []string{"/favicon.png", "/static/favicon.png"} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("GET", p, nil))
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: %d", p, rec.Code)
		}
	}
	rec := httptest.NewRecorder()
	f.render(rec, http.StatusOK, "signed_out.html", page{Title: "Signed out"})
	for _, link := range []string{`<link rel="icon" href="/favicon.svg" type="image/svg+xml">`, `<link rel="icon" href="/favicon.ico" sizes="any">`} {
		if !strings.Contains(rec.Body.String(), link) {
			t.Errorf("no %s", link)
		}
	}
}
