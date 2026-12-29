package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	sandboxGroup            = "e2e-boxes"
	sandboxGroupPath        = "/sandbox/subscriptions/e2e-sub/resourceGroups/dev-e2e-rg/sandboxGroups/" + sandboxGroup + "/"
	runningSandbox          = "0b51f3a2-6c0e-4d0b-9a53-3f1c1c0e2e01"
	stoppedSandbox          = "0b51f3a2-6c0e-4d0b-9a53-3f1c1c0e2e02"
	sandboxAPIVersion       = "2026-02-01-preview"
	sandboxDeployAPIVersion = "2026-09-01-preview"
)

var sandboxClock = time.Now().UTC()

type fakeBox struct {
	json  map[string]any
	disk  string
	env   map[string]string
	state string
	then  string
}

type sandboxFake struct {
	mu        sync.Mutex
	n         int
	boxes     map[string]*fakeBox
	disks     map[string]map[string]any
	snapshots map[string]*fakeBox
	made      []string
}

func newSandboxFake() *sandboxFake {
	f := &sandboxFake{boxes: map[string]*fakeBox{}, disks: map[string]map[string]any{}, snapshots: map[string]*fakeBox{}}
	f.boxes[runningSandbox] = &fakeBox{json: sandboxJSON(runningSandbox, map[string]string{"name": "e2e-builder"}, 5*time.Minute), state: "Running"}
	f.boxes[stoppedSandbox] = &fakeBox{json: sandboxJSON(stoppedSandbox, map[string]string{"name": "e2e-tester"}, 26*time.Hour), state: "Stopped"}
	return f
}

func sandboxJSON(id string, labels map[string]string, age time.Duration) map[string]any {
	return map[string]any{
		"id": id, "labels": labels,
		"sourcesRef": map[string]any{"diskImage": map[string]any{"id": "e2e-image", "isPublic": false}},
		"resources":  map[string]string{"cpu": "4000m", "memory": "8192Mi", "disk": "81920Mi"},
		"ports":      []any{}, "createdAt": sandboxClock.Add(-age).Format("2006-01-02T15:04:05.000000-07:00"),
		"region": "westeurope", "osType": "Linux",
	}
}

func (b *fakeBox) view() map[string]any {
	b.json["state"] = b.state
	return b.json
}

func (b *fakeBox) becomes(now, then string) {
	b.state, b.then = now, then
}

func (b *fakeBox) settle() {
	if b.then != "" {
		b.becomes(b.then, "")
	}
}

func sandboxError(w http.ResponseWriter, status int, code string) {
	writeJSON(w, status, map[string]any{"error": map[string]string{"code": code}})
}

func (f *sandboxFake) id(kind string) string {
	f.n++
	id := fmt.Sprintf("0b51f3a2-6c0e-4d0b-9a53-%012x", f.n)
	f.made = append(f.made, kind+"/"+id)
	return id
}

func (f *sandboxFake) serve(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer mi:mi-client:https://management.azuredevcompute.io" {
		sandboxError(w, 401, "Unauthorized")
		return
	}
	what := r.Method + " " + strings.TrimPrefix(r.URL.Path, sandboxGroupPath)
	version := sandboxDeployAPIVersion
	if what == "GET sandboxes" {
		version = sandboxAPIVersion
	}
	if r.URL.Query().Get("api-version") != version {
		sandboxError(w, 400, "UnsupportedApiVersion")
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, sandboxGroupPath), "/")
	switch {
	case parts[0] == "sandboxes" && len(parts) <= 3:
		f.sandbox(w, r, parts[1:])
	case parts[0] == "diskimages" && len(parts) <= 2:
		f.disk(w, r, parts[1:])
	case parts[0] == "snapshots" && len(parts) <= 2:
		f.snapshot(w, r, parts[1:])
	default:
		sandboxError(w, 404, "NotFound")
	}
}

func (f *sandboxFake) sandbox(w http.ResponseWriter, r *http.Request, at []string) {
	if len(at) == 0 {
		if r.Method == http.MethodPost {
			f.create(w, r)
			return
		}
		list := []any{}
		for _, id := range sortedKeys(f.boxes) {
			f.boxes[id].settle()
			list = append(list, f.boxes[id].view())
		}
		writeJSON(w, 200, list)
		return
	}
	id := at[0]
	box := f.boxes[id]
	if box == nil {
		sandboxError(w, 404, "SandboxNotFound")
		return
	}
	what := r.Method + " " + strings.Join(at[1:], "/")
	switch what {
	case "GET ":
		writeJSON(w, 200, box.view())
		box.settle()
	case "DELETE ":
		delete(f.boxes, id)
		w.WriteHeader(204)
	case "POST stop":
		if box.state != "Running" {
			sandboxError(w, 409, "SandboxNotRunning")
			return
		}
		snap := f.id("snapshots")
		f.snapshots[snap] = &fakeBox{json: map[string]any{"id": snap, "sandboxId": id}, disk: box.disk}
		box.becomes("Stopping", "Stopped")
		writeJSON(w, 200, f.snapshots[snap].json)
	case "POST resume":
		if box.state != "Stopped" {
			sandboxError(w, 409, "SandboxNotStopped")
			return
		}
		box.becomes("Creating", "Running")
		writeJSON(w, 200, box.view())
	case "POST executeCommand":
		if box.state != "Running" {
			sandboxError(w, 409, "SandboxNotRunning")
			return
		}
		runInBox(w, r, box.env)
	default:
		sandboxError(w, 404, "NotFound")
	}
}

