package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/orbelle/shipelle/internal/env"
	"github.com/orbelle/shipelle/internal/sandboxes"
)

type sandboxToken struct{}

func (sandboxToken) Token(context.Context) (string, error) {
	return "mi:mi-client:https://management.azuredevcompute.io", nil
}

func TestTheSandboxGroupHoldsARunningAndAStoppedSandbox(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+sandboxList, listSandboxes)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	groups, err := sandboxes.ParseGroups("westeurope/" + sandboxGroup)
	if err != nil {
		t.Fatal(err)
	}
	r := &sandboxes.Reader{Groups: groups, URL: srv.URL + "/sandbox", Scope: env.Scope{Subscription: "e2e-sub", ResourceGroup: "dev-e2e-rg"}, Tokens: sandboxToken{}, HTTP: srv.Client()}
	list, unread := r.List(context.Background())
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
