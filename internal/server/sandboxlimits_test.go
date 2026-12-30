package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

func limited(l SandboxLimits) func(*Server) {
	return func(s *Server) { s.SandboxLimits = l }
}

func TestOneSandboxMoreThanTheLimitIsRefused(t *testing.T) {
	t.Parallel()
	foreign := func(state string) func(*fakeSandboxGroup) {
		return func(f *fakeSandboxGroup) {
			f.items["sandboxes/foreign"] = map[string]any{"id": "foreign", "state": state, "labels": map[string]any{"name": "hello"}}
		}
	}
	other := func(state string) func(*fakeSandboxGroup) {
		return func(f *fakeSandboxGroup) {
			f.add("sandboxes", "other-box", "other", "other--d0", "x")
			f.items["sandboxes/other-box"]["state"] = state
		}
	}
	for name, add := range map[string]func(*fakeSandboxGroup){
		"running":             other("Running"),
		"stopped":             other("Stopped"),
		"suspended":           other("Suspended"),
		"not of shipelle":     foreign("Running"),
		"not of it, and idle": foreign("Suspended"),
	} {
		t.Run(name, func(t *testing.T) {
			e, _, f := newSandboxDeployAPI(t, limited(SandboxLimits{Count: 2}))
			f.add("sandboxes", "third-box", "third", "third--d0", "y")
			if code, _, raw := deployHello(t, e, deployBody(sandboxTOML, "v1")); code != 200 {
				t.Fatalf("below the limit: %d %s", code, raw)
			}
			e, _, f = newSandboxDeployAPI(t, limited(SandboxLimits{Count: 2}))
			f.add("sandboxes", "third-box", "third", "third--d0", "y")
			add(f)
			code, _, raw := deployHello(t, e, deployBody(sandboxTOML, "v1"))
			if code != 409 || !strings.Contains(raw, "SHIPELLE_SERVER_SANDBOX_MAX_COUNT=2, and group workers has 2") {
				t.Errorf("%d %s", code, raw)
			}
			if w := f.writes(); len(w) != 0 {
				t.Errorf("changed: %v", w)
			}
		})
	}
}

func TestAnAppIsDeployedAgainWhenTheNumberIsReached(t *testing.T) {
	t.Parallel()
	e, _, f := newSandboxDeployAPI(t, limited(SandboxLimits{Count: 1}))
	f.add("diskimages", "old-image", "hello", "hello--d0", "")
	f.add("sandboxes", "old-box", "hello", "hello--d0", "old-image")
	if code, _, raw := deployHello(t, e, deployBody(sandboxTOML, "v1")); code != 200 {
		t.Fatalf("%d %s", code, raw)
	}
	if got := f.left(); got != "diskimages/diskimages-new1 sandboxes/sandboxes-new2" {
		t.Errorf("left: %s", got)
	}
	code, raw := e.call(t, "POST", "/v1/apps/second/deploy", e.is.sign("k1", claims(nil)), deployBody(secondTOML, "v1"))
	if code != 409 || !strings.Contains(raw, "SHIPELLE_SERVER_SANDBOX_MAX_COUNT=1, and group workers has 1") {
		t.Errorf("another app: %d %s", code, raw)
	}
}

const secondTOML = "version = 1\ntype = \"sandbox\"\nname = \"second\"\nimage = \"shipelle-hello\"\n"

func TestASandboxLargerThanTheLimitIsRefused(t *testing.T) {
	t.Parallel()
	size := func(line string) string {
		return strings.Replace(strings.Replace(sandboxTOML, "cpu = 8\n", line, 1), "memory = \"16Gi\"\n", "", 1)
	}
	for name, c := range map[string]struct {
		config string
		limits SandboxLimits
		wants  []string
	}{
		"cpu":            {sandboxTOML, SandboxLimits{CPU: 7.5}, []string{"cpu 8 is above SHIPELLE_SERVER_SANDBOX_MAX_CPU=7.5"}},
		"memory":         {sandboxTOML, SandboxLimits{Memory: 15.5}, []string{"memory 16Gi is above SHIPELLE_SERVER_SANDBOX_MAX_MEMORY=15.5Gi"}},
		"both":           {sandboxTOML, SandboxLimits{CPU: 4, Memory: 8}, []string{"MAX_CPU=4", "MAX_MEMORY=8Gi"}},
		"default cpu":    {size(""), SandboxLimits{CPU: 0.25}, []string{"cpu 0.5 is above SHIPELLE_SERVER_SANDBOX_MAX_CPU=0.25"}},
		"default memory": {size("cpu = 2\n"), SandboxLimits{Memory: 3}, []string{"memory 4Gi is above SHIPELLE_SERVER_SANDBOX_MAX_MEMORY=3Gi"}},
		"at the limits":  {sandboxTOML, SandboxLimits{CPU: 8, Memory: 16}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			e, _, f := newSandboxDeployAPI(t, limited(c.limits))
			code, _, raw := deployHello(t, e, deployBody(c.config, "v1"))
			if c.wants == nil {
				if code != 200 {
					t.Errorf("%d %s", code, raw)
				}
				return
			}
			for _, want := range c.wants {
				if code != 409 || !strings.Contains(raw, want) {
					t.Errorf("%d %s, want %s", code, raw, want)
				}
			}
			if w := f.writes(); len(w) != 0 {
				t.Errorf("changed: %v", w)
			}
		})
	}
}

