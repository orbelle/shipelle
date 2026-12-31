package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/orbelle/shipelle/internal/azfake"
	"github.com/orbelle/shipelle/internal/dashpb"
)

const (
	appListPath = azfake.GroupPath + "/providers/Microsoft.App/containerApps"
	raises      = "The operator can raise the limit"
)

func appLimited(l AppLimits) func(*Server) {
	return func(s *Server) { s.AppLimits = l }
}

func sizedTOML(cpu, memory, scale string) string {
	out := "version = 1\nname = \"hello\"\nimage = \"shipelle-hello\"\nport = 8080\nhealth = \"/healthz\"\ningress = \"external\"\n"
	if cpu != "" {
		out += "cpu = " + cpu + "\n"
	}
	if memory != "" {
		out += "memory = \"" + memory + "\"\n"
	}
	if scale != "" {
		out += "[scale]\n" + scale + "\n"
	}
	return out
}

func templateJSON(cpu float64, memory string, min, max int) string {
	return fmt.Sprintf(`"template":{"containers":[{"name":"hello","image":"sharedregistry.azurecr.io/shipelle-hello:v1","resources":{"cpu":%v,"memory":%q}}],"scale":{"minReplicas":%d,"maxReplicas":%d}}`, cpu, memory, min, max)
}

func sizedApp(template string) string {
	return strings.Replace(liveApp("hello--d1", toLatest), `"properties":{`, `"properties":{`+template+`,`, 1)
}

func refusedByLimit(t *testing.T, az *azfake.Server, code int, raw string, wants ...string) {
	t.Helper()
	var res struct{ Error, Code string }
	_ = json.Unmarshal([]byte(raw), &res)
	if code != 409 || res.Code != "over_limit" {
		t.Errorf("not refused by a limit: %d %s", code, raw)
	}
	for _, want := range append(wants, raises, "nothing is changed") {
		if !strings.Contains(res.Error, want) {
			t.Errorf("%q is not in %s", want, res.Error)
		}
	}
	if w := az.Writes(); len(w) != 0 {
		t.Errorf("changed: %+v", w)
	}
}

func TestTheAppLimitsAreReadFromTheSettings(t *testing.T) {
	t.Parallel()
	vars := map[string]string{}
	for _, name := range RequiredSettings() {
		vars[name] = "x"
	}
	get := func(k string) string { return vars[k] }
	if c, err := ConfigFromEnv(get); err != nil || c.AppLimits != (AppLimits{}) {
		t.Fatalf("without the settings: %+v %v", c.AppLimits, err)
	}
	for name, c := range map[string]struct {
		good string
		want AppLimits
		bad  []string
	}{
		"SHIPELLE_SERVER_APP_MAX_COUNT":    {" 20 ", AppLimits{Count: 20}, []string{"0", "-1", "1.5", "many"}},
		"SHIPELLE_SERVER_APP_MAX_CPU":      {"2.5", AppLimits{CPU: 2.5}, []string{"0", "-1", "NaN", "Inf", "4 cores", "4Gi"}},
		"SHIPELLE_SERVER_APP_MAX_MEMORY":   {"8Gi", AppLimits{Memory: 8}, []string{"0Gi", "-1Gi", "8", "8GB", "8192Mi"}},
		"SHIPELLE_SERVER_APP_MAX_REPLICAS": {"3", AppLimits{Replicas: 3}, []string{"0", "-1", "1.5", "many"}},
	} {
		vars[name] = c.good
		if got, err := ConfigFromEnv(get); err != nil || got.AppLimits != c.want {
			t.Errorf("%s=%s alone: %+v %v", name, c.good, got.AppLimits, err)
		}
		for _, v := range c.bad {
			vars[name] = v
			if _, err := ConfigFromEnv(get); err == nil || !strings.Contains(err.Error(), name+"=") || strings.Contains(err.Error(), "\n") {
				t.Errorf("%s=%s: %v", name, v, err)
			}
		}
		delete(vars, name)
	}
}

