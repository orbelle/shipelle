package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/orbelle/shipelle/internal/auth"
)

type failingTokens struct{}

func (failingTokens) Token(context.Context) (string, error) { return "", auth.ErrSignedOut }

func runEnv(d deps, args ...string) (int, string, string) {
	var out, errOut bytes.Buffer
	code := runWith(d, append([]string{"env"}, args...), &out, &errOut)
	return code, out.String(), errOut.String()
}

type envView struct {
	Account       string `json:"account"`
	Env           string `json:"env"`
	Subscription  string `json:"subscription"`
	ResourceGroup string `json:"resourceGroup"`
	Location      string `json:"location"`
}

func TestEnvShowsScope(t *testing.T) {
	f := newFakeReadServer(t)
	code, out, errOut := runEnv(f.deps())
	if code != 0 {
		t.Fatalf("code %d, stderr %q", code, errOut)
	}
	want := "account         dev@example.com\nenv             dev\nsubscription    11111111-2222-3333-4444-555555555555\nresource group  dev-rg\nlocation        westeurope\n"
	if out != want {
		t.Fatalf("output %q", out)
	}
	if p := f.paths(); len(p) != 1 || p[0] != "GET /v1/env" {
		t.Fatalf("requests %v", p)
	}
	f.checkOnlyServerReads(t)
}

func TestEnvJSON(t *testing.T) {
	f := newFakeReadServer(t)
	code, out, _ := runEnv(f.deps(), "--json", "--env", "dev")
	var v envView
	if code != 0 || json.Unmarshal([]byte(out), &v) != nil {
		t.Fatalf("code %d, output %q", code, out)
	}
	want := envView{Account: "dev@example.com", Env: "dev", Subscription: "11111111-2222-3333-4444-555555555555", ResourceGroup: "dev-rg", Location: "westeurope"}
	if v != want {
		t.Fatalf("got %+v", v)
	}
	var keys map[string]any
	_ = json.Unmarshal([]byte(out), &keys)
	if len(keys) != 5 {
		t.Fatalf("json keys %v", keys)
	}
}

func TestEnvShowsTheLimit(t *testing.T) {
	f := newFakeReadServer(t)
	f.env = strings.TrimSuffix(f.env, "}") + `,"apps":["orders-api","web"]}`
	if code, out, errOut := runEnv(f.deps()); code != 0 || !strings.HasSuffix(out, "limited to      orders-api, web\n") {
		t.Errorf("code %d, output %q, stderr %q", code, out, errOut)
	}
	code, out, _ := runEnv(f.deps(), "--json")
	var v struct{ Apps []string }
	if code != 0 || json.Unmarshal([]byte(out), &v) != nil || strings.Join(v.Apps, ",") != "orders-api,web" {
		t.Errorf("code %d, output %q", code, out)
	}
}

func TestEnvRefusesOtherEnv(t *testing.T) {
	for _, name := range []string{"prod", "qa", "prd"} {
		f := newFakeReadServer(t)
		code, _, errOut := runEnv(f.deps(), "--env", name)
		if code != 1 || !strings.Contains(errOut, `says it is environment "dev", not "`+name+`"`) {
			t.Fatalf("%s: code %d, stderr %q", name, code, errOut)
		}
		if p := f.paths(); len(p) != 0 {
			t.Fatalf("%s: requests made: %v", name, p)
		}
	}
}

func TestEnvChecksTag(t *testing.T) {
	f := newFakeReadServer(t)
	f.fail, f.failBody = 502, `{"error":"resource group dev-rg is not tagged Environment=dev"}`
	code, out, errOut := runEnv(f.deps())
	if code != 1 || out != "" || !strings.Contains(errOut, "is not tagged Environment=dev") {
		t.Fatalf("code %d, stdout %q, stderr %q", code, out, errOut)
	}
}

func TestEnvNoCredential(t *testing.T) {
	f := newFakeReadServer(t)
	d := f.deps()
	d.serverTokens = func() (auth.TokenSource, error) { return nil, errors.New("no token source") }
	code, _, errOut := runEnv(d)
	if code != 1 || !strings.Contains(errOut, "no token source") {
		t.Fatalf("code %d, stderr %q", code, errOut)
	}
}

func TestEnvUsage(t *testing.T) {
	code, _, errOut := runEnv(deps{}, "extra")
	if code != 2 || !strings.Contains(errOut, "usage") {
		t.Fatalf("code %d, stderr %q", code, errOut)
	}
}

func TestEnvAccountIsTheServersCaller(t *testing.T) {
	f := newFakeReadServer(t)
	d := f.deps()
	d.serverTokens = func() (auth.TokenSource, error) { return auth.Static("clerk-token-without-email"), nil }
	code, out, errOut := runEnv(d, "--json")
	var v envView
	if code != 0 || json.Unmarshal([]byte(out), &v) != nil || v.Account != "dev@example.com" {
		t.Fatalf("code %d, output %q, stderr %q", code, out, errOut)
	}
}

func TestEnvShowsTheAppLimits(t *testing.T) {
	f := newFakeReadServer(t)
	f.env = strings.TrimSuffix(f.env, "}") + `,"appLimits":{"count":20,"cpu":2.5,"memory":"4Gi","replicas":5}}`
	if code, out, errOut := runEnv(f.deps()); code != 0 || !strings.HasSuffix(out, "\napp limits      at most container apps 20, cpu 2.5, memory 4Gi, replicas of one app 5\n") {
		t.Errorf("code %d, output %q, stderr %q", code, out, errOut)
	}
	code, out, _ := runEnv(f.deps(), "--json")
	var v struct{ AppLimits map[string]any }
	if code != 0 || json.Unmarshal([]byte(out), &v) != nil || len(v.AppLimits) != 4 || v.AppLimits["memory"] != "4Gi" {
		t.Errorf("code %d, output %q", code, out)
	}
	f.env = strings.Replace(f.env, `"count":20,"cpu":2.5,"memory":"4Gi",`, "", 1)
	if _, out, _ := runEnv(f.deps()); !strings.HasSuffix(out, "\napp limits      at most replicas of one app 5\n") {
		t.Errorf("one alone: %q", out)
	}
}

func TestHelpDescribesTheAppLimits(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := runWith(deps{}, []string{"help", "deploy"}, &out, &errOut); code != 0 || !strings.Contains(out.String(), "Limits on container apps") || !strings.Contains(out.String(), "`shipelle env` shows the limits that are set") {
		t.Errorf("code %d, stderr %q", code, errOut.String())
	}
}
