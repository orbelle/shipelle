package server

import (
	"encoding/json"
	"strings"
	"testing"
)

const leftOut = " (the rest of Azure's answer is left out, because it may repeat the value of a secret)"

var refusedCommands = map[string]struct{ at, method, path, body string }{
	"deploy, sandbox list":  {"GET sandboxes", "POST", "/deploy", stepBody(sandboxTOML, "", 60)},
	"deploy, image list":    {"GET diskimages", "POST", "/deploy", stepBody(sandboxTOML, "", 60)},
	"deploy, image build":   {"POST diskimages", "POST", "/deploy", stepBody(sandboxTOML, "", 60)},
	"deploy, create":        {"POST sandboxes", "POST", "/deploy", stepBody(sandboxTOML, "", 60)},
	"deploy, remove old":    {"DELETE sandboxes", "POST", "/deploy", stepBody(sandboxTOML, "", 60)},
	"deploy, remove image":  {"DELETE diskimages", "POST", "/deploy", stepBody(sandboxTOML, "", 60)},
	"stop":                  {"POST sandboxes", "POST", "/stop", ""},
	"exec":                  {"POST sandboxes", "POST", "/exec", `{"command":["id"]}`},
	"status":                {"GET sandboxes", "GET", "", ""},
	"status, image list":    {"GET diskimages", "GET", "", ""},
	"destroy":               {"DELETE sandboxes", "DELETE", "", `{"confirm":"hello"}`},
	"destroy, image list":   {"GET diskimages", "DELETE", "", `{"confirm":"hello"}`},
	"destroy, remove image": {"DELETE diskimages", "DELETE", "", `{"confirm":"hello"}`},
}

func (e *apiEnv) fresh(f *fakeSandboxGroup) {
	clear(f.items)
	f.add("diskimages", "image-1", "hello", "hello--d1", "")
	f.add("sandboxes", "box-1", "hello", "hello--d1", "image-1")
	e.logs.Reset()
	e.s.posts.mu.Lock()
	defer e.s.posts.mu.Unlock()
	clear(e.s.posts.all)
}

func refusedCommand(t *testing.T, name string, set ...func(*apiEnv)) func(answer string) (message, logs string) {
	t.Helper()
	c := refusedCommands[name]
	e, f, call := newSandboxAPI(t)
	for _, s := range set {
		s(e)
	}
	return func(answer string) (string, string) {
		t.Helper()
		e.fresh(f)
		f.refuse[c.at], f.answer = 400, answer
		code, raw := call(c.method, "/v1/apps/hello"+c.path, c.body)
		if code != 502 || !strings.Contains(raw, "400 Bad Request") {
			t.Errorf("%d %s", code, raw)
		}
		return raw, e.logs.String()
	}
}

func TestARefusalOfAzureNamesTheCodeAndTheFields(t *testing.T) {
	t.Parallel()
	for name := range refusedCommands {
		t.Run(name, func(t *testing.T) {
			refused := refusedCommand(t, name)
			for answer, want := range map[string]string{
				modeRequired: "400 Bad Request, refused fields AutoSuspendPolicy.Mode" + leftOut,
				`{"title":"beside","errors":{"B.C":["beside"],"A":{"x":"beside"}}}`:   "400 Bad Request, refused fields A, B.C" + leftOut,
				`{"error":{"code":"QuotaExceeded","message":"beside"}}`:               "400 Bad Request, code QuotaExceeded" + leftOut,
				`{"error":{"code":"Bad","message":"beside"},"errors":{"A":"beside"}}`: "400 Bad Request, code Bad, refused fields A" + leftOut,
			} {
				raw, logs := refused(answer)
				if !strings.Contains(raw, want) {
					t.Errorf("%s lacks %s", raw, want)
				}
				if strings.Contains(raw+logs, "beside") || strings.Contains(raw+logs, "Mode is required") {
					t.Errorf("a text of Azure is in %s or %s", raw, logs)
				}
			}
		})
	}
}

func TestARefusalOfAzureNeverRepeatsASecret(t *testing.T) {
	t.Parallel()
	for _, value := range []string{"s3cr3t-value", `s3cr3t"value`} {
		quoted := strings.ReplaceAll(value, `"`, `\"`)
		secret := func(e *apiEnv) { e.fv.secrets["hello--greeting"] = value }
		for name := range refusedCommands {
			t.Run(name+" "+value, func(t *testing.T) {
				refused := refusedCommand(t, name, secret)
				for answer, want := range map[string]string{
					`{"errors":{"Environment.` + quoted + `":["` + quoted + `"],"Mode":["` + quoted + `"]}}`: "400 Bad Request, refused fields Mode" + leftOut,
					`{"error":{"code":"Bad` + quoted + `","message":"` + quoted + `"}}`:                      "400 Bad Request" + leftOut,
					`{"message":"` + quoted + `"}`: "400 Bad Request" + leftOut,
					value:                          "400 Bad Request" + leftOut,
				} {
					raw, logs := refused(answer)
					if !strings.Contains(raw, want) {
						t.Errorf("%s lacks %s", raw, want)
					}
					if strings.Contains(raw+logs, "s3cr3t") {
						t.Errorf("the secret is in %s or %s", raw, logs)
					}
				}
			})
		}
	}
}