func TestADeployAboveALimitIsRefused(t *testing.T) {
	t.Parallel()
	big := sizedTOML("2", "4Gi", "min = 1\nmax = 5")
	for name, c := range map[string]struct {
		config string
		limits AppLimits
		wants  []string
	}{
		"cpu":              {big, AppLimits{CPU: 1.5}, []string{"cpu 2 is above SHIPELLE_SERVER_APP_MAX_CPU=1.5"}},
		"memory":           {big, AppLimits{Memory: 3}, []string{"memory 4Gi is above SHIPELLE_SERVER_APP_MAX_MEMORY=3Gi"}},
		"replicas":         {big, AppLimits{Replicas: 4}, []string{"a maximum of 5 replicas is above SHIPELLE_SERVER_APP_MAX_REPLICAS=4"}},
		"all":              {big, AppLimits{CPU: 1, Memory: 1, Replicas: 1}, []string{AppMaxCPUSetting + "=1", AppMaxMemorySetting + "=1Gi", AppMaxReplicasSetting + "=1"}},
		"default cpu":      {sizedTOML("", "1Gi", ""), AppLimits{CPU: 0.25}, []string{"cpu 0.5 is above"}},
		"default memory":   {sizedTOML("2", "", ""), AppLimits{Memory: 3}, []string{"memory 4Gi is above"}},
		"default replicas": {sizedTOML("", "", "min = 3"), AppLimits{Replicas: 2}, []string{"a maximum of 3 replicas is above"}},
	} {
		t.Run(name, func(t *testing.T) {
			e, az := newDeployAPI(t, "shipelle", appLimited(c.limits))
			code, _, raw := deployHello(t, e, deployBody(c.config, "v1"))
			refusedByLimit(t, az, code, raw, append(c.wants, "app hello would be larger", "The app is new and uses nothing yet")...)

			e, az = newDeployAPI(t, "shipelle", appLimited(c.limits))
			az.ARM[appsPath+"hello"] = sizedApp(templateJSON(0.25, "0.5Gi", 0, 1))
			code, _, raw = deployHello(t, e, deployBody(c.config, "v1"))
			refusedByLimit(t, az, code, raw, append(c.wants, "The app has cpu 0.25, memory 0.5Gi and a maximum of 1 replicas now")...)
		})
	}
	for name, c := range map[string]struct {
		config string
		limits AppLimits
	}{
		"no limit":            {big, AppLimits{}},
		"at every limit":      {big, AppLimits{Count: 1, CPU: 2, Memory: 4, Replicas: 5}},
		"no scale, one alone": {sizedTOML("", "", ""), AppLimits{Replicas: 1}},
	} {
		e, az := newDeployAPI(t, "shipelle", appLimited(c.limits))
		az.ARM[appListPath] = `{"value":[]}`
		if code, _, raw := deployHello(t, e, deployBody(c.config, "v1")); code != 200 {
			t.Errorf("%s: %d %s", name, code, raw)
		}
	}
}

func TestAnAppAboveALimitCanBeMadeSmaller(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		config string
		code   int
	}{
		"less cpu, still above":   {sizedTOML("2", "8Gi", "min = 1\nmax = 10"), 200},
		"less replicas":           {sizedTOML("4", "8Gi", "min = 1\nmax = 9"), 200},
		"below the limits":        {sizedTOML("1", "2Gi", "min = 1\nmax = 2"), 200},
		"the same size":           {sizedTOML("4", "8Gi", "min = 1\nmax = 10"), 409},
		"less cpu, more replicas": {sizedTOML("2", "8Gi", "min = 1\nmax = 11"), 409},
	} {
		e, az := newDeployAPI(t, "shipelle", appLimited(AppLimits{CPU: 1, Memory: 2, Replicas: 3}))
		az.ARM[appsPath+"hello"] = sizedApp(templateJSON(4, "8Gi", 1, 10))
		code, _, raw := deployHello(t, e, deployBody(c.config, "v1"))
		if code != c.code {
			t.Errorf("%s: %d %s", name, code, raw)
		}
		if c.code == 409 {
			refusedByLimit(t, az, code, raw)
		}
	}
}

