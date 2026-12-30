package cli

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

type dockerCall struct {
	args  []string
	stdin string
}

type fakeDocker struct {
	mu    sync.Mutex
	calls []dockerCall
	err   error
}

func (f *fakeDocker) run(_ context.Context, args []string, stdin io.Reader, stdout, _ io.Writer) error {
	b, _ := io.ReadAll(stdin)
	f.mu.Lock()
	f.calls = append(f.calls, dockerCall{args, string(b)})
	f.mu.Unlock()
	if f.err == nil {
		_, _ = io.WriteString(stdout, "Login Succeeded\n")
	}
	return f.err
}

func newFakeRegistryServer(t *testing.T) (*httptest.Server, *[]string) {
	var reqs []string
	srv := newNamedHealthServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqs = append(reqs, r.Method+" "+r.URL.Path)
		switch {
		case r.Method == "POST" && r.URL.Path == "/v1/registry/token":
			_ = json.NewEncoder(w).Encode(map[string]string{"env": "dev", "registry": "exampleregistry.azurecr.io", "username": "shipellepush-1-abc", "password": "s3cret-push", "expires": "2026-11-30T07:00:00Z", "repositories": "apps/*"})
		case r.Method == "POST" && r.URL.Path == "/v1/apps/hello/create":
			_ = json.NewEncoder(w).Encode(map[string]any{"env": "dev", "app": "hello", "registry": "exampleregistry.azurecr.io", "repository": "exampleregistry.azurecr.io/apps/hello", "deployed": false})
		case r.Method == "POST" && r.URL.Path == "/v1/apps/shipelle/create":
			w.WriteHeader(409)
			_, _ = w.Write([]byte(`{"error":"refusing to create shipelle: it is the shipelle server itself"}`))
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &reqs
}

func TestAuthDocker(t *testing.T) {
	srv, reqs := newFakeRegistryServer(t)
	fd := &fakeDocker{}
	d := (&fakeRelease{srv: srv}).deps()
	d.docker = fd.run
	code, out, errOut := runCmd(d, "auth", "docker")
	if code != 0 || len(fd.calls) != 1 {
		t.Fatalf("auth docker: %d %q %q", code, out, errOut)
	}
	c := fd.calls[0]
	if strings.Join(c.args, " ") != "login exampleregistry.azurecr.io --username shipellepush-1-abc --password-stdin" || c.stdin != "s3cret-push" {
		t.Fatalf("docker: %+v", c)
	}
	if strings.Contains(out+errOut, "s3cret-push") || !strings.Contains(out, "until 2026-11-30T07:00:00Z") || !strings.Contains(out, "exampleregistry.azurecr.io/apps/*") || strings.Contains(out, "Login Succeeded") {
		t.Fatalf("output: %q %q", out, errOut)
	}
	code, out, errOut = runCmd(d, "auth", "docker", "--json")
	if code != 0 || strings.Contains(out+errOut, "s3cret-push") || !strings.Contains(out, `"expires": "2026-11-30T07:00:00Z"`) {
		t.Fatalf("json: %d %q", code, out)
	}
	if strings.Join(*reqs, ",") != "POST /v1/registry/token,POST /v1/registry/token" {
		t.Fatalf("requests: %v", *reqs)
	}
	fd.err = errors.New("exit status 1")
	if code, out, errOut := runCmd(d, "auth", "docker"); code != 1 || !strings.Contains(errOut, "docker login to exampleregistry.azurecr.io failed") || strings.Contains(out+errOut, "s3cret-push") {
		t.Fatalf("docker fails: %d %q %q", code, out, errOut)
	}
	for _, args := range [][]string{{"auth"}, {"auth", "kube"}, {"auth", "docker", "extra"}} {
		if code, _, _ := runCmd(d, args...); code != 2 {
			t.Errorf("%v: %d", args, code)
		}
	}
}

func TestAuthDockerOfALimitedEntry(t *testing.T) {
	answer, query := "", ""
	srv := newNamedHealthServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query = r.URL.RawQuery
		_, _ = io.WriteString(w, `{"env":"dev","registry":"r.example","username":"u","password":"s3cret-push","expires":"2026-11-30T07:00:00Z",`+answer+`}`)
	}))
	t.Cleanup(srv.Close)
	d := (&fakeRelease{srv: srv}).deps()
	d.docker = (&fakeDocker{}).run
	answer = `"repositories":"apps/api, apps/web","readOnly":["apps/base","tools/build"],"leftOut":[{"app":"old","reason":"someone without a limit runs shipelle deploy"}]`
	code, out, errOut := runCmd(d, "auth", "docker", "--app", "web")
	if code != 0 || query != "app=web" {
		t.Fatalf("%d %q, query %q", code, errOut, query)
	}
	for _, want := range []string{"it may push r.example/apps/api, r.example/apps/web only\n", "it may also pull r.example/apps/base, r.example/tools/build\n", "left out old: someone without a limit runs shipelle deploy\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("the output lacks %q: %s", want, out)
		}
	}
	code, out, _ = runCmd(d, "auth", "docker", "--json")
	var got struct {
		ReadOnly []string
		LeftOut  []struct{ App, Reason string }
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil || code != 0 || len(got.ReadOnly) != 2 || len(got.LeftOut) != 1 || got.LeftOut[0].App != "old" || got.LeftOut[0].Reason == "" {
		t.Errorf("json: %d %s", code, out)
	}
	answer = `"repositories":"","readOnly":["apps/base"]`
	if _, out, _ = runCmd(d, "auth", "docker"); !strings.Contains(out, "it may push nothing\n") {
		t.Errorf("only shared images: %s", out)
	}
	answer = `"repositories":"apps/*"`
	if _, out, _ = runCmd(d, "auth", "docker", "--json"); strings.Contains(out, "readOnly") || strings.Contains(out, "leftOut") {
		t.Errorf("without a limit: %s", out)
	}
}

