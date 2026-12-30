package azfake

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/orbelle/shipelle/internal/env"
)

const (
	Subscription  = "11111111-2222-3333-4444-555555555555"
	ResourceGroup = "dev-rg"
	GroupPath     = "/subscriptions/" + Subscription + "/resourceGroups/" + ResourceGroup
	OpStatuses    = "/subscriptions/" + Subscription + "/providers/Microsoft.App/locations/westeurope/containerappOperationStatuses/"
)

var Scope = env.Scope{Name: "dev", Subscription: Subscription, ResourceGroup: ResourceGroup}

const Workspace = "66666666-7777-8888-9999-000000000000"

type Request struct {
	Method string
	Path   string
	Query  string
	Auth   string
	Body   string
}

type Server struct {
	*httptest.Server
	mu        sync.Mutex
	ARM       map[string]string
	Fail      map[string]int
	FailTimes map[string]int
	FailCode  map[string]string
	InUse     map[string]int
	Then      map[string][]string
	Async     map[string]string
	Busy      map[string]bool
	Merge     bool
	ops       int
	Logs      func(query string) (int, string)
	Metrics   func(query url.Values) (int, string)
	Requests  []Request
}

func New(t *testing.T) *Server {
	s := &Server{ARM: map[string]string{}, Fail: map[string]int{}, FailTimes: map[string]int{}, FailCode: map[string]string{}, InUse: map[string]int{}, Then: map[string][]string{}, Async: map[string]string{}, Busy: map[string]bool{}}
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.Close)
	return s
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	req := Request{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery, Auth: r.Header.Get("Authorization")}
	if strings.HasPrefix(r.URL.Path, "/v1/workspaces/") {
		var body struct {
			Query string `json:"query"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		req.Query = body.Query
		s.record(req)
		if s.Logs == nil {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		status, out := s.Logs(body.Query)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(out))
		return
	}
	raw, _ := io.ReadAll(r.Body)
	req.Body = string(raw)
	s.record(req)
	if s.Metrics != nil && strings.HasSuffix(r.URL.Path, "/providers/Microsoft.Insights/metrics") {
		status, out := s.Metrics(r.URL.Query())
		w.WriteHeader(status)
		_, _ = w.Write([]byte(out))
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Busy[r.Method+" "+r.URL.Path] {
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"error":{"code":"ContainerAppOperationInProgress","message":"Cannot modify a container app because there is an active provisioning operation in progress."}}`))
		return
	}
	if n, ok := s.InUse[r.Method+" "+r.URL.Path]; ok && n != 0 {
		s.InUse[r.Method+" "+r.URL.Path] = n - 1
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"code":"ManagedEnvironmentStorageDeleteInUse","message":"Cannot delete Managed environment storage because it's still in use."}}`))
		return
	}
	if status, ok := s.Fail[r.Method+" "+r.URL.Path]; ok {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"error":{"code":"Refused","message":"refused by the fake"}}`))
		return
	}
	if n := s.FailTimes[r.Method+" "+r.URL.Path]; n > 0 {
		s.FailTimes[r.Method+" "+r.URL.Path] = n - 1
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":{"code":"ResourceNotFound"}}`))
		return
	}
	if q := s.Then[r.URL.Path]; r.Method == http.MethodGet && len(q) > 0 {
		s.Then[r.URL.Path] = q[1:]
		if q[0] == "404" {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"code":"ResourceNotFound"}}`))
			return
		}
		_, _ = w.Write([]byte(q[0]))
		return
	}
	if op, found := strings.CutPrefix(r.URL.Path, OpStatuses); found && r.Method == http.MethodGet {
		_ = json.NewEncoder(w).Encode(map[string]any{"status": s.Async["op "+op], "error": map[string]string{"code": "Refused", "message": "refused by the fake"}})
		return
	}
	if st, async := s.Async[r.Method+" "+r.URL.Path]; async {
		s.ops++
		op := fmt.Sprintf("00000000-0000-4000-8000-%012x", s.ops)
		s.Async["op "+op] = st
		w.Header().Set("Azure-AsyncOperation", "http://"+r.Host+OpStatuses+op+"?api-version=2024-03-01&azureAsyncOperation=true&t=639317215373723709&c=MIIHwzCC&s=eqQnNRLX&h=PBfhqVaD")
	}
	body, ok := s.ARM[r.URL.Path]
	switch {
	case r.Method == http.MethodPut:
		s.ARM[r.URL.Path] = req.Body
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write(raw)
		return
	case r.Method == http.MethodPatch && ok && s.Merge:
		var held, patch map[string]any
		_ = json.Unmarshal([]byte(body), &held)
		_ = json.Unmarshal(raw, &patch)
		merged, _ := json.Marshal(merge(held, patch))
		s.ARM[r.URL.Path] = string(merged)
		_, _ = w.Write(merged)
		return
	case r.Method == http.MethodPatch && ok:
		w.WriteHeader(http.StatusAccepted)
		return
	case r.Method == http.MethodDelete && ok:
		delete(s.ARM, r.URL.Path)
		w.WriteHeader(http.StatusOK)
		return
	}
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":{"code":"ResourceNotFound"}}`))
		return
	}
	_, _ = w.Write([]byte(body))
}