func TestAScaleAboveTheLimitIsRefused(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		has, min, max, code int
	}{
		"above":                    {2, 0, 4, 409},
		"at the limit":             {2, 0, 3, 200},
		"smaller, but still above": {10, 1, 7, 200},
		"fewer kept running":       {10, 0, 10, 200},
		"the same":                 {10, 1, 10, 409},
		"larger still":             {10, 1, 11, 409},
	} {
		e, az := newDeployAPI(t, "shipelle", appLimited(AppLimits{CPU: 1, Replicas: 3}))
		az.ARM[appsPath+"hello"] = sizedApp(templateJSON(2, "4Gi", 1, c.has))
		code, raw := e.call(t, "POST", "/v1/apps/hello/scale", e.is.sign("k1", claims(nil)), fmt.Sprintf(`{"min":%d,"max":%d}`, c.min, c.max))
		if code != c.code {
			t.Errorf("%s: %d %s", name, code, raw)
		}
		if c.code == 409 {
			refusedByLimit(t, az, code, raw, fmt.Sprintf("a maximum of %d replicas is above SHIPELLE_SERVER_APP_MAX_REPLICAS=3", c.max), fmt.Sprintf("a maximum of %d replicas now", c.has))
		}

		s, az, _, _ := dashServer(t)
		s.AppLimits = AppLimits{Replicas: 3}
		az.ARM[appsPath+"hello"] = sizedApp(templateJSON(2, "4Gi", 1, c.has))
		_, err := DashActions{S: s}.Act(context.Background(), &dashpb.Caller{Name: "dev@example.com"}, "hello", "scale", c.min, c.max, "")
		if c.code == 200 && err != nil {
			t.Errorf("%s in the dashboard: %v", name, err)
		}
		if c.code == 409 && (status.Code(err) != codes.FailedPrecondition || !strings.Contains(err.Error(), AppMaxReplicasSetting+"=3") || !strings.Contains(err.Error(), raises) || len(az.Writes()) != 0) {
			t.Errorf("%s in the dashboard: %v, changed %v", name, err, az.Writes())
		}
	}
}

func TestAnAppAboveEveryLimitStopsStartsRestartsAndIsDestroyed(t *testing.T) {
	t.Parallel()
	e, az := newDeployAPI(t, "shipelle", appLimited(AppLimits{Count: 1, CPU: 0.25, Memory: 0.5, Replicas: 1}))
	az.ARM[appsPath+"hello"] = sizedApp(templateJSON(4, "8Gi", 1, 10))
	az.ARM[appsPath+"hello/stop"], az.ARM[appsPath+"hello/start"] = `{}`, `{}`
	az.ARM[appsPath+"hello/revisions"] = `{"value":[]}`
	az.ARM[azfake.GroupPath+"/providers/Microsoft.App/jobs"] = `{"value":[]}`
	tok := e.is.sign("k1", claims(nil))
	for _, verb := range []string{"stop", "start", "restart"} {
		if code, raw := e.call(t, "POST", "/v1/apps/hello/"+verb, tok, ""); code != 200 {
			t.Errorf("%s: %d %s", verb, code, raw)
		}
	}
	code, raw := e.call(t, "DELETE", "/v1/apps/hello", tok, `{"confirm":"hello"}`)
	if _, there := az.ARM[appsPath+"hello"]; there || strings.Contains(raw, "limit") {
		t.Errorf("destroy: %d %s", code, raw)
	}
}

func TestARollbackAboveALimitIsRefused(t *testing.T) {
	t.Parallel()
	larger, large, small := templateJSON(4, "8Gi", 1, 12), templateJSON(4, "8Gi", 1, 10), templateJSON(1, "2Gi", 1, 2)
	for name, c := range map[string]struct {
		serving, failed, good, active string
		code                          int
	}{
		"to a larger one": {small, small, large, "inactive", 409},
		"to a larger one, smaller than the failed one":         {small, larger, large, "inactive", 409},
		"to a larger one that still runs":                      {small, larger, large, "active", 200},
		"to one within the limits":                             {large, large, small, "inactive", 200},
		"to a smaller one, still above it":                     {larger, small, large, "inactive", 200},
		"to a larger one, when the failed one has the traffic": {"", small, large, "inactive", 409},
		"to a smaller one, when it has the traffic":            {"", larger, large, "inactive", 200},
	} {
		good := revR2
		good[3] = c.active
		app := strings.Replace(rollbackAppJSON, `"properties":{`, `"properties":{`+c.failed+`,`, 1)
		serving := revR1
		serving[3] = "active"
		if c.serving == "" {
			app = strings.Replace(app, `"latestReadyRevisionName":"hello--r1"`, `"latestReadyRevisionName":"hello--r3"`, 1)
			serving = revR1
		}
		e, az := rollbackAPI(t, app, revisionsJSON(serving, good, revR3))
		e.s.AppLimits = AppLimits{CPU: 2, Memory: 4, Replicas: 3}
		az.ARM[appsPath+"hello/revisions/hello--r2"] = `{"name":"hello--r2","properties":{` + c.good + `}}`
		if c.serving != "" {
			az.ARM[appsPath+"hello/revisions/hello--r1"] = `{"name":"hello--r1","properties":{` + c.serving + `}}`
		}
		code, raw := e.call(t, "POST", "/v1/apps/hello/rollback", e.is.sign("k1", claims(nil)), `{"failed":"hello--r3"}`)
		if code != c.code {
			t.Errorf("%s: %d %s", name, code, raw)
		}
		if c.code == 409 {
			refusedByLimit(t, az, code, raw, "hello--r2", AppMaxCPUSetting+"=2", AppMaxMemorySetting+"=4Gi", AppMaxReplicasSetting+"=3", "The app has cpu 1, memory 2Gi and a maximum of 2 replicas now")
		}
	}
}