func TestAppsCreateCommand(t *testing.T) {
	srv, _ := newFakeRegistryServer(t)
	d := (&fakeRelease{srv: srv}).deps()
	code, out, errOut := runCmd(d, "apps", "create", "hello")
	if code != 0 || !strings.Contains(out, "images go to exampleregistry.azurecr.io/apps/hello") || !strings.Contains(out, "shipelle auth docker") || !strings.Contains(out, "docker push exampleregistry.azurecr.io/apps/hello:<tag>") || !strings.Contains(out, "shipelle deploy --image hello:<tag>") {
		t.Fatalf("create: %d %q %q", code, out, errOut)
	}
	if code, out, _ := runCmd(d, "apps", "create", "hello", "--json"); code != 0 || !strings.Contains(out, `"repository": "exampleregistry.azurecr.io/apps/hello"`) {
		t.Fatalf("json: %d %q", code, out)
	}
	if code, _, errOut := runCmd(d, "apps", "create", "shipelle"); code != 1 || !strings.Contains(errOut, "shipelle server itself") {
		t.Fatalf("self: %d %q", code, errOut)
	}
	for _, args := range [][]string{{"apps", "create"}, {"apps", "create", "Bad"}, {"apps", "create", "a", "b"}} {
		if code, _, _ := runCmd(d, args...); code != 2 {
			t.Errorf("%v: %d", args, code)
		}
	}
}

func TestDeployImage(t *testing.T) {
	f := newFakeDeploy(t, "Healthy")
	for _, ref := range []string{"hello:v1", "apps/hello:v1", "exampleregistry.azurecr.io/apps/hello:v1"} {
		code, out, errOut := runDeploy(f.deps(), "--dir", exampleDir, "--image", ref, "--no-wait")
		if code != 0 {
			t.Fatalf("%s: %d %q %q", ref, code, out, errOut)
		}
		b := f.bodies[len(f.bodies)-1]
		if b["source"] != "shipelle" || b["tag"] != "v1" {
			t.Fatalf("%s: body %v", ref, b)
		}
	}
	n := len(f.requests)
	for _, args := range [][]string{
		{"--image", "other:v1"},
		{"--image", "hello"},
		{"--image", "hello:v1", "--tag", "v1"},
		{"--image", "hello:bad tag"},
	} {
		if code, _, errOut := runDeploy(f.deps(), append([]string{"--dir", exampleDir}, args...)...); code != 2 {
			t.Errorf("%v: %d %q", args, code, errOut)
		}
	}
	if len(f.requests) != n {
		t.Fatalf("a refused --image reached the server: %v", f.requests[n:])
	}
	code, _, errOut := runDeploy(f.deps(), "--dir", exampleDir, "--image", "evil.example/apps/hello:v1")
	if code != 2 || !strings.Contains(errOut, "evil.example is not env dev's registry (exampleregistry.azurecr.io)") {
		t.Fatalf("another registry: %d %q", code, errOut)
	}
	if strings.Join(f.requests[n:], ",") != "GET /v1/env" {
		t.Fatalf("another registry did more than ask the server for its registry: %v", f.requests[n:])
	}
	n = len(f.requests)
	if code, _, _ := runDeploy(f.deps(), "--dir", exampleDir, "--tag", "v2", "--no-wait"); code != 0 || f.bodies[len(f.bodies)-1]["source"] != "" {
		t.Fatalf("--tag sends a source: %v", f.bodies[len(f.bodies)-1])
	}
}

func TestParseImageRef(t *testing.T) {
	for ref, want := range map[string][3]string{"web:v1.2": {"web", "v1.2", ""}, "apps/web:sha-1": {"web", "sha-1", ""}, "EXAMPLEREGISTRY.azurecr.io/apps/web:v1": {"web", "v1", "EXAMPLEREGISTRY.azurecr.io"}} {
		app, tag, registry, err := parseImageRef(ref)
		if err != nil || app != want[0] || tag != want[1] || registry != want[2] {
			t.Errorf("%s: %s %s %s %v", ref, app, tag, registry, err)
		}
	}
	for _, bad := range []string{"web", "web:", "apps/x/web:v1", "Web:v1"} {
		if _, _, _, err := parseImageRef(bad); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
}