func TestALaterCallCannotAskForALargerSandbox(t *testing.T) {
	t.Parallel()
	e, _, f := newSandboxDeployAPI(t, limited(SandboxLimits{CPU: 8}))
	f.image, e.s.waits.sandboxStep = []string{"Building"}, shortStep
	_, first, _ := deployHello(t, e, stepBody(sandboxTOML, "", 600))
	eventually(t, "the disk image is made", func() bool { return f.left() == "diskimages/diskimages-new1" })
	code, _, raw := deployHello(t, e, stepBody(strings.Replace(sandboxTOML, "cpu = 8", "cpu = 9", 1), first["revision"].(string), 600))
	if code != 409 || !strings.Contains(raw, SandboxMaxCPUSetting) || f.left() != "" {
		t.Errorf("%d %s, left %s", code, raw, f.left())
	}
}

func TestOfTwoNewAppsAtOnceOnlyOneGetsTheLastPlace(t *testing.T) {
	t.Parallel()
	e, _, f := newSandboxDeployAPI(t, limited(SandboxLimits{Count: 1}))
	f.image, e.s.waits.sandboxStep = []string{"Building"}, shortStep
	tok := e.is.sign("k1", claims(nil))
	configs := map[string]string{"hello": sandboxTOML, "second": secondTOML}
	revisions := map[string]string{}
	for app, config := range configs {
		code, raw := e.call(t, "POST", "/v1/apps/"+app+"/deploy", tok, stepBody(config, "", 600))
		var res struct{ Revision, State string }
		_ = json.Unmarshal([]byte(raw), &res)
		if code != 200 || res.State != "building" {
			t.Fatalf("%s: %d %s", app, code, raw)
		}
		revisions[app] = res.Revision
	}
	e.s.waits.sandboxStep = time.Minute
	f.mu.Lock()
	f.image = []string{"Building", "Building", "Building", "Building", "Ready"}
	f.mu.Unlock()
	codes, answers := map[int]int{}, ""
	var mu sync.Mutex
	var wg sync.WaitGroup
	for app, config := range configs {
		wg.Go(func() {
			code, raw := e.call(t, "POST", "/v1/apps/"+app+"/deploy", tok, stepBody(config, revisions[app], 600))
			mu.Lock()
			defer mu.Unlock()
			codes[code]++
			answers += raw
		})
	}
	wg.Wait()
	if codes[200] != 1 || codes[409] != 1 || !strings.Contains(answers, "SHIPELLE_SERVER_SANDBOX_MAX_COUNT=1, and group workers has 1") {
		t.Errorf("%v %s", codes, answers)
	}
	left := strings.Fields(f.left())
	if len(left) != 2 || !strings.HasPrefix(left[0], "diskimages/") || !strings.HasPrefix(left[1], "sandboxes/") || len(f.bodies["sandboxes"]) != 1 {
		t.Errorf("left: %v after %v", left, f.writes())
	}
}

type onImageRead struct {
	http.RoundTripper
	do func()
}

func (o onImageRead) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method == "GET" && strings.Contains(r.URL.Path, "/diskimages/") {
		o.do()
	}
	return o.RoundTripper.RoundTrip(r)
}

func whileTheImageIsBuilt(do func()) func(*Server) {
	return func(s *Server) {
		s.Sandboxes.HTTP = &http.Client{Transport: onImageRead{s.Sandboxes.HTTP.Transport, do}}
	}
}

