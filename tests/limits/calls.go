package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/orbelle/shipelle/internal/arm"
	"github.com/orbelle/shipelle/internal/auth"
	"github.com/orbelle/shipelle/internal/client"
)

const (
	appsAPI     = "2025-01-01"
	olderAPI    = "2024-03-01"
	registryAPI = "2023-07-01"
	postgresAPI = "2024-08-01"

	appsPath     = "/providers/Microsoft.App/containerApps/"
	postgresPath = "/providers/Microsoft.DBforPostgreSQL/flexibleServers/"

	limitMark = " is limited to the apps "
	clientTag = "limits-try"
)

type caller struct {
	label  string
	tokens auth.TokenSource
}

type fixedToken string

func (t fixedToken) Token(context.Context) (string, error) { return string(t), nil }

type hiding struct {
	from   auth.TokenSource
	report *report
}

func (h hiding) Token(ctx context.Context) (string, error) {
	token, err := h.from.Token(ctx)
	if err == nil {
		h.report.hide(token)
	}
	return token, err
}

type azToken struct {
	subscription string
	az           func(ctx context.Context, args ...string) (string, error)
	mu           sync.Mutex
	token        string
	until        time.Time
}

func runAz(ctx context.Context, args ...string) (string, error) {
	out, err := exec.CommandContext(ctx, "az", args...).Output()
	if err != nil {
		return "", errors.New("az gives no token: sign in with az login, with an account that may change the resource group of the environment")
	}
	return strings.TrimSpace(string(out)), nil
}

func (a *azToken) Token(ctx context.Context) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.token != "" && time.Now().Before(a.until) {
		return a.token, nil
	}
	token, err := a.az(ctx, "account", "get-access-token", "--subscription", a.subscription, "--resource", "https://management.azure.com/", "--query", "accessToken", "--output", "tsv")
	if err != nil {
		return "", err
	}
	a.token, a.until = token, time.Now().Add(4*time.Minute)
	return token, nil
}

type reply struct {
	status int
	body   map[string]any
	raw    string
	err    error
}

func (r reply) ok() bool { return r.err == nil && r.status/100 == 2 }
func (r reply) limited() bool {
	return r.status == http.StatusForbidden && strings.Contains(r.why(), limitMark)
}

func (r reply) why() string {
	text, _ := r.body["error"].(string)
	return text
}

func (r reply) text(key string) string {
	v, _ := r.body[key].(string)
	return v
}

func (r reply) String() string {
	switch {
	case r.err != nil:
		return "no answer"
	case r.ok() || r.why() == "":
		return strconv.Itoa(r.status)
	case r.limited():
		_, about, _ := strings.Cut(r.why(), limitMark)
		_, about, _ = strings.Cut(about, ", and ")
		return "403, by the limit: " + oneLine(about)
	}
	return fmt.Sprintf("%d %s", r.status, oneLine(r.why()))
}

func oneLine(text string) string {
	text = strings.Join(strings.Fields(text), " ")
	if len(text) > 400 {
		text = text[:400] + "..."
	}
	return text
}

func (t *try) once(ctx context.Context, who caller, method, path string, body any) (reply, time.Duration) {
	token, err := who.tokens.Token(ctx)
	if err != nil {
		return reply{err: err}, 0
	}
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return reply{err: err}, 0
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, t.server+path, rd)
	if err != nil {
		return reply{err: err}, 0
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set(client.ClientHeader, clientTag)
	resp, err := t.http.Do(req)
	if err != nil {
		return reply{err: err}, 0
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	out := reply{status: resp.StatusCode, raw: string(raw), err: err}
	_ = json.Unmarshal(raw, &out.body)
	for _, key := range []string{"token", "password", "value"} {
		t.report.hide(out.text(key))
	}
	secs, _ := strconv.Atoi(resp.Header.Get("Retry-After"))
	return out, time.Duration(secs) * time.Second
}

const busyTries = 12

func (t *try) call(ctx context.Context, who caller, method, path string, body any) reply {
	for tries := 1; ; tries++ {
		out, wait := t.once(ctx, who, method, path, body)
		if wait == 0 || tries == busyTries || out.status != http.StatusConflict && out.status != http.StatusTooManyRequests {
			return out
		}
		if !t.sleep(ctx, min(wait, time.Minute)) {
			return out
		}
	}
}

func (t *try) sleep(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(time.Duration(float64(d) * t.pace)):
		return true
	}
}

func (t *try) until(ctx context.Context, limit, every time.Duration, done func() bool) bool {
	for waited := time.Duration(0); ; waited += every {
		if done() {
			return true
		}
		if waited >= limit || !t.sleep(ctx, every) {
			return false
		}
	}
}

func (t *try) judge(key, what string, v verdict, got string) verdict {
	t.report.say(key, v, what+": "+got)
	return v
}

func tooWeak(r reply) bool {
	return r.err != nil || r.status == http.StatusUnauthorized || r.status == http.StatusTooManyRequests || r.status >= 502
}

func (t *try) refused(ctx context.Context, key, what string, who caller, method, path string, body any, about string) reply {
	r := t.call(ctx, who, method, path, body)
	v := broken
	switch {
	case r.limited() && strings.Contains(r.why(), about):
		v = holds
	case tooWeak(r):
		v = untried
	}
	t.judge(key, who.label+", "+what, v, r.String())
	return r
}