func merge(held, patch map[string]any) map[string]any {
	if held == nil {
		held = map[string]any{}
	}
	for k, v := range patch {
		if part, ok := v.(map[string]any); ok {
			old, _ := held[k].(map[string]any)
			v = merge(old, part)
		}
		held[k] = v
	}
	return held
}

func (s *Server) record(r Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Requests = append(s.Requests, r)
}

func (s *Server) Seen() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.Requests)
}

func (s *Server) Writes() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Request
	for _, r := range s.Requests {
		if r.Method != http.MethodGet {
			out = append(out, r)
		}
	}
	return out
}

func (s *Server) CheckReadOnlyInScope(t *testing.T) {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.Requests {
		switch {
		case r.Path == "/v1/workspaces/"+Workspace+"/query":
			if r.Method != http.MethodPost {
				t.Errorf("log query by %s", r.Method)
			}
		case strings.HasPrefix(r.Path, GroupPath+"/") || r.Path == GroupPath:
			if r.Method != http.MethodGet {
				t.Errorf("ARM %s %s: read commands only GET", r.Method, r.Path)
			}
		default:
			t.Errorf("request outside the dev scope: %s %s", r.Method, r.Path)
		}
	}
}

func Load(query url.Values) (int, string) {
	if query.Get("$filter") != "" {
		return 200, `{"value":[{"name":{"value":"Requests"},"errorCode":"Success","timeseries":[{"data":[{"total":12,"average":1,"maximum":1}]}]}]}`
	}
	return 200, `{"value":[
		{"name":{"value":"Requests"},"errorCode":"Success","timeseries":[{"data":[{"total":3456,"average":1,"maximum":1}]}]},
		{"name":{"value":"ResponseTime"},"errorCode":"Success","timeseries":[{"data":[{"total":9000,"average":84.4,"maximum":2300}]}]},
		{"name":{"value":"UsageNanoCores"},"errorCode":"Success","timeseries":[{"data":[{"total":9000,"average":120000000,"maximum":480000000}]}]},
		{"name":{"value":"WorkingSetBytes"},"errorCode":"Success","timeseries":[{"data":[{"total":9000,"average":188743680,"maximum":251658240}]}]},
		{"name":{"value":"Replicas"},"errorCode":"Success","timeseries":[{"data":[{"total":9000,"average":1.5,"maximum":3}]}]}
	]}`
}