func (f *sandboxFake) create(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Labels      map[string]string `json:"labels"`
		Environment map[string]string `json:"environment"`
		Resources   map[string]string `json:"resources"`
		SourcesRef  struct {
			DiskImage struct {
				ID string `json:"id"`
			} `json:"diskImage"`
		} `json:"sourcesRef"`
		Lifecycle struct {
			Suspend struct {
				Enabled bool   `json:"enabled"`
				Mode    string `json:"mode"`
			} `json:"autoSuspendPolicy"`
		} `json:"lifecycle"`
	}
	_ = json.NewDecoder(r.Body).Decode(&b)
	if b.Lifecycle.Suspend.Enabled && b.Lifecycle.Suspend.Mode == "" {
		writeJSON(w, 400, map[string]any{"errors": map[string][]string{"AutoSuspendPolicy.Mode": {"Mode is required when auto-suspend is enabled."}}})
		return
	}
	disk := f.disks[b.SourcesRef.DiskImage.ID]
	if disk == nil || diskState(disk) != "Ready" {
		sandboxError(w, 400, "DiskImageNotReady")
		return
	}
	id := f.id("sandboxes")
	v := sandboxJSON(id, b.Labels, time.Since(sandboxClock)*-1)
	v["resources"] = map[string]string{"cpu": b.Resources["cpu"], "memory": b.Resources["memory"], "disk": "20480Mi"}
	f.boxes[id] = &fakeBox{json: v, disk: b.SourcesRef.DiskImage.ID, env: b.Environment}
	f.boxes[id].becomes("Creating", "Running")
	writeJSON(w, 201, f.boxes[id].view())
}

func runInBox(w http.ResponseWriter, r *http.Request, env map[string]string) {
	var b struct {
		Command string   `json:"command"`
		Args    []string `json:"args"`
	}
	_ = json.NewDecoder(r.Body).Decode(&b)
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(r.Context(), b.Command, b.Args...)
	cmd.Stdout, cmd.Stderr, cmd.Env = &stdout, &stderr, []string{"PATH=" + os.Getenv("PATH")}
	for k, v := range env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	start, code := time.Now(), 0
	if err := cmd.Run(); err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			sandboxError(w, 400, "CommandNotStarted")
			return
		}
		code = exit.ExitCode()
	}
	writeJSON(w, 200, map[string]any{"exitCode": code, "stdout": stdout.String(), "stderr": stderr.String(), "executionTimeMs": time.Since(start).Milliseconds()})
}

func diskState(disk map[string]any) string {
	return disk["status"].(map[string]string)["state"]
}

func (f *sandboxFake) disk(w http.ResponseWriter, r *http.Request, at []string) {
	if len(at) == 0 && r.Method == http.MethodPost {
		var b struct {
			Labels map[string]string `json:"labels"`
			Source struct {
				Image string `json:"imageUrl"`
				Auth  struct {
					Identity struct {
						ID string `json:"identityResourceId"`
					} `json:"identity"`
				} `json:"authentication"`
			} `json:"source"`
		}
		_ = json.NewDecoder(r.Body).Decode(&b)
		if !strings.Contains(b.Source.Image, "@sha256:") || b.Source.Auth.Identity.ID != pullIdentity {
			sandboxError(w, 400, "BadSource")
			return
		}
		id := f.id("diskimages")
		f.disks[id] = map[string]any{"id": id, "labels": b.Labels, "image": map[string]string{"base": b.Source.Image}, "status": map[string]string{"state": "Building"}}
		writeJSON(w, 201, f.disks[id])
		return
	}
	if len(at) == 0 {
		list := []any{}
		for _, id := range sortedKeys(f.disks) {
			list = append(list, f.disks[id])
		}
		writeJSON(w, 200, map[string]any{"value": list})
		return
	}
	disk := f.disks[at[0]]
	switch {
	case disk == nil:
		sandboxError(w, 404, "DiskImageNotFound")
	case r.Method == http.MethodGet:
		writeJSON(w, 200, disk)
		disk["status"] = map[string]string{"state": "Ready"}
	case r.Method == http.MethodDelete:
		for _, users := range []map[string]*fakeBox{f.boxes, f.snapshots} {
			for _, b := range users {
				if b.disk == at[0] {
					sandboxError(w, 409, "DiskImageInUse")
					return
				}
			}
		}
		delete(f.disks, at[0])
		w.WriteHeader(204)
	default:
		sandboxError(w, 405, "MethodNotAllowed")
	}
}

func (f *sandboxFake) snapshot(w http.ResponseWriter, r *http.Request, at []string) {
	switch {
	case r.Method == http.MethodGet && len(at) == 0:
		list := []any{}
		for _, id := range sortedKeys(f.snapshots) {
			list = append(list, f.snapshots[id].json)
		}
		writeJSON(w, 200, map[string]any{"value": list})
	case r.Method == http.MethodDelete && len(at) == 1 && f.snapshots[at[0]] != nil:
		delete(f.snapshots, at[0])
		w.WriteHeader(204)
	default:
		sandboxError(w, 404, "SnapshotNotFound")
	}
}

func (f *sandboxFake) debug(w http.ResponseWriter, _ *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	writeJSON(w, 200, map[string]any{"made": f.made, "sandboxes": sortedKeys(f.boxes), "diskimages": sortedKeys(f.disks), "snapshots": sortedKeys(f.snapshots)})
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
