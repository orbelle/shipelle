package cli

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRedisAttachAndDetach(t *testing.T) {
	f := newFakeDBServer(t)
	f.answer = `{"env":"dev","app":"web","keyPrefix":"web:","vars":["REDIS_URL","REDIS_KEY_PREFIX"],"revision":"web--r1"}`
	code, out, errOut := runRead(f.deps(), "redis", "attach", "-a", "web")
	if code != 0 || !strings.Contains(out, "for keys that start with web:") || !strings.Contains(out, "set REDIS_URL, REDIS_KEY_PREFIX as secrets of web; new revision web--r1") {
		t.Fatalf("attach: %d %q %q", code, out, errOut)
	}
	code, out, _ = runRead(f.deps(), "redis", "attach", "-a", "web", "--json")
	var res map[string]any
	if code != 0 || json.Unmarshal([]byte(out), &res) != nil || res["revision"] != "web--r1" {
		t.Fatalf("json: %d %q", code, out)
	}
	if code, out, _ := runRead(f.deps(), "redis", "detach", "--app", "web"); code != 0 || !strings.Contains(out, "its credential no longer works") {
		t.Fatalf("detach: %d %q", code, out)
	}
	if got := strings.Join(f.calls, ","); got != "POST /v1/apps/web/redis,POST /v1/apps/web/redis,DELETE /v1/apps/web/redis" {
		t.Fatalf("calls %s", got)
	}
	f.status, f.answer = 409, `{"error":"no Redis is configured in env dev: SHIPELLE_SERVER_REDIS_URL is unset on the shipelle server"}`
	if code, _, errOut := runRead(f.deps(), "redis", "attach", "-a", "web"); code != 1 || !strings.Contains(errOut, "no Redis is configured in env dev: SHIPELLE_SERVER_REDIS_URL is unset") {
		t.Fatalf("no Redis: %d %q", code, errOut)
	}
	f.status, f.answer = 404, "404 page not found"
	if code, _, errOut := runRead(f.deps(), "redis", "attach", "-a", "web"); code != 1 || !strings.Contains(errOut, "needs a newer shipelle server release") {
		t.Fatalf("older server: %d %q", code, errOut)
	}
}

func TestRedisUsage(t *testing.T) {
	f := newFakeDBServer(t)
	for _, args := range [][]string{{"redis"}, {"redis", "create"}, {"redis", "attach"}, {"redis", "attach", "web"}, {"redis", "attach", "x", "-a", "web"}, {"redis", "detach", "-a", "Web"}} {
		if code, _, errOut := runRead(f.deps(), args...); code != 2 || !strings.Contains(errOut, "shipelle") {
			t.Errorf("%v: %d %q", args, code, errOut)
		}
	}
	if len(f.calls) != 0 {
		t.Fatalf("requests made: %v", f.calls)
	}
}