func (t *try) refusedAlike(ctx context.Context, key, what string, who caller, method, path string, body map[string]any, about, outside, missing string) {
	fill := func(name string) (string, map[string]any) {
		filled := map[string]any{}
		for k, v := range body {
			if text, ok := v.(string); ok {
				v = strings.ReplaceAll(text, "{it}", name)
			}
			filled[k] = v
		}
		return strings.ReplaceAll(path, "{it}", name), filled
	}
	p, b := fill(outside)
	first := t.refused(ctx, key, what, who, method, p, b, strings.ReplaceAll(about, "{it}", outside))
	if !first.limited() {
		return
	}
	p, b = fill(missing)
	second := t.call(ctx, who, method, p, b)
	switch {
	case tooWeak(second):
		t.judge(key, who.label+", what does not exist", untried, second.String())
	case second.status != first.status || strings.ReplaceAll(second.why(), missing, outside) != first.why():
		t.judge(key, who.label+", what does not exist gets another answer", broken, second.String())
	}
}

func (t *try) allowed(ctx context.Context, key, what string, who caller, method, path string, body any, check func(reply) string) reply {
	r := t.call(ctx, who, method, path, body)
	v, got := untried, r.String()
	switch {
	case r.limited():
		v = broken
	case r.ok():
		v = holds
		if check != nil {
			if wrong := check(r); wrong != "" {
				v, got = broken, got+", but "+wrong
			}
		}
	}
	t.judge(key, who.label+", "+what, v, got)
	return r
}

func (t *try) ask(ctx context.Context, who caller, app string, q question) (finding, error) {
	c := client.Client{URL: t.server, Version: clientTag, Tokens: who.tokens, HTTP: t.http, EnvName: t.env.Name}
	var err error
	for range busyTries {
		var f finding
		if f, err = t.askOnce(ctx, c, app, q); err == nil {
			return f, nil
		}
		if strings.Contains(err.Error(), limitMark) || strings.Contains(err.Error(), "server refused") || !t.sleep(ctx, 5*time.Second) {
			break
		}
	}
	return finding{}, err
}

func (t *try) askOnce(ctx context.Context, c client.Client, app string, q question) (finding, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	sess, err := c.Exec(ctx, app, client.ExecOptions{Shell: probePath})
	if err != nil {
		return finding{}, err
	}
	defer sess.Conn.CloseNow()
	line, err := json.Marshal(q)
	if err != nil {
		return finding{}, err
	}
	for _, frame := range [][]byte{append([]byte{0, 4}, `{"Width": 1000, "Height": 50}`...), append(append([]byte{0, 0}, line...), '\n')} {
		if err := sess.Conn.Write(ctx, websocket.MessageBinary, frame); err != nil {
			return finding{}, errors.New("the session ended before the question")
		}
	}
	var said []byte
	for {
		_, b, err := sess.Conn.Read(ctx)
		if err != nil {
			return finding{}, errors.New("the session ended without an answer")
		}
		if len(b) < 2 || b[0] != 0 {
			continue
		}
		said = append(said, b[2:]...)
		if f, ok := answered(string(said)); ok {
			return f, nil
		}
	}
}

func answered(said string) (finding, bool) {
	_, after, found := strings.Cut(said, answerMark)
	line, _, whole := strings.Cut(after, "\n")
	var f finding
	return f, found && whole && json.Unmarshal([]byte(strings.TrimSpace(line)), &f) == nil
}

type azureApp struct {
	Tags     map[string]string `json:"tags"`
	Identity struct {
		UserAssigned map[string]struct {
			ClientID string `json:"clientId"`
		} `json:"userAssignedIdentities"`
	} `json:"identity"`
	Properties struct {
		Provisioning   string `json:"provisioningState"`
		LatestRevision string `json:"latestRevisionName"`
		LatestReady    string `json:"latestReadyRevisionName"`
		Verification   string `json:"customDomainVerificationId"`
		Configuration  struct {
			Registries []struct {
				Identity string `json:"identity"`
			} `json:"registries"`
			IdentitySettings []identitySetting `json:"identitySettings"`
			Ingress          struct {
				FQDN string `json:"fqdn"`
			} `json:"ingress"`
		} `json:"configuration"`
		Template struct {
			Containers []struct {
				Image string `json:"image"`
			} `json:"containers"`
		} `json:"template"`
	} `json:"properties"`
}

type identitySetting struct {
	Identity  string `json:"identity"`
	Lifecycle string `json:"lifecycle"`
}

func (a azureApp) pull() (id, clientID string) {
	for _, r := range a.Properties.Configuration.Registries {
		for held, i := range a.Identity.UserAssigned {
			if strings.EqualFold(held, r.Identity) {
				return r.Identity, i.ClientID
			}
		}
	}
	return "", ""
}

func (a azureApp) kept() bool {
	id, _ := a.pull()
	for _, s := range a.Properties.Configuration.IdentitySettings {
		if id != "" && strings.EqualFold(s.Identity, id) && s.Lifecycle == "None" {
			return true
		}
	}
	return false
}

func (t *try) azureApp(ctx context.Context, app string) (azureApp, error) {
	var a azureApp
	return a, t.arm.Get(ctx, appsPath+app, appsAPI, &a)
}

func (t *try) changeApp(ctx context.Context, app, version string, configuration map[string]any) error {
	if !t.mine(app) {
		return errors.New(app + " is not an app of this script")
	}
	o, err := t.arm.Update(ctx, http.MethodPatch, appsPath+app, version, map[string]any{"properties": map[string]any{"configuration": configuration}}, nil, time.Duration(float64(3*time.Second)*t.pace), 60)
	if err != nil {
		return err
	}
	if !o.Succeeded() {
		return errors.New("Azure says " + strings.TrimSpace(o.State+" "+o.Code))
	}
	return nil
}

func armWhy(err error) string {
	var refused *arm.StatusError
	if errors.As(err, &refused) {
		return fmt.Sprintf("Azure: %d %s", refused.Status, refused.Code)
	}
	return "Azure: " + oneLine(err.Error())
}

func escaped(parts ...string) string {
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return "/" + strings.Join(parts, "/")
}
