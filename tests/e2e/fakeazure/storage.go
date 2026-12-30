package main

import (
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"sync"
)

const (
	storagePrefix  = "/arm/subscriptions/e2e-sub/resourceGroups/dev-e2e-rg/providers/Microsoft.Storage/storageAccounts/e2estorage"
	e2eStorageKey  = "ZTJlLXN0b3JhZ2Uta2V5LW5ldmVyLWxvZ2dlZA=="
	envStoragesDir = envsPath + "/dev-e2e-cae/storages"
)

type fakeStorage struct {
	mu       sync.Mutex
	shares   map[string]int
	metadata map[string]map[string]string
	storages map[string]string
}

var e2eStorage = &fakeStorage{shares: map[string]int{}, metadata: map[string]map[string]string{}, storages: map[string]string{}}

func (s *fakeStorage) serve(w http.ResponseWriter, r *http.Request) bool {
	if rest, ok := strings.CutPrefix(r.URL.Path, storagePrefix+"/"); ok {
		if r.URL.Query().Get("api-version") != "2023-05-01" {
			writeJSON(w, 400, map[string]any{"error": map[string]string{"code": "MissingApiVersion"}})
			return true
		}
		s.shareCall(w, r, strings.Split(rest, "/"))
		return true
	}
	if rest, ok := strings.CutPrefix(r.URL.Path, envStoragesDir); ok {
		if r.URL.Query().Get("api-version") != appsAPIVersion {
			writeJSON(w, 400, map[string]any{"error": map[string]string{"code": "MissingApiVersion"}})
			return true
		}
		s.storageCall(w, r, strings.TrimPrefix(rest, "/"))
		return true
	}
	return false
}

func (s *fakeStorage) shareProperties(name string) map[string]any {
	return map[string]any{"shareQuota": s.shares[name], "metadata": s.metadata[name]}
}

func (s *fakeStorage) shareCall(w http.ResponseWriter, r *http.Request, parts []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case len(parts) == 1 && parts[0] == "listKeys" && r.Method == http.MethodPost:
		writeJSON(w, 200, map[string]any{"keys": []map[string]string{{"keyName": "key1", "value": e2eStorageKey, "permissions": "FULL"}}})
	case len(parts) == 3 && parts[0] == "fileServices" && parts[2] == "shares" && r.Method == http.MethodGet:
		names := make([]string, 0, len(s.shares))
		for n := range s.shares {
			names = append(names, n)
		}
		sort.Strings(names)
		value := []map[string]any{}
		for _, n := range names {
			value = append(value, map[string]any{"name": n, "properties": s.shareProperties(n)})
		}
		writeJSON(w, 200, map[string]any{"value": value})
	case len(parts) == 4 && parts[0] == "fileServices" && parts[2] == "shares":
		name := parts[3]
		_, exists := s.shares[name]
		switch r.Method {
		case http.MethodGet:
			if !exists {
				writeJSON(w, 404, map[string]any{"error": map[string]string{"code": "ShareNotFound"}})
				return
			}
			writeJSON(w, 200, map[string]any{"name": name, "properties": s.shareProperties(name)})
		case http.MethodPut:
			var body struct {
				Properties struct {
					ShareQuota int               `json:"shareQuota"`
					Metadata   map[string]string `json:"metadata"`
				} `json:"properties"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			s.shares[name], s.metadata[name] = body.Properties.ShareQuota, body.Properties.Metadata
			writeJSON(w, 201, map[string]any{"name": name})
		case http.MethodDelete:
			if !exists {
				writeJSON(w, 404, map[string]any{"error": map[string]string{"code": "ShareNotFound"}})
				return
			}
			delete(s.shares, name)
			w.WriteHeader(200)
		default:
			writeJSON(w, 405, map[string]any{"error": map[string]string{"code": "MethodNotAllowed"}})
		}
	default:
		writeJSON(w, 405, map[string]any{"error": map[string]string{"code": "MethodNotAllowed"}})
	}
}

func (s *fakeStorage) storageCall(w http.ResponseWriter, r *http.Request, name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	share, exists := s.storages[name]
	switch {
	case name == "" && r.Method == http.MethodGet:
		names := make([]string, 0, len(s.storages))
		for n := range s.storages {
			names = append(names, n)
		}
		sort.Strings(names)
		value := []map[string]any{}
		for _, n := range names {
			value = append(value, map[string]any{"name": n})
		}
		writeJSON(w, 200, map[string]any{"value": value})
	case r.Method == http.MethodGet && exists:
		writeJSON(w, 200, map[string]any{"name": name, "properties": map[string]any{"azureFile": map[string]string{"shareName": share, "accountName": "e2estorage", "accessMode": "ReadWrite"}}})
	case r.Method == http.MethodPut:
		var body struct {
			Properties struct {
				AzureFile map[string]string `json:"azureFile"`
			} `json:"properties"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		f := body.Properties.AzureFile
		if _, ok := s.shares[f["shareName"]]; !ok || f["accountKey"] != e2eStorageKey || f["accountName"] != "e2estorage" || f["accessMode"] != "ReadWrite" {
			writeJSON(w, 400, map[string]any{"error": map[string]string{"code": "InvalidStorage", "message": "the share, account or key is wrong"}})
			return
		}
		s.storages[name] = f["shareName"]
		writeJSON(w, 200, map[string]any{"name": name})
	case r.Method == http.MethodDelete && exists:
		delete(s.storages, name)
		w.WriteHeader(200)
	case r.Method == http.MethodGet || r.Method == http.MethodDelete:
		writeJSON(w, 404, map[string]any{"error": map[string]string{"code": "ResourceNotFound"}})
	default:
		writeJSON(w, 405, map[string]any{"error": map[string]string{"code": "MethodNotAllowed"}})
	}
}

func (s *fakeStorage) debug(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	writeJSON(w, 200, map[string]any{"shares": s.shares, "storages": s.storages})
}
