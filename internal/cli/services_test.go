package cli

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/orbelle/shipelle/internal/auth"
	"github.com/orbelle/shipelle/internal/client"
)

const servicesAnswer = `{"env":"dev","services":[
	{"name":"search-api","url":"https://search-api.internal","audience":"api://t/dev-search-api","vars":["SEARCH_API_URL","SEARCH_API_AUDIENCE"],"routes":[{"method":"GET","path":"/search"}],"datasets":[]},
	{"name":"data-api","url":"https://data-api.internal","audience":"api://t/dev-data-api","vars":["DATA_URL","DATA_AUDIENCE"],"routes":[{"method":"GET","path":"/"},{"method":"GET","path":"/whoami"}],"datasets":["users"]}]}`

func TestServicesList(t *testing.T) {
	f := newFakeDBServer(t)
	f.answer = servicesAnswer
	code, out, errOut := runRead(f.deps(), "services", "list")
	if code != 0 {
		t.Fatalf("list: %d %q", code, errOut)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 4 || strings.Join(strings.Fields(lines[0]), " ") != "SERVICE URL VARS DATA SETS ROUTES" || strings.Join(strings.Fields(lines[2]), " ") != "data-api https://data-api.internal DATA_URL,DATA_AUDIENCE users 2" || !strings.Contains(lines[3], "shipelle proxy <service> --as <app>") {
		t.Fatalf("table %q", out)
	}
	if f.calls[0] != "GET /v1/services" {
		t.Fatalf("calls %v", f.calls)
	}
	if code, out, _ := runRead(f.deps(), "services", "list", "--json"); code != 0 || !strings.Contains(out, `"audience": "api://t/dev-search-api"`) {
		t.Fatalf("json: %d %q", code, out)
	}
	f.answer = `{"env":"dev","services":null}`
	if code, out, _ := runRead(f.deps(), "services", "list"); code != 0 || out != "no service is published in env dev yet\n" {
		t.Fatalf("none: %d %q", code, out)
	}
	f.status, f.answer = 404, "404 page not found"
	if code, _, errOut := runRead(f.deps(), "services", "list"); code != 1 || !strings.Contains(errOut, "needs a newer shipelle server release") {
		t.Fatalf("old server: %d %q", code, errOut)
	}
}

func TestServicesDescribe(t *testing.T) {
	f := newFakeDBServer(t)
	f.answer = `{"env":"dev","service":{"name":"data-api","url":"https://data-api.internal","audience":"api://t/dev-data-api","vars":["DATA_URL","DATA_AUDIENCE"],"datasets":["users"],"markdown":"# data-api\n"}}`
	code, out, errOut := runRead(f.deps(), "services", "describe", "data-api")
	if code != 0 || !strings.Contains(out, "url       https://data-api.internal") || !strings.Contains(out, "vars      DATA_URL, DATA_AUDIENCE") || !strings.Contains(out, "data sets users") || !strings.HasSuffix(out, "# data-api\n") {
		t.Fatalf("describe: %d %q %q", code, out, errOut)
	}
	f.answer = `{"env":"dev","service":"data-api","dataset":"users","markdown":"# Data set: users"}`
	if code, out, _ := runRead(f.deps(), "services", "describe", "data-api/users"); code != 0 || out != "# Data set: users\n" {
		t.Fatalf("data set: %d %q", code, out)
	}
	if strings.Join(f.calls, ",") != "GET /v1/services/data-api,GET /v1/services/data-api/users" {
		t.Fatalf("calls %v", f.calls)
	}
	for _, args := range [][]string{{"services"}, {"services", "nope"}, {"services", "describe"}, {"services", "describe", "Bad"}, {"services", "describe", "data-api/Bad"}} {
		if code, _, _ := runRead(f.deps(), args...); code != 2 {
			t.Errorf("%v: %d", args, code)
		}
	}
}

func TestServiceAttachDetach(t *testing.T) {
	f := newFakeDBServer(t)
	f.answer = `{"env":"dev","service":"data-api","dataset":"users","app":"hello","role":"reader","vars":["DATA_URL","DATA_AUDIENCE"],"attached":true,"revision":"hello--s1"}`
	code, out, errOut := runRead(f.deps(), "attach", "data-api/users", "-a", "hello")
	if code != 0 || !strings.Contains(out, "attached data-api/users to app hello in env dev as reader") || !strings.Contains(out, "set DATA_URL, DATA_AUDIENCE; new revision hello--s1") || !strings.Contains(out, "next: shipelle proxy data-api --as hello") {
		t.Fatalf("attach: %d %q %q", code, out, errOut)
	}
	if f.calls[0] != "POST /v1/services/data-api/attach" || f.bodies[0]["app"] != "hello" || f.bodies[0]["dataset"] != "users" || f.bodies[0]["role"] != "reader" {
		t.Fatalf("call %v %v", f.calls, f.bodies)
	}
	f.answer = `{"attached":false,"role":"reader"}`
	if code, out, _ := runRead(f.deps(), "attach", "search-api", "-a", "hello"); code != 0 || !strings.Contains(out, "already attached to search-api") || f.bodies[1]["dataset"] != "" {
		t.Fatalf("again: %d %q %v", code, out, f.bodies)
	}
	f.answer = `{"vars":[],"revision":"hello--s2"}`
	if code, out, _ := runRead(f.deps(), "detach", "search-api", "-a", "hello"); code != 0 || !strings.Contains(out, "its variables for search-api are removed in new revision hello--s2") || f.calls[2] != "POST /v1/services/search-api/detach" {
		t.Fatalf("detach: %d %q %v", code, out, f.calls)
	}
	f.status, f.answer = 409, `{"error":"app shipelle is protected"}`
	if code, _, errOut := runRead(f.deps(), "attach", "data-api/users", "-a", "shipelle"); code != 1 || !strings.Contains(errOut, "protected") {
		t.Fatalf("refused: %d %q", code, errOut)
	}
	for _, args := range [][]string{{"attach", "data-api"}, {"attach", "-a", "hello"}, {"attach", "Bad", "-a", "hello"}, {"attach", "data-api", "-a", "Hello"}, {"attach", "data-api", "-a", "hello", "--role", "writer"}} {
		if code, _, _ := runRead(f.deps(), args...); code != 2 {
			t.Errorf("%v: %d", args, code)
		}
	}
}

type proxySeen struct {
	method, path, query, body string
	header                    http.Header
}

func fakeProxy(t *testing.T) (*httptest.Server, *[]proxySeen, *sync.Mutex) {
	var mu sync.Mutex
	seen := []proxySeen{}
	srv := newNamedHealthServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		seen = append(seen, proxySeen{r.Method, r.URL.EscapedPath(), r.URL.RawQuery, string(b), r.Header.Clone()})
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Not-Passed", "x")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":"app hello is not attached to data set users"}`))
	}))
	t.Cleanup(srv.Close)
	return srv, &seen, &mu
}

func TestProxyHandlerDropsTheAppsAuthorization(t *testing.T) {
	dev, seen, mu := fakeProxy(t)
	c := client.Client{URL: dev.URL, Version: Version, Tokens: auth.Static("developer-sign-in"), HTTP: dev.Client()}
	var log bytes.Buffer
	local := httptest.NewServer(proxyHandler(c, "data-api", "hello", &log))
	defer local.Close()
	req, _ := http.NewRequest("POST", local.URL+"/whoami/a%2Fb?dataset=users", strings.NewReader(`{"x":1}`))
	req.Header.Set("Authorization", "Bearer the-apps-own-az-login-token")
	req.Header.Set("X-Shipelle-Person", "spoofed@example.com")
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 403 || !strings.Contains(string(body), "not attached to data set users") || resp.Header.Get("X-Not-Passed") != "" {
		t.Fatalf("answer: %d %s", resp.StatusCode, body)
	}
	mu.Lock()
	got := (*seen)[0]
	mu.Unlock()
	if got.method != "POST" || got.path != "/v1/proxy/data-api/hello/whoami/a%2Fb" || got.query != "dataset=users" || got.body != `{"x":1}` {
		t.Fatalf("forwarded: %+v", got)
	}
	if got.header.Get("Authorization") != "Bearer developer-sign-in" || got.header.Get("X-Shipelle-Person") != "" || got.header.Get("Content-Type") != "application/json" {
		t.Fatalf("headers: %v", got.header)
	}
	if !strings.Contains(log.String(), "shipelle proxy: POST /whoami/a/b -> 403") {
		t.Fatalf("log %q", log.String())
	}
	dev.Close()
	resp, err = http.Get(local.URL + "/whoami")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 502 {
		t.Fatalf("shipelle server down: %d", resp.StatusCode)
	}
}

func TestServeProxyListensOnLoopback(t *testing.T) {
	dev, seen, mu := fakeProxy(t)
	c := client.Client{URL: dev.URL, Version: Version, Tokens: auth.Static("developer-sign-in"), HTTP: dev.Client()}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	var out, errOut bytes.Buffer
	done := make(chan int)
	go func() {
		done <- serveProxy(ctx, ln, c, client.Service{Name: "data-api", Vars: []string{"DATA_URL", "DATA_AUDIENCE"}}, "hello", "dev", &out, &errOut)
	}()
	resp, err := http.Get("http://" + ln.Addr().String() + "/whoami")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	cancel()
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("exit %d %q", code, errOut.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the proxy did not stop")
	}
	if !strings.Contains(out.String(), "run your app with DATA_URL=http://127.0.0.1:") || !strings.Contains(out.String(), "as app hello") {
		t.Fatalf("out %q", out.String())
	}
	mu.Lock()
	defer mu.Unlock()
	if len(*seen) != 1 {
		t.Fatalf("seen %v", *seen)
	}
}

func TestProxyCmd(t *testing.T) {
	f := newFakeDBServer(t)
	for _, args := range [][]string{{"proxy"}, {"proxy", "data-api"}, {"proxy", "Bad", "--as", "hello"}, {"proxy", "data-api", "--as", "Hello"}, {"proxy", "data-api", "--as", "hello", "--port", "70000"}} {
		if code, _, _ := runRead(f.deps(), args...); code != 2 {
			t.Errorf("%v: %d", args, code)
		}
	}
	f.status, f.answer = 404, `{"error":"no published service ghost in env dev: the published services are data-api"}`
	if code, _, errOut := runRead(f.deps(), "proxy", "ghost", "--as", "hello"); code != 1 || !strings.Contains(errOut, "the published services are data-api") {
		t.Fatalf("unknown service: %d %q", code, errOut)
	}
}