func TestARefusalLeavesOutACodeOrNameOfAnUnusualForm(t *testing.T) {
	t.Parallel()
	for name := range refusedCommands {
		t.Run(name, func(t *testing.T) {
			refused := refusedCommand(t, name)
			for _, odd := range []string{"ODD name", strings.Repeat("ODD", 43), `ODD\nname`} {
				for answer, want := range map[string]string{
					`{"error":{"code":"` + odd + `","message":"beside"}}`:              "400 Bad Request" + leftOut,
					`{"errors":{"` + odd + `":["beside"]}}`:                            "400 Bad Request" + leftOut,
					`{"errors":{"` + odd + `":["beside"],"$.a['B-c'][0]":["beside"]}}`: "400 Bad Request, refused fields $.a['B-c'][0]" + leftOut,
				} {
					raw, logs := refused(answer)
					var said struct {
						Error string `json:"error"`
					}
					_ = json.Unmarshal([]byte(raw), &said)
					if !strings.Contains(said.Error, want) {
						t.Errorf("%s lacks %s", raw, want)
					}
					if strings.Contains(raw+logs, "ODD") || strings.Contains(raw+logs, "beside") {
						t.Errorf("an unusual name or a text of Azure is in %s or %s", raw, logs)
					}
				}
			}
		})
	}
}

func TestARefusedDeployNeverRepeatsAVariable(t *testing.T) {
	t.Parallel()
	const value = "v4riable"
	for name, c := range refusedCommands {
		if c.path != "/deploy" {
			continue
		}
		t.Run(name, func(t *testing.T) {
			e, f, call := newSandboxAPI(t)
			for _, answer := range []string{`{"errors":{"` + value + `":["` + value + `"]}}`, `{"error":{"code":"` + value + `","message":"` + value + `"}}`, value} {
				e.fresh(f)
				f.refuse[c.at], f.answer = 400, answer
				code, raw := call("POST", "/v1/apps/hello/deploy", stepBody(strings.Replace(sandboxTOML, `"dev"`, `"`+value+`"`, 1), "", 60))
				if code != 502 || !strings.Contains(raw, "400 Bad Request"+leftOut) || strings.Contains(raw+e.logs.String(), value) {
					t.Errorf("%d %s, logs %s", code, raw, e.logs)
				}
			}
		})
	}
}

func TestARefusalIsLeftOutWhenTheSecretsCannotBeRead(t *testing.T) {
	t.Parallel()
	e, f, call := newSandboxAPI(t)
	e.s.Vault.HTTP = outage()
	f.refuse["POST sandboxes"], f.answer = 400, `{"error":{"code":"Unproven"},"errors":{"Unproven":""}}`
	code, raw := call("POST", "/v1/apps/hello/stop", "")
	if code != 502 || !strings.Contains(raw, "400 Bad Request"+leftOut) || strings.Contains(raw+e.logs.String(), "Unproven") {
		t.Errorf("%d %s", code, raw)
	}
}

func TestAnUnreadableGroupIsLoggedWithoutTheTextsOfAzure(t *testing.T) {
	t.Parallel()
	e, f, call := newSandboxAPI(t)
	f.refuse["GET sandboxes"], f.answer = 400, `{"error":{"code":"Bad","message":"beside"}}`
	call("POST", "/v1/apps/hello/exec", `{"command":["id"]}`)
	if logs := e.logs.String(); !strings.Contains(logs, "400 Bad Request, code Bad") || strings.Contains(logs, "beside") {
		t.Errorf("%s", logs)
	}
}

func TestARefusalWithoutNamesReadsAsBefore(t *testing.T) {
	t.Parallel()
	raws := map[string]bool{"deploy, image list": true, "deploy, image build": true, "deploy, remove image": true, "status, image list": true, "destroy, image list": true, "destroy, remove image": true}
	for name := range refusedCommands {
		t.Run(name, func(t *testing.T) {
			refused := refusedCommand(t, name)
			for _, answer := range []string{"plain", `{'errors':{'A`, `{}`, `[]`, `{'title':'plain'}`} {
				answer = strings.ReplaceAll(answer, "'", `"`)
				want := "400 Bad Request" + leftOut
				if raws[name] {
					want = "400 Bad Request: " + strings.ReplaceAll(answer, `"`, `\"`)
				}
				if raw, _ := refused(answer); !strings.Contains(raw, want) {
					t.Errorf("%s lacks %s", raw, want)
				}
			}
		})
	}
}