func TestAReleaseAboveALimitIsNotPutBack(t *testing.T) {
	t.Parallel()
	var clock time.Time
	e, az := newReleasesAPI(t, &clock)
	revs := deployTwo(t, e, az, &clock)
	az.ARM[appsPath+"hello"] = strings.Replace(liveApp(revs[1], toLatest), `"properties":{`, `"properties":{`+templateJSON(0.25, "0.5Gi", 0, 1)+`,`, 1)
	e.s.AppLimits = AppLimits{Replicas: 1}
	before := len(az.Writes())
	code, _, raw := putBack(t, e, 1, "")
	if code != 409 || !strings.Contains(raw, "a maximum of 2 replicas is above SHIPELLE_SERVER_APP_MAX_REPLICAS=1") || !strings.Contains(raw, raises) || len(az.Writes()) != before {
		t.Errorf("%d %s, changed %v", code, raw, az.Writes()[before:])
	}
	e.s.AppLimits = AppLimits{Replicas: 2}
	if code, _, raw := putBack(t, e, 1, ""); code != 200 {
		t.Errorf("within the limit: %d %s", code, raw)
	}
}

func stagedRevision(az *azfake.Server, earlier, made string, has, next int) {
	template := func(max int) string { return `"properties":{` + templateJSON(0.25, "0.5Gi", 0, max) }
	az.ARM[appsPath+"hello"] = strings.Replace(liveCanary(made, `{"revisionName":"`+earlier+`","weight":100}`), `"properties":{`, template(next)+`,`, 1)
	az.ARM[appsPath+"hello/revisions/"+earlier] = `{"name":"` + earlier + `",` + template(has) + `}}`
	az.ARM[appsPath+"hello/revisions/"+made] = `{"name":"` + made + `",` + template(next) + `}}`
}

func TestAStagedRevisionAboveALimitThatWasSetLaterGetsNoTraffic(t *testing.T) {
	t.Parallel()
	smaller := strings.Replace(helloTOML, "max = 2", "max = 1", 1)
	if smaller == helloTOML {
		t.Fatal("the smaller deploy/app.toml is the same")
	}
	for name, c := range map[string]struct {
		config           string
		share, has, next int
		code             int
	}{
		"larger":                            {helloTOML, 0, 1, 2, 409},
		"larger, with a smaller app.toml":   {smaller, 0, 1, 2, 409},
		"larger, for a share":               {helloTOML, 10, 1, 2, 409},
		"smaller, still above":              {helloTOML, 0, 3, 2, 200},
		"smaller, still above, for a share": {helloTOML, 10, 3, 2, 200},
		"as large as the one with traffic":  {helloTOML, 0, 2, 2, 200},
		"within, with a larger app.toml":    {helloTOML, 0, 1, 1, 200},
		"within, from one that is above it": {smaller, 0, 5, 1, 200},
	} {
		e, az, earlier, made := startCanary(t)
		e.s.AppLimits = AppLimits{Replicas: 1}
		stagedRevision(az, earlier, made, c.has, c.next)
		before := len(az.Writes())
		code, _, raw := callCanary(t, e, c.config, made, c.share)
		if code != c.code {
			t.Errorf("%s: %d %s", name, code, raw)
		}
		if c.code == 409 && (!strings.Contains(raw, "a maximum of 2 replicas is above "+AppMaxReplicasSetting+"=1") || !strings.Contains(raw, "a maximum of 1 replicas now") || !strings.Contains(raw, raises) || len(az.Writes()) != before) {
			t.Errorf("%s: %s, changed %v", name, raw, az.Writes()[before:])
		}
	}
}

