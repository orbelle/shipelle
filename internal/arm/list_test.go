package arm

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/orbelle/shipelle/internal/auth"
	"github.com/orbelle/shipelle/internal/azfake"
)

func pagedServer(t *testing.T, next func(base string) string) (*httptest.Server, *[]string) {
	var paths []string
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		if r.URL.Query().Get("page") == "2" {
			_, _ = w.Write([]byte(`{"value":[{"name":"b"}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"value":[{"name":"a"}],"nextLink":"` + next(srv.URL) + `"}`))
	}))
	t.Cleanup(srv.Close)
	return srv, &paths
}

func listNames(c Client) ([]string, error) {
	var names []string
	err := c.List(context.Background(), "/providers/Microsoft.App/containerApps", "2024-03-01", func(raw json.RawMessage) error {
		var v struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal(raw, &v); err != nil {
			return err
		}
		names = append(names, v.Name)
		return nil
	})
	return names, err
}

func TestListPagesInScope(t *testing.T) {
	s := azfake.Scope
	srv, paths := pagedServer(t, func(base string) string {
		return base + strings.ToLower(s.ID()) + "/providers/Microsoft.App/containerApps?api-version=2024-03-01&page=2"
	})
	names, err := listNames(Client{BaseURL: srv.URL, Scope: s, Tokens: auth.Static("tok"), HTTP: srv.Client()})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(names, ",") != "a,b" || len(*paths) != 2 {
		t.Fatalf("names %v, paths %v", names, *paths)
	}
}

func TestListRefusesNextLinkOutsideScope(t *testing.T) {
	s := azfake.Scope
	for _, next := range []func(string) string{
		func(base string) string {
			return base + "/subscriptions/other/resourceGroups/x/providers/Microsoft.App/containerApps?page=2"
		},
		func(string) string {
			return "https://evil.example" + s.ID() + "/providers/Microsoft.App/containerApps?page=2"
		},
		func(base string) string { return base + s.ID() + "-other/providers?page=2" },
	} {
		srv, paths := pagedServer(t, next)
		_, err := listNames(Client{BaseURL: srv.URL, Scope: s, Tokens: auth.Static("tok"), HTTP: srv.Client()})
		if err == nil || !strings.Contains(err.Error(), "leaves env dev") {
			t.Fatalf("nextLink outside scope: %v", err)
		}
		if len(*paths) != 1 {
			t.Fatalf("followed a nextLink outside scope: %v", *paths)
		}
	}
}

type armPages struct {
	next string
	urls []string
}

func (a *armPages) RoundTrip(r *http.Request) (*http.Response, error) {
	a.urls = append(a.urls, r.URL.String())
	rec := httptest.NewRecorder()
	if r.URL.Query().Get("page") == "2" {
		_, _ = rec.WriteString(`{"value":[{"name":"b"}]}`)
	} else {
		_, _ = rec.WriteString(`{"value":[{"name":"a"}],"nextLink":"` + a.next + `"}`)
	}
	return rec.Result(), nil
}

func armPaged(next string) (Client, *armPages) {
	s := azfake.Scope
	pages := &armPages{next: next}
	return Client{BaseURL: Endpoint, Scope: s, Tokens: auth.Static("tok"), HTTP: &http.Client{Transport: pages}}, pages
}

func TestListFollowsSameOriginNextLinkWithPort(t *testing.T) {
	s := azfake.Scope
	next := "https://management.azure.com:443" + strings.ToLower(s.ID()) + "/providers/Microsoft.App/containerApps?api-version=2024-03-01&page=2"
	c, pages := armPaged(next)
	if u, _ := url.Parse(c.BaseURL); u.Port() != "" {
		t.Fatalf("base URL %s carries a port", c.BaseURL)
	}
	names, err := listNames(c)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(names, ",") != "a,b" || len(pages.urls) != 2 || pages.urls[1] != next {
		t.Fatalf("names %v, requests %v", names, pages.urls)
	}
}

func TestListRefusesNextLinkOffOrigin(t *testing.T) {
	s := azfake.Scope
	rest := s.ID() + "/providers/Microsoft.App/containerApps?api-version=2024-03-01&page=2"
	for _, base := range []string{
		"https://other.example",
		"http://management.azure.com",
		"https://management.azure.com:8443",
		"https://management.azure.com:443@evil.example",
	} {
		c, pages := armPaged(base + rest)
		_, err := listNames(c)
		if err == nil || !strings.Contains(err.Error(), "leaves env dev") {
			t.Fatalf("nextLink on %s: %v", base, err)
		}
		if len(pages.urls) != 1 {
			t.Fatalf("followed a nextLink on %s: %v", base, pages.urls)
		}
	}
}
