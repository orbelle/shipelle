package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	azure "github.com/orbelle/shipelle/internal/arm"
	"github.com/orbelle/shipelle/internal/databases"
	"github.com/orbelle/shipelle/internal/env"
)

type managementToken struct{}

func (managementToken) Token(context.Context) (string, error) {
	return "mi:mi-client:https://management.azure.com", nil
}

func TestAResourceGroupWithNoPostgresServerAnswersWithAnEmptyList(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc((&arm{}).serve))
	defer srv.Close()
	c := azure.Client{BaseURL: srv.URL + "/arm", Scope: env.Scope{Subscription: "e2e-sub", ResourceGroup: "dev-e2e-rg"}, Tokens: managementToken{}, HTTP: srv.Client()}
	servers, dbs, err := databases.List(context.Background(), c)
	if err != nil || servers != 0 || len(dbs) != 0 {
		t.Fatalf("%d servers, %v, %v", servers, dbs, err)
	}
}

func TestOnlyChangesToAzureAreCounted(t *testing.T) {
	c := &writeCounter{next: http.NotFoundHandler()}
	for _, r := range []struct{ method, path string }{
		{http.MethodGet, "/arm/x"}, {http.MethodPost, "/logs/x"},
		{http.MethodPut, "/arm/x"}, {http.MethodDelete, "/vault/x"},
	} {
		c.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(r.method, r.path, nil))
	}
	if n := c.n.Load(); n != 2 {
		t.Fatalf("%d writes, want 2", n)
	}
}
