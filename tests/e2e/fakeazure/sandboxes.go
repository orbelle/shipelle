package main

import (
	"net/http"
	"time"
)

const (
	sandboxGroup      = "e2e-boxes"
	sandboxList       = "/sandbox/subscriptions/e2e-sub/resourceGroups/dev-e2e-rg/sandboxGroups/" + sandboxGroup + "/sandboxes"
	runningSandbox    = "0b51f3a2-6c0e-4d0b-9a53-3f1c1c0e2e01"
	stoppedSandbox    = "0b51f3a2-6c0e-4d0b-9a53-3f1c1c0e2e02"
	sandboxAPIVersion = "2026-02-01-preview"
)

var sandboxClock = time.Now().UTC()

func sandboxJSON(id, state, name string, age time.Duration) map[string]any {
	return map[string]any{
		"id": id, "state": state, "labels": map[string]string{"name": name},
		"sourcesRef": map[string]any{"diskImage": map[string]any{"id": "e2e-image", "isPublic": false}},
		"resources":  map[string]string{"cpu": "4000m", "memory": "8192Mi", "disk": "81920Mi"},
		"ports":      []any{}, "createdAt": sandboxClock.Add(-age).Format("2006-01-02T15:04:05.000000-07:00"),
		"region": "westeurope", "osType": "Linux",
	}
}

func listSandboxes(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer mi:mi-client:https://management.azuredevcompute.io" {
		writeJSON(w, 401, map[string]any{"error": map[string]string{"code": "Unauthorized"}})
		return
	}
	if r.URL.Query().Get("api-version") != sandboxAPIVersion {
		writeJSON(w, 400, map[string]any{"error": map[string]string{"code": "UnsupportedApiVersion"}})
		return
	}
	writeJSON(w, 200, []any{
		sandboxJSON(runningSandbox, "Running", "e2e-builder", 5*time.Minute),
		sandboxJSON(stoppedSandbox, "Stopped", "e2e-tester", 26*time.Hour),
	})
}
