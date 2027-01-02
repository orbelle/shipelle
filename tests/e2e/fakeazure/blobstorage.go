package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
)

const (
	storageAccountName = "e2estorage"
	storageARM         = "/arm/subscriptions/e2e-sub/resourceGroups/dev-e2e-rg/providers/Microsoft.Storage/"
	storageAccountARM  = storageARM + "storageAccounts/" + storageAccountName
)

type blobFake struct {
	mu         sync.Mutex
	containers map[string]map[string]string
	policies   map[string][]string
	bodies     map[string][]byte
	leases     map[string]string
}

func newBlobFake() *blobFake {
	return &blobFake{containers: map[string]map[string]string{}, policies: map[string][]string{}, bodies: map[string][]byte{}, leases: map[string]string{}}
}

func (s *blobFake) arm(w http.ResponseWriter, r *http.Request) {
	if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer mi:mi-client:") {
		writeJSON(w, 401, map[string]any{"error": map[string]string{"code": "InvalidAuthenticationToken"}})
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, storageARM), "/")
	account := "storageAccounts/" + storageAccountName
	containers := account + "/blobServices/default/containers"
	switch {
	case r.Method == http.MethodGet && rest == "storageAccounts":
		writeJSON(w, 200, map[string]any{"value": []any{s.account()}})
	case r.Method == http.MethodGet && rest == account:
		writeJSON(w, 200, s.account())
	case r.Method == http.MethodGet && rest == containers:
		names := make([]string, 0, len(s.containers))
		for n := range s.containers {
			names = append(names, n)
		}
		sort.Strings(names)
		var out []any
		for _, n := range names {
			out = append(out, map[string]any{"name": n, "properties": map[string]any{"lastModifiedTime": "2026-12-07T10:00:00Z"}})
		}
		writeJSON(w, 200, map[string]any{"value": out})
	case strings.HasPrefix(rest, containers+"/"):
		name := strings.TrimPrefix(rest, containers+"/")
		switch r.Method {
		case http.MethodPut:
			var body struct {
				Properties struct {
					Metadata map[string]string `json:"metadata"`
				} `json:"properties"`
			}
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &body)
			s.containers[name] = body.Properties.Metadata
			writeJSON(w, 201, s.container(name))
		case http.MethodGet:
			if _, ok := s.containers[name]; !ok {
				writeJSON(w, 404, map[string]any{"error": map[string]string{"code": "ContainerNotFound"}})
				return
			}
			writeJSON(w, 200, s.container(name))
		case http.MethodDelete:
			if s.leases[name] != "" {
				writeJSON(w, 409, map[string]any{"error": map[string]string{"code": "LeaseIdMissing"}})
				return
			}
			delete(s.containers, name)
			delete(s.policies, name)
			delete(s.bodies, name)
			w.WriteHeader(200)
		default:
			w.WriteHeader(405)
		}
	default:
		writeJSON(w, 404, map[string]any{"error": map[string]string{"code": "ResourceNotFound"}})
	}
}

func (s *blobFake) account() map[string]any {
	return map[string]any{"name": storageAccountName, "properties": map[string]any{"primaryEndpoints": map[string]string{"blob": "http://fakeazure:8090/blob/"}}}
}

func (s *blobFake) container(name string) map[string]any {
	return map[string]any{"name": name, "properties": map[string]any{"metadata": s.containers[name], "lastModifiedTime": "2026-12-07T10:00:00Z"}}
}

func (s *blobFake) blob(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	q := r.URL.Query()
	comp := q.Get("comp")
	if q.Get("restype") != "container" || comp != "acl" && comp != "lease" || r.Method != http.MethodPut && (r.Method != http.MethodGet || comp != "acl") {
		w.WriteHeader(400)
		return
	}
	if r.Header.Get("Authorization") != "SharedKey "+storageAccountName+":"+sharedKeySignature(r, len(raw)) {
		w.WriteHeader(403)
		_, _ = w.Write([]byte("<Error><Code>AuthenticationFailed</Code></Error>"))
		return
	}
	var acl struct {
		IDs []string `xml:"SignedIdentifier>Id"`
	}
	_ = xml.Unmarshal(raw, &acl)
	name := strings.TrimPrefix(r.URL.Path, "/blob/")
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.containers[name]; !ok {
		w.WriteHeader(404)
		return
	}
	held := r.Header.Get("X-Ms-Lease-Id")
	switch {
	case comp == "lease":
		s.lease(w, r, name, held)
	case r.Method == http.MethodGet:
		w.Header().Set("Content-Type", "application/xml")
		body := s.bodies[name]
		if len(body) == 0 {
			body = []byte("<SignedIdentifiers></SignedIdentifiers>")
		}
		_, _ = w.Write(body)
	case held != "" && held != s.leases[name]:
		w.Header().Set("X-Ms-Error-Code", "LeaseLost")
		w.WriteHeader(412)
	default:
		s.policies[name], s.bodies[name] = acl.IDs, raw
		w.WriteHeader(200)
	}
}

func (s *blobFake) lease(w http.ResponseWriter, r *http.Request, name, held string) {
	action := r.Header.Get("X-Ms-Lease-Action")
	switch {
	case action == "acquire" && s.leases[name] != "":
		w.Header().Set("X-Ms-Error-Code", "LeaseAlreadyPresent")
		w.WriteHeader(409)
	case action == "acquire":
		s.leases[name] = r.Header.Get("X-Ms-Proposed-Lease-Id")
		w.WriteHeader(201)
	case held == "" || held != s.leases[name]:
		w.Header().Set("X-Ms-Error-Code", "LeaseIdMismatchWithLeaseOperation")
		w.WriteHeader(409)
	case action == "release":
		delete(s.leases, name)
		w.WriteHeader(200)
	default:
		w.WriteHeader(200)
	}
}

func (s *blobFake) debug(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	name := r.PathValue("bucket")
	meta, ok := s.containers[name]
	writeJSON(w, 200, map[string]any{"exists": ok, "metadata": meta, "policies": s.policies[name]})
}

func sharedKeySignature(r *http.Request, n int) string {
	length := ""
	if n > 0 {
		length = strconv.Itoa(n)
	}
	h := r.Header
	var xms []string
	for k := range h {
		if lk := strings.ToLower(k); strings.HasPrefix(lk, "x-ms-") {
			xms = append(xms, lk+":"+strings.Join(h.Values(k), ","))
		}
	}
	sort.Strings(xms)
	var qs []string
	for k, v := range r.URL.Query() {
		qs = append(qs, strings.ToLower(k)+":"+strings.Join(v, ","))
	}
	sort.Strings(qs)
	resource := "/" + storageAccountName + r.URL.EscapedPath() + "\n" + strings.Join(qs, "\n")
	parts := []string{r.Method, h.Get("Content-Encoding"), h.Get("Content-Language"), length, h.Get("Content-MD5"), h.Get("Content-Type"), h.Get("Date"),
		h.Get("If-Modified-Since"), h.Get("If-Match"), h.Get("If-None-Match"), h.Get("If-Unmodified-Since"), h.Get("Range"), strings.Join(xms, "\n"), resource}
	key, _ := base64.StdEncoding.DecodeString(e2eStorageKey)
	m := hmac.New(sha256.New, key)
	m.Write([]byte(strings.Join(parts, "\n")))
	return base64.StdEncoding.EncodeToString(m.Sum(nil))
}
