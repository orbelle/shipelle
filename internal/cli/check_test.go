package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func fakeCheckServer(t *testing.T, status int, body string) (*fakeRelease, *[]string) {
	var seen []string
	f := &fakeRelease{}
	f.srv = newNamedHealthServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.Path+" "+r.Header.Get("Authorization"))
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(f.srv.Close)
	return f, &seen
}

func runCheck(d deps, args ...string) (int, string, string) {
	var out, errOut bytes.Buffer
	code := runWith(d, append([]string{"check"}, args...), &out, &errOut)
	return code, out.String(), errOut.String()
}

const checkOK = `{"ok":true,"issuer":"https://clerk.shipelle.example.org","client":"cli_1","keys":1,"dashboard":"client web_1 accepted"}`

func TestCheckLogin(t *testing.T) {
	f, seen := fakeCheckServer(t, 200, checkOK)
	code, out, errOut := runCheck(f.deps(), "login")
	if code != 0 || out != "login: Clerk sign-in at https://clerk.shipelle.example.org is ready for env dev: discovery, signing keys and userinfo answer, the CLI client cli_1 starts a device sign-in, dashboard client web_1 accepted (nobody was signed in)\n" {
		t.Fatalf("%d %q %q", code, out, errOut)
	}
	if len(*seen) != 1 || (*seen)[0] != "POST /v1/checks/login Bearer server-token" {
		t.Fatalf("requests %v", *seen)
	}
	code, out, _ = runCheck(f.deps(), "login", "--json")
	var res map[string]any
	if err := json.Unmarshal([]byte(out), &res); err != nil || code != 0 || res["ok"] != true || res["env"] != "dev" || res["issuer"] != "https://clerk.shipelle.example.org" {
		t.Fatalf("%d %q %v", code, out, err)
	}
}

func TestCheckLoginFails(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
		want   string
	}{
		{409, `{"ok":false,"step":"config","error":"config: this shipelle server has no Clerk sign-in configured"}`, "config: this shipelle server has no Clerk"},
		{502, `{"ok":false,"step":"device","error":"device: the CLI client cli_1 cannot start a device sign-in: clerk: invalid_client"}`, "device: the CLI client"},
		{502, `{"ok":false,"step":"dashboard","error":"dashboard: Clerk refused the dashboard client web_1"}`, "dashboard: Clerk refused"},
		{403, `{"error":"caller is not in the developers group"}`, "developers group"},
	} {
		f, _ := fakeCheckServer(t, tc.status, tc.body)
		code, out, errOut := runCheck(f.deps(), "login")
		if code != 1 || out != "" || !strings.Contains(errOut, "login check in env dev failed") || !strings.Contains(errOut, tc.want) {
			t.Errorf("%d: %d %q %q", tc.status, code, out, errOut)
		}
	}
}

func TestCheckUsage(t *testing.T) {
	f, seen := fakeCheckServer(t, 200, checkOK)
	for _, args := range [][]string{{}, {"logout"}, {"login", "extra"}} {
		if code, _, errOut := runCheck(f.deps(), args...); code != 2 || !strings.Contains(errOut, "shipelle check login") {
			t.Errorf("%v: %d %q", args, code, errOut)
		}
	}
	if len(*seen) != 0 {
		t.Fatalf("called the server: %v", *seen)
	}
}