func TestAReleaseThatWasStagedAboveALimitIsNotPutBack(t *testing.T) {
	t.Parallel()
	for has, want := range map[int]int{1: 409, 5: 200} {
		var clock time.Time
		e, az := newReleasesAPI(t, &clock)
		revs := deployTwo(t, e, az, &clock)
		clock = clock.Add(24 * time.Hour)
		code, res, raw := putBack(t, e, 1, "")
		made, _ := res["revision"].(string)
		if code != 200 || made == "" {
			t.Fatalf("%d %s", code, raw)
		}
		stagedRevision(az, revs[1], made, has, 2)
		e.s.AppLimits = AppLimits{Replicas: 1}
		before := len(az.Writes())
		code, _, raw = putBack(t, e, 1, made)
		if code != want || want == 409 && (!strings.Contains(raw, AppMaxReplicasSetting+"=1") || len(az.Writes()) != before) {
			t.Errorf("from a maximum of %d: %d %s", has, code, raw)
		}
	}
}

func TestSmallerIsMeasuredByTheRevisionWithTheTraffic(t *testing.T) {
	t.Parallel()
	for has, want := range map[int]int{1: 409, 9: 200} {
		e, az, earlier, made := startCanary(t)
		e.s.AppLimits = AppLimits{Replicas: 1}
		stagedRevision(az, earlier, made, has, 7)
		before := len(az.Writes())
		code, raw := e.call(t, "POST", "/v1/apps/hello/scale", e.is.sign("k1", claims(nil)), `{"min":0,"max":3}`)
		if code != want || want == 409 && len(az.Writes()) != before {
			t.Errorf("scale from a maximum of %d: %d %s", has, code, raw)
		}
		stagedRevision(az, earlier, made, has, 7)
		before = len(az.Writes())
		code, _, raw = deployHello(t, e, deployBody(helloTOML, "v1"))
		if has == 1 && (code != 409 || len(az.Writes()) != before) || has == 9 && code == 409 {
			t.Errorf("deploy from a maximum of %d: %d %s", has, code, raw)
		}
	}
}

const countedApps = `{"value":[
	{"name":"shipelle","tags":{"ManagedBy":"shipelle"}},
	{"name":"platform","tags":{"ManagedBy":"terraform"}},
	{"name":"foreign"},
	{"name":"web","tags":{"ManagedBy":"shipelle"},"properties":{"runningStatus":"Stopped"}},
	{"name":"api","tags":{"ManagedBy":"shipelle","Protected":"true"}}]}`

func TestOneAppMoreThanTheLimitIsRefused(t *testing.T) {
	t.Parallel()
	small := sizedTOML("", "", "")
	e, az := newDeployAPI(t, "shipelle", appLimited(AppLimits{Count: 2}))
	az.ARM[appListPath] = countedApps
	az.ARM[azfake.GroupPath+"/providers/Microsoft.App/jobs"] = `{"value":[{"name":"web-nightly","tags":{"ManagedBy":"shipelle","App":"web"}}]}`
	code, _, raw := deployHello(t, e, deployBody(small, "v1"))
	refusedByLimit(t, az, code, raw, "SHIPELLE_SERVER_APP_MAX_COUNT=2, and env dev has 2 container apps that shipelle made")

	az.ARM[appsPath+"hello"] = sizedApp(templateJSON(0.5, "1Gi", 0, 1))
	if code, _, raw := deployHello(t, e, deployBody(small, "v1")); code != 200 {
		t.Errorf("an app that is there: %d %s", code, raw)
	}

	e, az = newDeployAPI(t, "shipelle", appLimited(AppLimits{Count: 3}))
	az.ARM[appListPath] = countedApps
	if code, _, raw := deployHello(t, e, deployBody(small, "v1")); code != 200 {
		t.Errorf("the last place: %d %s", code, raw)
	}

	e, az = newDeployAPI(t, "shipelle", appLimited(AppLimits{Count: 3}))
	az.Fail["GET "+appListPath] = 403
	if code, _, raw := deployHello(t, e, deployBody(small, "v1")); code != 502 || !strings.Contains(raw, AppMaxCountSetting+"=3") || !strings.Contains(raw, "could not be counted") || len(az.Writes()) != 0 {
		t.Errorf("not counted: %d %s", code, raw)
	}
}

