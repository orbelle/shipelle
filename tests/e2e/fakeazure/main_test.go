package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/orbelle/shipelle/internal/apps"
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

func TestTheMetricsOfAnAppAreReadAsAzureGivesThem(t *testing.T) {
	az := &arm{apps: map[string]*appState{"e2e-app": {Running: true}}}
	srv := httptest.NewServer(http.HandlerFunc(az.serve))
	defer srv.Close()
	c := azure.Client{BaseURL: srv.URL + "/arm", Scope: env.Scope{Subscription: "e2e-sub", ResourceGroup: "dev-e2e-rg"}, Tokens: managementToken{}, HTTP: srv.Client()}
	l, err := apps.GetLoad(context.Background(), c, "e2e-app", time.Now())
	if err != nil || *l.Requests.Total != 3456 || *l.Errors.Total != 12 || *l.Replicas.Maximum != 2 {
		t.Fatalf("%+v, %v", l, err)
	}
	az.metricsDown = true
	if l, err := apps.GetLoad(context.Background(), c, "e2e-app", time.Now()); err == nil {
		t.Fatalf("metrics that are down: %+v", l)
	}
}
