package cli

import (
	"net/http"
	"strings"
	"testing"
)

func versionedServer(t *testing.T, version string) *fakeReadServer {
	t.Helper()
	f := newFakeReadServer(t)
	inner := f.srv.Config.Handler
	f.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if version != "" {
			w.Header().Set(VersionHeader, version)
		}
		inner.ServeHTTP(w, r)
	})
	return f
}

func noticeLine(cli, server string) string {
	return "shipelle: this shipelle is " + cli + ", the shipelle server runs " + server + ": run shipelle update\n"
}

func TestNoticeWhenOlder(t *testing.T) {
	stampVersion(t, "v0.1.57")
	plain := versionedServer(t, "")
	newer := versionedServer(t, "v0.1.92")
	for _, args := range [][]string{{"apps"}, {"apps", "--json"}, {"status", "web", "--json"}} {
		wantCode, wantOut, wantErr := runRead(plain.deps(), args...)
		code, out, errOut := runRead(newer.deps(), args...)
		if code != wantCode || out != wantOut {
			t.Fatalf("%v: the notice changed the command: %d %q, want %d %q", args, code, out, wantCode, wantOut)
		}
		if errOut != wantErr+noticeLine("v0.1.57", "v0.1.92") {
			t.Fatalf("%v: stderr %q", args, errOut)
		}
		if strings.Count(errOut, "shipelle update") != 1 {
			t.Fatalf("%v: more than one notice: %q", args, errOut)
		}
	}
}

func TestNoticeKeepsExitCode(t *testing.T) {
	stampVersion(t, "v0.1.57")
	f := versionedServer(t, "v0.1.92")
	code, out, errOut := runRead(f.deps(), "status", "nope")
	if code != 1 || out != "" || !strings.Contains(errOut, "app nope not found") || !strings.HasSuffix(errOut, noticeLine("v0.1.57", "v0.1.92")) {
		t.Fatalf("failing command: %d %q %q", code, out, errOut)
	}
}

func TestNoNoticeWithoutHeader(t *testing.T) {
	stampVersion(t, "v0.1.57")
	f := versionedServer(t, "")
	code, _, errOut := runRead(f.deps(), "apps")
	if code != 0 || errOut != "" {
		t.Fatalf("no header: %d %q", code, errOut)
	}
	if got := f.paths(); len(got) != 1 || got[0] != "GET /v1/apps" {
		t.Fatalf("the version check added requests: %v", got)
	}
}

func TestNoNoticeWhenServerFails(t *testing.T) {
	stampVersion(t, "v0.1.57")
	d := deps{
		http:   &http.Client{Transport: refuseTransport{}},
		getenv: envMap{"SHIPELLE_SERVER_URL": "http://127.0.0.1:1", "SHIPELLE_TOKEN": "t"}.get,
	}
	code, _, errOut := runRead(d, "apps")
	if code != 1 || strings.Contains(errOut, "shipelle update") {
		t.Fatalf("unreachable server: %d %q", code, errOut)
	}
}

type envMap map[string]string

func (m envMap) get(k string) string { return m[k] }

func TestNoNoticeSameVersion(t *testing.T) {
	stampVersion(t, "v0.1.92")
	f := versionedServer(t, "v0.1.92")
	if _, _, errOut := runRead(f.deps(), "apps"); errOut != "" {
		t.Fatalf("same version: %q", errOut)
	}
}

func TestNoNoticeNewerCLI(t *testing.T) {
	stampVersion(t, "v0.2.0")
	f := versionedServer(t, "v0.1.92")
	if _, _, errOut := runRead(f.deps(), "apps"); errOut != "" {
		t.Fatalf("newer CLI: %q", errOut)
	}
}

func TestNoticeNamesTheChosenEnvironment(t *testing.T) {
	stampVersion(t, "v0.1.57")
	f := versionedServer(t, "v0.1.92")
	if code, _, errOut := runRead(f.deps(), "apps", "--env", "dev"); code != 0 || !strings.Contains(errOut, "run shipelle update --env dev\n") {
		t.Fatalf("notice: %d %q", code, errOut)
	}
}

func TestNoNoticeDevBuild(t *testing.T) {
	stampVersion(t, "dev")
	f := versionedServer(t, "v0.1.92")
	if _, _, errOut := runRead(f.deps(), "apps"); errOut != "" {
		t.Fatalf("dev build: %q", errOut)
	}
}

func TestNoNoticeOffSwitch(t *testing.T) {
	stampVersion(t, "v0.1.57")
	f := versionedServer(t, "v0.1.92")
	d := f.deps()
	env := map[string]string{"SHIPELLE_SERVER_URL": f.srv.URL, NoUpdateNotice: "1"}
	d.getenv = func(k string) string { return env[k] }
	if _, _, errOut := runRead(d, "apps"); errOut != "" {
		t.Fatalf("off switch: %q", errOut)
	}
}

func TestNoNoticeOnUpdate(t *testing.T) {
	stampVersion(t, "v0.1.57")
	f := newFakeDownloads(t, "v0.1.92")
	_, _, errOut := runUpdate(updateDeps(f.srv.URL, installedCLI(t), nil), "--check")
	if strings.Contains(errOut, "run shipelle update") {
		t.Fatalf("update printed the notice: %q", errOut)
	}
}

func TestVersionCompare(t *testing.T) {
	for _, c := range []struct {
		cli, server string
		older       bool
	}{
		{"v0.1.57", "v0.1.92", true},
		{"v0.1.9", "v0.1.10", true},
		{"0.1.9", "v0.2.0", true},
		{"v1.0.0", "v0.9.9", false},
		{"v0.1.92", "v0.1.92", false},
		{"dev", "v0.1.92", false},
		{"v0.1.57", "e2e", false},
		{"v0.1.57", "", false},
		{"v0.1.57-rc1", "v0.1.92", false},
	} {
		if got := olderThan(c.cli, c.server); got != c.older {
			t.Errorf("olderThan(%q, %q) = %v", c.cli, c.server, got)
		}
	}
}