func TestASandboxTakesNoPlaceOfAContainerApp(t *testing.T) {
	t.Parallel()
	e, _, _ := newSandboxDeployAPI(t, appLimited(AppLimits{Count: 1, CPU: 0.25, Memory: 0.5, Replicas: 1}))
	if code, _, raw := deployHello(t, e, deployBody(sandboxTOML, "v1")); code != 200 {
		t.Errorf("%d %s", code, raw)
	}
}

type heldPut struct {
	http.RoundTripper
	arrived chan struct{}
	goOn    chan struct{}
}

func (h heldPut) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, appsPath) {
		h.arrived <- struct{}{}
		<-h.goOn
	}
	return h.RoundTripper.RoundTrip(r)
}

func TestOfTwoNewContainerAppsAtOnceOnlyOneGetsTheLastPlace(t *testing.T) {
	t.Parallel()
	held := heldPut{arrived: make(chan struct{}, 2), goOn: make(chan struct{})}
	e, az := newDeployAPI(t, "shipelle", appLimited(AppLimits{Count: 3}), func(s *Server) {
		held.RoundTripper = s.ARM.HTTP.Transport
		if held.RoundTripper == nil {
			held.RoundTripper = http.DefaultTransport
		}
		s.ARM.HTTP = &http.Client{Transport: held}
	})
	az.ARM[appListPath] = countedApps
	tok := e.is.sign("k1", claims(nil))
	small := sizedTOML("", "", "")
	var wg sync.WaitGroup
	first := 0
	wg.Go(func() { first, _ = e.call(t, "POST", "/v1/apps/hello/deploy", tok, deployBody(small, "v1")) })
	<-held.arrived
	second := strings.Replace(small, `"hello"`, `"second"`, 1)
	code, raw := e.call(t, "POST", "/v1/apps/second/deploy", tok, deployBody(second, "v1"))
	refusedWhileMaking := code == 409 && strings.Contains(raw, AppMaxCountSetting+"=3, and env dev has 3")
	close(held.goOn)
	wg.Wait()
	if first != 200 || !refusedWhileMaking {
		t.Errorf("first %d, second %d %s", first, code, raw)
	}
	if code, raw := e.call(t, "POST", "/v1/apps/second/deploy", tok, deployBody(second, "v1")); code != 200 {
		t.Errorf("a place that is not taken in Azure stays taken: %d %s", code, raw)
	}
}

func TestEnvShowsTheAppLimitsThatAreSet(t *testing.T) {
	t.Parallel()
	for want, limits := range map[string]AppLimits{
		`"appLimits":{"count":20,"cpu":2,"memory":"4Gi","replicas":5}`: {Count: 20, CPU: 2, Memory: 4, Replicas: 5},
		`"appLimits":{"memory":"1.5Gi"}`:                               {Memory: 1.5},
	} {
		e, az := newReadAPIWith(t, appLimited(limits))
		az.ARM[azfake.GroupPath] = `{"location":"westeurope","tags":{"Environment":"dev"}}`
		if code, raw := e.call(t, "GET", "/v1/env", reader(e), ""); code != 200 || !strings.Contains(raw, want) {
			t.Errorf("%d %s", code, raw)
		}
	}
}

func TestSettingsDocSaysWhatTheAppLimitsLimit(t *testing.T) {
	t.Parallel()
	_, section, _ := strings.Cut(settingsDoc(t), "\n### Limits on container apps\n")
	section, _, _ = strings.Cut(section, "\n### ")
	for _, want := range []string{
		AppMaxCountSetting, AppMaxCPUSetting, AppMaxMemorySetting, AppMaxReplicasSetting, "`shipelle env`", "sandboxes and the jobs of schedules are not counted", "keeps running", "refused with 409",
	} {
		if !strings.Contains(section, want) {
			t.Errorf("%s does not say %q", SettingsDoc, want)
		}
	}
}
