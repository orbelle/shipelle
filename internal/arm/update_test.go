package arm

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/orbelle/shipelle/internal/auth"
	"github.com/orbelle/shipelle/internal/azfake"
)

func TestUpdateOutcome(t *testing.T) {
	s := azfake.Scope
	var statuses []string
	var srv *httptest.Server
	mode := ""
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		op := "/subscriptions/" + s.Subscription + "/providers/Microsoft.App/locations/westeurope/containerappOperationStatuses/00000000-0000-4000-8000-000000000001"
		if mode == "location" {
			op = "/subscriptions/" + s.Subscription + "/providers/Microsoft.App/locations/westeurope/containerappOperationResults/00000000-0000-4000-8000-000000000001"
		}
		switch {
		case r.URL.Path == op && mode == "location":
			if len(statuses) > 0 && statuses[0] == "202" {
				statuses = statuses[1:]
				w.WriteHeader(202)
				return
			}
			if len(statuses) > 0 && statuses[0] == "409" {
				w.WriteHeader(409)
				_, _ = w.Write([]byte(`{"error":{"code":"ContainerAppInvalidScale","message":"no"}}`))
				return
			}
			w.WriteHeader(200)
		case r.URL.Path == op:
			st := statuses[0]
			if len(statuses) > 1 {
				statuses = statuses[1:]
			}
			_, _ = w.Write([]byte(`{"status":"` + st + `","error":{"code":"ContainerAppInvalidScale","message":"min 1 is refused"}}`))
		case mode == "sync":
			_, _ = w.Write([]byte(`{}`))
		case mode == "location":
			w.Header().Set("Location", srv.URL+op)
			w.WriteHeader(202)
		case mode == "none":
			w.WriteHeader(202)
		default:
			w.Header().Set("Azure-AsyncOperation", srv.URL+op+"?api-version=2024-03-01&azureAsyncOperation=true&t=639317215373723709&c=MIIHwzCC&s=eqQnNRLX&h=PBfhqVaD")
			w.WriteHeader(202)
		}
	}))
	defer srv.Close()
	c := Client{BaseURL: srv.URL, Scope: s, Tokens: auth.Static("tok"), HTTP: srv.Client()}
	run := func(m string, sts ...string) Outcome {
		t.Helper()
		mode, statuses = m, sts
		o, err := c.Update(context.Background(), http.MethodPatch, "/providers/Microsoft.App/containerApps/web", "2024-03-01", map[string]int{"x": 1}, nil, time.Millisecond, 3)
		if err != nil {
			t.Fatalf("%s %v: %v", m, sts, err)
		}
		return o
	}
	if o := run("async", "InProgress", "Succeeded"); !o.Succeeded() || o.Failed() {
		t.Errorf("succeeded: %+v", o)
	}
	if o := run("async", "Running", "Failed"); !o.Failed() || o.Code != "ContainerAppInvalidScale" || o.Message != "min 1 is refused" {
		t.Errorf("failed: %+v", o)
	}
	if o := run("async", "Canceled"); !o.Failed() {
		t.Errorf("canceled: %+v", o)
	}
	if o := run("async", "InProgress"); o.State != "InProgress" || o.Failed() || o.Succeeded() {
		t.Errorf("still running: %+v", o)
	}
	if o := run("location", "202", "200"); !o.Succeeded() {
		t.Errorf("location: %+v", o)
	}
	if o := run("location", "409"); !o.Failed() || o.Code != "ContainerAppInvalidScale" {
		t.Errorf("location failed: %+v", o)
	}
	if o := run("sync"); !o.Succeeded() {
		t.Errorf("sync: %+v", o)
	}
	if o := run("none"); o.State != "InProgress" {
		t.Errorf("202 without a header: %+v", o)
	}
}

func TestOperationScope(t *testing.T) {
	s := azfake.Scope
	c := Client{BaseURL: Endpoint, Scope: s}
	sub := "https://management.azure.com/subscriptions/" + s.Subscription
	id := "00000000-0000-4000-8000-000000000001"
	for _, link := range []string{
		sub + "/providers/Microsoft.App/locations/westeurope/containerappOperationStatuses/" + id + "?api-version=2024-03-01&azureAsyncOperation=true&t=639317215373723709&c=MIIH&s=eqQn&h=PBfh",
		sub + "/providers/Microsoft.App/locations/westeurope/containerappOperationResults/" + id + "?api-version=2024-03-01",
		sub + "/providers/Microsoft.App/locations/westeurope/containerappsjobOperationStatuses/" + id + "?api-version=2024-03-01",
		sub + "/providers/Microsoft.App/locations/westeurope/containerappsjobOperationResults/" + id + "?api-version=2024-03-01",
		sub + "/resourceGroups/" + s.ResourceGroup + "/providers/Microsoft.App/containerApps/web/operations/x",
	} {
		if err := c.operationInScope(link); err != nil {
			t.Errorf("%s: %v", link, err)
		}
	}
	for _, link := range []string{
		"https://management.azure.com/subscriptions/00000000-0000-0000-0000-000000000000/providers/Microsoft.App/locations/westeurope/containerappOperationStatuses/" + id,
		"https://evil.example/subscriptions/" + s.Subscription + "/providers/Microsoft.App/locations/westeurope/containerappOperationStatuses/" + id,
		"http://management.azure.com/subscriptions/" + s.Subscription + "/providers/Microsoft.App/locations/westeurope/containerappOperationStatuses/" + id,
		sub + "/providers/Microsoft.Compute/locations/westeurope/operations/" + id,
		sub + "/providers/Microsoft.App/locations/westeurope/containerappOperationStatuses/" + id + "/x",
		sub + "/providers/Microsoft.App/locations/westeurope/containerappOperationStatuses/not-an-id",
		sub + "/providers/Microsoft.App/locations/australia%2Feast/containerappOperationStatuses/" + id,
		sub + "/providers/Microsoft.App/locations/westeurope/containerApps/" + id,
		sub + "/resourceGroups/other-rg/providers/Microsoft.App/containerApps/web",
	} {
		err := c.operationInScope(link)
		if err == nil {
			t.Errorf("%s: accepted", link)
		} else if strings.Contains(err.Error(), "azureAsyncOperation") || strings.Contains(err.Error(), "&s=") {
			t.Errorf("error carries the signed query: %v", err)
		}
	}
}

func TestTime(t *testing.T) {
	for raw, want := range map[string]time.Time{
		`"2026-12-01T11:31:16.2519298"`:  time.Date(2026, 12, 1, 11, 31, 16, 251929800, time.UTC),
		`"2026-11-30T06:02:45+00:00"`:    time.Date(2026, 11, 30, 6, 2, 45, 0, time.UTC),
		`"2026-12-01T11:32:18.8770711Z"`: time.Date(2026, 12, 1, 11, 32, 18, 877071100, time.UTC),
		`"2026-12-01T21:32:18+10:00"`:    time.Date(2026, 12, 1, 11, 32, 18, 0, time.UTC),
		`""`:                             time.Time{},
		`null`:                           time.Time{},
		`"not a time"`:                   time.Time{},
	} {
		var v struct {
			At Time `json:"at"`
		}
		if err := json.Unmarshal([]byte(`{"at":`+raw+`}`), &v); err != nil || !v.At.Equal(want) {
			t.Errorf("%s: %v %v", raw, v.At, err)
		}
	}
}
