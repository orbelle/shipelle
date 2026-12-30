package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
)

const registryPrefix = "/arm/subscriptions/e2e-sub/resourceGroups/dev-e2e-rg/providers/Microsoft.ContainerRegistry/registries/exampleregistry"

type registryToken struct {
	ScopeMapID string `json:"scopeMapId"`
	Expiry     string `json:"expiry"`
	Polled     bool   `json:"polled"`
}

type fakeRegistry struct {
	mu        sync.Mutex
	scopeMaps map[string][]string
	pushed    []string
	tokens    map[string]*registryToken
	deleted   []string
	ops       map[string]string
	nextOp    int
	repos     map[string]bool
	removed   []string
}

var e2eRegistry = &fakeRegistry{scopeMaps: map[string][]string{}, tokens: map[string]*registryToken{}, ops: map[string]string{}, repos: map[string]bool{}}

func (g *fakeRegistry) serve(w http.ResponseWriter, r *http.Request) bool {
	rel, ok := strings.CutPrefix(r.URL.Path, registryPrefix)
	if !ok {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	parts := strings.Split(strings.Trim(rel, "/"), "/")
	switch {
	case r.Method == http.MethodGet && len(parts) == 1 && parts[0] == "tokens":
		list := []map[string]any{}
		for n, t := range g.tokens {
			list = append(list, map[string]any{"name": n, "properties": map[string]string{"scopeMapId": t.ScopeMapID}})
		}
		writeJSON(w, 200, map[string]any{"value": list})
	case r.Method == http.MethodGet && len(parts) == 1 && parts[0] == "scopeMaps":
		list := []map[string]any{}
		for n, actions := range g.scopeMaps {
			list = append(list, map[string]any{"name": n, "properties": map[string]any{"actions": actions}})
		}
		writeJSON(w, 200, map[string]any{"value": list})
	case len(parts) == 2 && parts[0] == "scopeMaps":
		switch r.Method {
		case http.MethodGet:
			actions, ok := g.scopeMaps[parts[1]]
			if !ok {
				writeJSON(w, 404, map[string]any{"error": map[string]string{"code": "ResourceNotFound"}})
				return true
			}
			writeJSON(w, 200, map[string]any{"name": parts[1], "properties": map[string]any{"actions": actions}})
		case http.MethodPut:
			var body struct {
				Properties struct {
					Actions []string `json:"actions"`
				} `json:"properties"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			g.scopeMaps[parts[1]] = body.Properties.Actions
			writeJSON(w, 201, map[string]any{"name": parts[1], "properties": map[string]any{"actions": body.Properties.Actions, "provisioningState": "Succeeded"}})
		case http.MethodDelete:
			for n, t := range g.tokens {
				if strings.HasSuffix(t.ScopeMapID, "/scopeMaps/"+parts[1]) {
					writeJSON(w, 409, map[string]any{"error": map[string]string{"code": "ScopeMapInUse", "message": "token " + n + " uses it"}})
					return true
				}
			}
			delete(g.scopeMaps, parts[1])
			w.WriteHeader(200)
		default:
			writeJSON(w, 405, map[string]any{"error": map[string]string{"code": "MethodNotAllowed"}})
		}
	case r.Method == http.MethodPut && len(parts) == 2 && parts[0] == "tokens":
		var body struct {
			Properties struct {
				ScopeMapID string `json:"scopeMapId"`
			} `json:"properties"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		g.tokens[parts[1]] = &registryToken{ScopeMapID: body.Properties.ScopeMapID}
		writeJSON(w, 201, map[string]any{"name": parts[1], "properties": map[string]string{"provisioningState": "Creating"}})
	case r.Method == http.MethodGet && len(parts) == 2 && parts[0] == "tokens":
		t, ok := g.tokens[parts[1]]
		if !ok {
			writeJSON(w, 404, map[string]any{"error": map[string]string{"code": "ResourceNotFound"}})
			return true
		}
		t.Polled = true
		writeJSON(w, 200, map[string]any{"name": parts[1], "properties": map[string]string{"provisioningState": "Succeeded", "scopeMapId": t.ScopeMapID}})
	case r.Method == http.MethodDelete && len(parts) == 2 && parts[0] == "tokens":
		delete(g.tokens, parts[1])
		g.deleted = append(g.deleted, parts[1])
		w.WriteHeader(200)
	case r.Method == http.MethodPost && len(parts) == 1 && parts[0] == "generateCredentials":
		var body struct {
			TokenID string `json:"tokenId"`
			Expiry  string `json:"expiry"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		name := body.TokenID[strings.LastIndex(body.TokenID, "/")+1:]
		t, ok := g.tokens[name]
		if !ok {
			writeJSON(w, 404, map[string]any{"error": map[string]string{"code": "TokenNotFound"}})
			return true
		}
		t.Expiry = body.Expiry
		g.nextOp++
		op := "op" + strconv.Itoa(g.nextOp)
		g.ops[op] = name
		w.Header().Set("Location", "http://"+r.Host+registryPrefix+"/operationResults/"+op+"?api-version=2023-07-01")
		w.WriteHeader(202)
	case r.Method == http.MethodGet && len(parts) == 2 && parts[0] == "operationResults":
		name, ok := g.ops[parts[1]]
		if !ok {
			writeJSON(w, 404, map[string]any{"error": map[string]string{"code": "NotFound"}})
			return true
		}
		writeJSON(w, 200, map[string]any{"username": name, "passwords": []map[string]string{{"name": "password1", "value": "e2e-push-" + name}}})
	default:
		writeJSON(w, 405, map[string]any{"error": map[string]string{"code": "MethodNotAllowed"}})
	}
	return true
}

func (g *fakeRegistry) debug(w http.ResponseWriter, _ *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	writeJSON(w, 200, map[string]any{"tokens": g.tokens, "deleted": g.deleted, "repos": g.repos, "removed": g.removed, "scopeMaps": g.scopeMaps, "pushed": g.pushed})
}

func (g *fakeRegistry) push(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.repos[r.PathValue("repo")+"/"+r.PathValue("name")] = true
	w.WriteHeader(204)
}

func (g *fakeRegistry) exchange(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	user, pass, _ := r.BasicAuth()
	t, ok := g.tokens[user]
	if !ok || pass != "e2e-push-"+user || r.URL.Query().Get("service") != "exampleregistry.azurecr.io" {
		writeJSON(w, 401, map[string]any{"errors": []map[string]string{{"code": "UNAUTHORIZED"}}})
		return
	}
	scope := r.URL.Query().Get("scope")
	if repo, ok := strings.CutSuffix(strings.TrimPrefix(scope, "repository:"), ":push"); ok && strings.HasPrefix(scope, "repository:apps/") {
		if !g.mayPush(t.ScopeMapID, repo) {
			writeJSON(w, 403, map[string]any{"errors": []map[string]string{{"code": "DENIED", "message": "token " + user + " may not push " + repo}}})
			return
		}
		writeJSON(w, 200, map[string]string{"access_token": "acr-push:" + repo})
		return
	}
	if !strings.HasSuffix(t.ScopeMapID, "/scopeMaps/shipelle-apps-delete") || !strings.HasPrefix(scope, "repository:apps/") || !strings.HasSuffix(scope, ":delete") {
		writeJSON(w, 403, map[string]any{"errors": []map[string]string{{"code": "DENIED"}}})
		return
	}
	writeJSON(w, 200, map[string]string{"access_token": "acr:" + strings.TrimSuffix(strings.TrimPrefix(scope, "repository:"), ":delete")})
}

func (g *fakeRegistry) deleteRepo(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	repo := r.PathValue("repo") + "/" + r.PathValue("name")
	if r.Header.Get("Authorization") != "Bearer acr:"+repo {
		writeJSON(w, 401, map[string]any{"errors": []map[string]string{{"code": "UNAUTHORIZED"}}})
		return
	}
	if !g.repos[repo] {
		writeJSON(w, 404, map[string]any{"errors": []map[string]string{{"code": "NAME_UNKNOWN"}}})
		return
	}
	delete(g.repos, repo)
	g.removed = append(g.removed, repo)
	writeJSON(w, 202, map[string]any{"manifestsDeleted": []string{}, "tagsDeleted": []string{}})
}

func (g *fakeRegistry) mayPush(scopeMapID, repo string) bool {
	name := scopeMapID[strings.LastIndex(scopeMapID, "/")+1:]
	for _, a := range g.scopeMaps[name] {
		if a == "repositories/"+repo+"/content/write" {
			return true
		}
		if prefix, ok := strings.CutSuffix(a, "/*/content/write"); ok && strings.HasPrefix("repositories/"+repo, prefix+"/") && !strings.Contains(strings.TrimPrefix("repositories/"+repo, prefix+"/"), "/") {
			return true
		}
	}
	return false
}

func (g *fakeRegistry) pushManifest(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	repo := r.PathValue("repo") + "/" + r.PathValue("name")
	if r.Header.Get("Authorization") != "Bearer acr-push:"+repo {
		writeJSON(w, 401, map[string]any{"errors": []map[string]string{{"code": "UNAUTHORIZED"}}})
		return
	}
	g.repos[repo] = true
	g.pushed = append(g.pushed, repo+":"+r.PathValue("tag"))
	w.WriteHeader(201)
}

func (g *fakeRegistry) pullLogin(w http.ResponseWriter, r *http.Request) {
	if r.PostFormValue("grant_type") != "access_token" || r.PostFormValue("service") != "exampleregistry.azurecr.io" || r.PostFormValue("access_token") != "mi:"+pullClient+":https://containerregistry.azure.net" {
		writeJSON(w, 401, map[string]any{"errors": []map[string]string{{"code": "UNAUTHORIZED"}}})
		return
	}
	writeJSON(w, 200, map[string]string{"refresh_token": "acr-pull"})
}

func (g *fakeRegistry) pullToken(w http.ResponseWriter, r *http.Request) {
	repo, pull := strings.CutSuffix(strings.TrimPrefix(r.PostFormValue("scope"), "repository:"), ":pull")
	if !pull || r.PostFormValue("grant_type") != "refresh_token" || r.PostFormValue("refresh_token") != "acr-pull" {
		writeJSON(w, 401, map[string]any{"errors": []map[string]string{{"code": "UNAUTHORIZED"}}})
		return
	}
	writeJSON(w, 200, map[string]string{"access_token": "acr-pull:" + repo})
}

func (g *fakeRegistry) manifest(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	repo := r.PathValue("repo") + "/" + r.PathValue("name")
	switch {
	case r.Header.Get("Authorization") != "Bearer acr-pull:"+repo:
		w.WriteHeader(401)
	case !g.repos[repo]:
		w.WriteHeader(404)
	default:
		w.Header().Set("Docker-Content-Digest", imageDigest(repo, r.PathValue("tag")))
	}
}

func imageDigest(repo, tag string) string {
	return fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(repo+":"+tag)))
}