func Rows(rows ...[]any) string {
	b, _ := json.Marshal(map[string]any{"tables": []any{map[string]any{
		"name": "PrimaryResult",
		"columns": []any{
			map[string]string{"name": "TimeGenerated", "type": "datetime"},
			map[string]string{"name": "RevisionName_s", "type": "string"},
			map[string]string{"name": "Stream_s", "type": "string"},
			map[string]string{"name": "Log_s", "type": "string"},
		},
		"rows": rows,
	}}})
	return string(b)
}

func Dev(s *Server) {
	apps := GroupPath + "/providers/Microsoft.App/containerApps"
	s.ARM[apps] = `{"value":[
		{"name":"web","tags":{"ManagedBy":"shipelle"},"identity":{"type":"SystemAssigned,UserAssigned","principalId":"00000000-0000-0000-0000-00000000beef"},"properties":{"latestRevisionName":"web--r2","runningStatus":"Running",
			"configuration":{"ingress":{"external":true,"fqdn":"web.dev.example.com","traffic":[{"latestRevision":true,"weight":90},{"revisionName":"web--r1","weight":10}]}},
			"template":{"containers":[{"image":"sharedregistry.azurecr.io/web:1.2.0"}]}}},
		{"name":"api","tags":{"ManagedBy":"shipelle"},"properties":{"latestRevisionName":"api--r1","runningStatus":"Running",
			"configuration":{"ingress":null},
			"template":{"containers":[{"image":"sharedregistry.azurecr.io/api:0.3.0"}]}}}
	]}`
	s.ARM[apps+"/web"] = `{"name":"web","tags":{"ManagedBy":"shipelle"},"identity":{"type":"SystemAssigned,UserAssigned","principalId":"00000000-0000-0000-0000-00000000beef"},"properties":{"latestRevisionName":"web--r2","runningStatus":"Running",
		"configuration":{"ingress":{"external":true,"fqdn":"web.dev.example.com","traffic":[{"latestRevision":true,"weight":90},{"revisionName":"web--r1","weight":10}]}},
		"template":{"containers":[{"image":"sharedregistry.azurecr.io/web:1.2.0"}]}}}`
	s.ARM[apps+"/web/revisions/web--r2"] = `{"name":"web--r2","properties":{"createdTime":"2026-11-22T06:00:00Z","active":true,"replicas":2,"healthState":"Healthy","runningState":"Running"}}`
	s.ARM[apps+"/api/revisions/api--r1"] = `{"name":"api--r1","properties":{"createdTime":"2026-11-20T06:00:00Z","active":true,"replicas":0,"healthState":"None","runningState":"Stopped"}}`
	s.ARM[apps+"/web/revisions"] = `{"value":[
		{"name":"web--r1","properties":{"createdTime":"2026-11-21T06:00:00Z","active":true,"replicas":1,"healthState":"Healthy","runningState":"Running"}},
		{"name":"web--r2","properties":{"createdTime":"2026-11-22T06:00:00Z","active":true,"replicas":2,"healthState":"Healthy","runningState":"Running"}}
	]}`
	pg := GroupPath + "/providers/Microsoft.DBforPostgreSQL/flexibleServers"
	s.ARM[pg] = `{"value":[{"name":"dev-psql"}]}`
	s.ARM[pg+"/dev-psql/databases"] = `{"value":[
		{"name":"postgres","properties":{"charset":"UTF8","collation":"en_US.utf8"}},
		{"name":"azure_sys","properties":{"charset":"UTF8"}},
		{"name":"azure_maintenance","properties":{"charset":"UTF8"}},
		{"name":"web","properties":{"charset":"UTF8","collation":"en_US.utf8"}},
		{"name":"orders","properties":{"charset":"UTF8","collation":"en_US.utf8"}}
	]}`
	s.ARM[GroupPath+"/providers/Microsoft.App/managedEnvironments"] = `{"value":[{"name":"dev-cae","properties":{"appLogsConfiguration":{"destination":"log-analytics","logAnalyticsConfiguration":{"customerId":"` + Workspace + `"}}}}]}`
}