func TestThePlaceThatWasTakenDuringTheBuildIsNotUsedTwice(t *testing.T) {
	t.Parallel()
	var e *apiEnv
	var f *fakeSandboxGroup
	e, _, f = newSandboxDeployAPI(t, limited(SandboxLimits{Count: 1}), whileTheImageIsBuilt(func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.add("sandboxes", "other-box", "other", "other--d0", "x")
	}))
	code, _, raw := deployHello(t, e, deployBody(sandboxTOML, "v1"))
	if code != 409 || !strings.Contains(raw, SandboxMaxCountSetting+"=1") || !strings.Contains(raw, "is removed") || f.left() != "sandboxes/other-box" {
		t.Errorf("%d %s, left %s", code, raw, f.left())
	}
}

func TestWithALimitNoSandboxIsMadeWhileTheGroupCannotBeRead(t *testing.T) {
	t.Parallel()
	e, _, f := newSandboxDeployAPI(t, limited(SandboxLimits{Count: 5}))
	f.refuse["GET sandboxes"] = 500
	if code, _, raw := deployHello(t, e, deployBody(sandboxTOML, "v1")); code != 502 || !strings.Contains(raw, "reading the sandboxes") || !strings.Contains(raw, "500 Internal Server Error") || len(f.writes()) != 0 {
		t.Errorf("before the build: %d %s, changed %v", code, raw, f.writes())
	}

	e, _, f = newSandboxDeployAPI(t, limited(SandboxLimits{Count: 5}), whileTheImageIsBuilt(func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.refuse["GET sandboxes"] = 500
	}))
	code, _, raw := deployHello(t, e, deployBody(sandboxTOML, "v1"))
	if code != 502 || !strings.Contains(raw, SandboxMaxCountSetting+"=5 limits the sandboxes in group workers, and they could not be counted") || !strings.Contains(raw, "500 Internal Server Error") {
		t.Errorf("after the build: %d %s", code, raw)
	}
	if len(f.bodies["sandboxes"]) != 0 || f.left() != "" {
		t.Errorf("left: %s after %v", f.left(), f.writes())
	}
}

func TestTheSandboxLimitsAreReadFromTheSettings(t *testing.T) {
	t.Parallel()
	vars := map[string]string{}
	for _, name := range RequiredSettings() {
		vars[name] = "x"
	}
	get := func(k string) string { return vars[k] }
	if c, err := ConfigFromEnv(get); err != nil || c.SandboxLimits != (SandboxLimits{}) {
		t.Fatalf("without the settings: %+v %v", c.SandboxLimits, err)
	}
	vars[SandboxMaxCountSetting], vars[SandboxMaxCPUSetting], vars[SandboxMaxMemorySetting] = " 3 ", "2.5", "8Gi"
	if c, err := ConfigFromEnv(get); err != nil || c.SandboxLimits != (SandboxLimits{Count: 3, CPU: 2.5, Memory: 8}) {
		t.Fatalf("with the settings: %+v %v", c.SandboxLimits, err)
	}
	for name, values := range map[string][]string{
		SandboxMaxCountSetting:  {"0", "-1", "1.5", "many", "99999999999999999999"},
		SandboxMaxCPUSetting:    {"0", "-1", "NaN", "Inf", "4 cores", "4Gi"},
		SandboxMaxMemorySetting: {"0Gi", "-1Gi", "8", "8GB", "8192Mi", "NaNGi"},
	} {
		good := vars[name]
		for _, v := range values {
			vars[name] = v
			if _, err := ConfigFromEnv(get); err == nil || !strings.Contains(err.Error(), name) {
				t.Errorf("%s=%s: %v", name, v, err)
			}
		}
		vars[name] = good
	}
}

func TestSettingsDocSaysWhatTheSandboxLimitsLimit(t *testing.T) {
	t.Parallel()
	_, section, _ := strings.Cut(settingsDoc(t), "\n### Limits on sandboxes\n")
	section, _, _ = strings.Cut(section, "\n### ")
	for _, want := range []string{
		SandboxMaxCountSetting, SandboxMaxCPUSetting, SandboxMaxMemorySetting, "stopped or suspended", "one that shipelle did not make", "Both run for a short time",
		"They hold only for what shipelle deploys, and not for a sandbox that is made in Azure directly", "They are not a limit on money",
	} {
		if !strings.Contains(section, want) {
			t.Errorf("%s lacks %q", SettingsDoc, want)
		}
	}
}
