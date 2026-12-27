package sandboxes

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/orbelle/shipelle/internal/auth"
	"github.com/orbelle/shipelle/internal/env"
)

const (
	listPath = "/subscriptions/sub/resourceGroups/rg/sandboxGroups/workers/sandboxes"
	realItem = `{"id":"ID","state":"Running","labels":{"name":"NAME","kind":"worker"},"sourcesRef":{"diskImage":{"id":"IMAGE_ID","isPublic":false}},"lifecycle":{"autoSuspendPolicy":{"enabled":true,"interval":300,"mode":"Memory"},"autoDeletePolicy":{"enabled":true,"deleteIntervalInSeconds":3600}},"resources":{"cpu":"4000m","memory":"8192Mi","disk":"81920Mi"},"ports":[],"createdAt":"2026-12-27T09:22:02.824432+00:00","region":"australiaeast","osType":"Linux"}`
)

func reader(t *testing.T, groups string, h http.HandlerFunc) *Reader {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	g, err := ParseGroups(groups)
	if err != nil {
		t.Fatal(err)
	}
	return &Reader{Groups: g, URL: srv.URL, Scope: env.Scope{Name: "dev", Subscription: "sub", ResourceGroup: "rg"}, Tokens: auth.Static("tok"), HTTP: srv.Client()}
}

func TestAPlainListIsReadAsAzureGivesIt(t *testing.T) {
	r := reader(t, "australiaeast/workers", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != listPath || r.URL.RawQuery != "api-version="+APIVersion || r.Header.Get("Authorization") != "Bearer tok" {
			t.Errorf("%s %s auth %q", r.Method, r.URL, r.Header.Get("Authorization"))
		}
		_, _ = w.Write([]byte(`[` + realItem + `,{"id":"bare"}]`))
	})
	list, unread := r.List(context.Background())
	if len(unread) != 0 || len(list) != 2 {
		t.Fatalf("%+v, unread %+v", list, unread)
	}
	if list[0].ID != "bare" || list[0].State != "" || !list[0].Created.IsZero() {
		t.Errorf("an entry with an id alone: %+v", list[0])
	}
	b := list[1]
	if b.ID != "ID" || b.Group != "workers" || b.Region != "australiaeast" || b.State != "Running" || b.CPU != "4000m" || b.Memory != "8192Mi" || b.Disk != "81920Mi" ||
		b.Labels["name"] != "NAME" || b.Labels["kind"] != "worker" || !b.Created.Equal(time.Date(2026, 12, 27, 9, 22, 2, 824432000, time.UTC)) {
		t.Errorf("the entry: %+v", b)
	}
	if r.GroupOf("ID") != "workers" || r.GroupOf("other") != "" {
		t.Errorf("the group of ID is %q, of other %q", r.GroupOf("ID"), r.GroupOf("other"))
	}
}

func TestEveryPageAndAnUnknownStateAreRead(t *testing.T) {
	r := reader(t, "australiaeast/workers", func(w http.ResponseWriter, r *http.Request) {
		next := "http://" + r.Host + listPath + "?api-version=" + APIVersion + "&skipToken="
		switch r.URL.Query().Get("skipToken") {
		case "":
			_, _ = w.Write([]byte(`{"value":[{"id":"a","state":"Running"}],"nextLink":"` + next + `2"}`))
		case "2":
			_, _ = w.Write([]byte(`{"value":[],"nextLink":"` + next + `3"}`))
		case "3":
			_, _ = w.Write([]byte(`{"value":[{"id":"b","state":"Hibernating"},{"id":"c","state":"StopFailed"}]}`))
		}
	})
	list, unread := r.List(context.Background())
	var got []string
	for _, b := range list {
		got = append(got, b.ID+":"+b.State)
	}
	if len(unread) != 0 || strings.Join(got, " ") != "a:Running b:Hibernating c:StopFailed" {
		t.Fatalf("%v, unread %+v", got, unread)
	}
}

func TestAGroupThatCannotBeReadIsNamedWithTheReason(t *testing.T) {
	for name, c := range map[string]struct {
		answer http.HandlerFunc
		want   string
	}{
		"no right":  {func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(403) }, "no access to "},
		"no group":  {func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(404) }, "not found"},
		"no token":  {func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(401) }, "identity was refused by Azure"},
		"throttled": {func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(429); _, _ = w.Write([]byte("slow down")) }, "slow down"},
		"not JSON":  {func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("<html>")) }, "invalid character"},
		"another host's page": {func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"value":[{"id":"x"}],"nextLink":"https://evil.example` + listPath + `"}`))
		}, "leaves env dev"},
	} {
		r := reader(t, "australiaeast/closed,westeurope/workers", func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == listPath {
				_, _ = w.Write([]byte(`[{"id":"a"}]`))
				return
			}
			c.answer(w, r)
		})
		list, unread := r.List(context.Background())
		if len(list) != 1 || list[0].ID != "a" {
			t.Errorf("%s: the other group gives %+v", name, list)
		}
		if len(unread) != 1 || unread[0].Group != "closed" || !strings.Contains(unread[0].Error, c.want) {
			t.Errorf("%s: unread %+v, want %q", name, unread, c.want)
		}
	}
}

func TestTheEndpointIsTheOneOfTheGroupsRegion(t *testing.T) {
	r := &Reader{}
	if got := r.base(Group{Region: "australiaeast", Name: "workers"}); got != "https://management.australiaeast.azuredevcompute.io" {
		t.Fatal(got)
	}
}

func TestParseGroups(t *testing.T) {
	got, err := ParseGroups(" australiaeast/workers, westeurope/Other-1 ,")
	if err != nil || len(got) != 2 || got[0] != (Group{"australiaeast", "workers"}) || got[1] != (Group{"westeurope", "Other-1"}) {
		t.Fatalf("%+v %v", got, err)
	}
	for _, bad := range []string{"workers", "evil.example/workers", "westeurope/../x", "westeurope/a?b", "a/w,b/W"} {
		if _, err := ParseGroups(bad); err == nil || !strings.Contains(err.Error(), Setting) {
			t.Errorf("%q: %v", bad, err)
		}
	}
}
