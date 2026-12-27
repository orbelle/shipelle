package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/orbelle/shipelle/internal/env"
	"github.com/orbelle/shipelle/internal/sandboxes"
)

type sandboxToken struct{}

func (sandboxToken) Token(context.Context) (string, error) {
	return "mi:mi-client:https://management.azuredevcompute.io", nil
}

func sandboxReader(t *testing.T) *sandboxes.Reader {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+sandboxList, listSandboxes)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	groups, err := sandboxes.ParseGroups("westeurope/" + sandboxGroup)
	if err != nil {
		t.Fatal(err)
	}
	return &sandboxes.Reader{Groups: groups, URL: srv.URL + "/sandbox", Scope: env.Scope{Subscription: "e2e-sub", ResourceGroup: "dev-e2e-rg"}, Tokens: sandboxToken{}, HTTP: srv.Client()}
}

func TestTheSandboxGroupHoldsARunningAndAStoppedSandbox(t *testing.T) {
	list, unread := sandboxReader(t).List(context.Background())
	if len(unread) != 0 || len(list) != 2 {
		t.Fatalf("%+v, unread %+v", list, unread)
	}
	states := map[string]string{}
	for _, b := range list {
		states[b.ID] = b.State
	}
	if states[runningSandbox] != "Running" || states[stoppedSandbox] != "Stopped" {
		t.Fatalf("states %v", states)
	}
}

func TestASandboxKeepsItsCreatedAt(t *testing.T) {
	r := sandboxReader(t)
	first, _ := r.List(context.Background())
	time.Sleep(time.Millisecond)
	second, _ := r.List(context.Background())
	if len(first) != 2 || len(second) != 2 {
		t.Fatalf("first %+v, second %+v", first, second)
	}
	for i := range first {
		if first[i].Created.IsZero() || first[i].ID != second[i].ID || !first[i].Created.Equal(second[i].Created) {
			t.Errorf("first %+v, second %+v", first[i], second[i])
		}
	}
}

func TestTheEndToEndRunShowsBothSandboxes(t *testing.T) {
	for file, wants := range map[string][]string{
		"../compose.yaml": {"SHIPELLE_SERVER_SANDBOX_GROUPS: westeurope/" + sandboxGroup, "SHIPELLE_SERVER_SANDBOX_URL: http://fakeazure:8090/sandbox"},
		"../run.sh":       {"^" + runningSandbox + " .* Running ", "^" + stoppedSandbox + " .* Stopped "},
	} {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range wants {
			if !strings.Contains(string(b), want) {
				t.Errorf("%s lacks %q", file, want)
			}
		}
	}
}
