package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"

	"github.com/orbelle/shipelle/internal/auth"
	"github.com/orbelle/shipelle/internal/secretname"
)

var ErrNotFound = errors.New("not found")

const ClientHeader = "X-Shipelle-Client"

type Client struct {
	URL     string
	Version string
	Tokens  auth.TokenSource
	HTTP    *http.Client
	Agent   string
	EnvName string
}

func (c Client) signed(h http.Header, tok string) http.Header {
	h.Set("Authorization", "Bearer "+tok)
	h.Set(ClientHeader, c.Version)
	return h
}

func (c Client) do(ctx context.Context, method, path string, body any) (*http.Response, error) {
	tok, err := c.Tokens.Token(ctx)
	if err != nil {
		return nil, err
	}
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.URL+path, rd)
	if err != nil {
		return nil, err
	}
	c.signed(req.Header, tok)
	if c.Agent != "" {
		req.Header.Set("X-Shipelle-Agent", c.Agent)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	hc := c.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("shipelle server: %w", err)
	}
	return resp, nil
}

type RetryError struct {
	Status     int
	RetryAfter time.Duration
	Message    string
	Code       string
}

const ExecTokenCode = "exec_token"

func (e *RetryError) Error() string {
	return "shipelle server: " + e.Message
}

func (e *RetryError) Throttled() bool {
	return e.Status == http.StatusTooManyRequests
}

func retryError(resp *http.Response) *RetryError {
	if resp.StatusCode != http.StatusTooManyRequests && resp.StatusCode != http.StatusConflict {
		return nil
	}
	secs, err := strconv.Atoi(strings.TrimSpace(resp.Header.Get("Retry-After")))
	if err != nil || secs <= 0 {
		return nil
	}
	var e struct {
		Error string `json:"error"`
		Code  string `json:"code"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&e)
	if e.Error == "" {
		e.Error = resp.Status
	}
	return &RetryError{Status: resp.StatusCode, RetryAfter: time.Duration(secs) * time.Second, Message: e.Error, Code: e.Code}
}

type SandboxError struct {
	Message string
}

func (e *SandboxError) Error() string {
	return "shipelle server: " + e.Message
}

func (c Client) serverError(resp *http.Response) error {
	var e struct {
		Error string `json:"error"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&e)
	if resp.Header.Get("X-Shipelle-Sandbox") != "" {
		return &SandboxError{Message: e.Error}
	}
	switch resp.StatusCode {
	case http.StatusUnauthorized:
		return auth.SignedOut(c.EnvName, fmt.Errorf("%w (shipelle server: %s)", auth.ErrSignedOut, e.Error))
	case http.StatusForbidden:
		return fmt.Errorf("shipelle server refused: %s", e.Error)
	case http.StatusNotFound:
		return ErrNotFound
	}
	if e.Error == "" {
		e.Error = resp.Status
	}
	return fmt.Errorf("shipelle server: %s", e.Error)
}

func checkScope(app string) error {
	if app == "" {
		return nil
	}
	return secretname.CheckApp(app)
}

func path(app string, name ...string) string {
	p := "/v1/secrets"
	if app != "" {
		p = "/v1/apps/" + url.PathEscape(app) + "/secrets"
	}
	for _, n := range name {
		p += "/" + url.PathEscape(n)
	}
	return p
}

func (c Client) List(ctx context.Context, app string) ([]string, error) {
	if err := secretname.CheckApp(app); err != nil {
		return nil, err
	}
	resp, err := c.do(ctx, http.MethodGet, path(app), nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, c.serverError(resp)
	}
	var out struct {
		Names []string `json:"names"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	if out.Names == nil {
		out.Names = []string{}
	}
	return out.Names, nil
}

type Secret struct {
	Name         string `json:"name"`
	Env          string `json:"env,omitempty"`
	Digest       string `json:"digest"`
	Source       string `json:"source,omitempty"`
	OperatorOnly string `json:"operator_only,omitempty"`
}

func (c Client) Secrets(ctx context.Context, app string) ([]Secret, error) {
	if err := checkScope(app); err != nil {
		return nil, err
	}
	resp, err := c.do(ctx, http.MethodGet, path(app), nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, c.serverError(resp)
	}
	var out struct {
		Names   []string `json:"names"`
		Secrets []Secret `json:"secrets"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	if out.Secrets == nil {
		out.Secrets = []Secret{}
		for _, n := range out.Names {
			out.Secrets = append(out.Secrets, Secret{Name: n})
		}
	}
	return out.Secrets, nil
}

type SecretsDeployResult struct {
	Env      string   `json:"env"`
	App      string   `json:"app"`
	Names    []string `json:"names"`
	Secrets  []string `json:"secrets"`
	Vars     []string `json:"vars"`
	Revision string   `json:"revision"`
	State    string   `json:"state"`
}

func (c Client) DeploySecrets(ctx context.Context, app string) (SecretsDeployResult, error) {
	var out SecretsDeployResult
	if err := secretname.CheckApp(app); err != nil {
		return out, err
	}
	resp, err := c.do(ctx, http.MethodPost, path(app, "deploy"), nil)
	if err != nil {
		return out, err
	}
	defer resp.Body.Close()
	if err := c.conflictOr(resp); err != nil {
		return out, err
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64*1024)).Decode(&out); err != nil {
		return out, fmt.Errorf("shipelle server: unreadable response")
	}
	return out, nil
}

type GlobalDeployApp struct {
	App      string `json:"app"`
	Revision string `json:"revision,omitempty"`
	Error    string `json:"error,omitempty"`
}

type DomainsSyncApp struct {
	App      string `json:"app"`
	State    string `json:"state"`
	Host     string `json:"host,omitempty"`
	Reason   string `json:"reason,omitempty"`
	Error    string `json:"error,omitempty"`
	Callback string `json:"callback,omitempty"`
}

type DomainsSyncResult struct {
	Env           string           `json:"env"`
	Domain        string           `json:"domain"`
	CertificateID string           `json:"certificateId"`
	Apps          []DomainsSyncApp `json:"apps"`
	Failed        int              `json:"failed"`
}

func (c Client) SyncDomains(ctx context.Context) (DomainsSyncResult, error) {
	var out DomainsSyncResult
	err := c.call(ctx, http.MethodPost, "/v1/domains/sync", nil, &out)
	return out, err
}

type CertRecord struct {
	Type  string `json:"type"`
	Name  string `json:"name"`
	Value string `json:"value"`
}

type CertResult struct {
	Env      string       `json:"env"`
	App      string       `json:"app"`
	Domain   string       `json:"domain"`
	State    string       `json:"state"`
	Reason   string       `json:"reason,omitempty"`
	Records  []CertRecord `json:"records,omitempty"`
	Callback string       `json:"callback,omitempty"`
}

func (c Client) AddCert(ctx context.Context, app, domain string) (CertResult, error) {
	return c.cert(ctx, http.MethodPost, app, domain)
}

func (c Client) RemoveCert(ctx context.Context, app, domain string) (CertResult, error) {
	return c.cert(ctx, http.MethodDelete, app, domain)
}

func (c Client) cert(ctx context.Context, method, app, domain string) (CertResult, error) {
	var out CertResult
	p, err := appPath(app, "certs/"+url.PathEscape(domain))
	if err != nil {
		return out, err
	}
	err = c.call(ctx, method, p, nil, &out)
	return out, err
}

type GlobalDeployResult struct {
	Env    string            `json:"env"`
	Apps   []GlobalDeployApp `json:"apps"`
	Failed int               `json:"failed"`
}

func (c Client) DeployGlobalSecrets(ctx context.Context) (GlobalDeployResult, error) {
	var out GlobalDeployResult
	err := c.call(ctx, http.MethodPost, path("", "deploy"), nil, &out)
	return out, err
}

func (c Client) Set(ctx context.Context, app, name, value string) error {
	if err := checkScope(app); err != nil {
		return err
	}
	if err := secretname.CheckSecret(name); err != nil {
		return err
	}
	resp, err := c.do(ctx, http.MethodPut, path(app, name), map[string]string{"value": value})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		return c.serverError(resp)
	}
	return nil
}

func (c Client) Unset(ctx context.Context, app, name string) error {
	if err := checkScope(app); err != nil {
		return err
	}
	if err := secretname.CheckSecret(name); err != nil {
		return err
	}
	resp, err := c.do(ctx, http.MethodDelete, path(app, name), nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		return c.serverError(resp)
	}
	return nil
}

func (c Client) Get(ctx context.Context, app, name string) (string, error) {
	if err := checkScope(app); err != nil {
		return "", err
	}
	if err := secretname.CheckSecret(name); err != nil {
		return "", err
	}
	resp, err := c.do(ctx, http.MethodGet, path(app, name), nil)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", c.serverError(resp)
	}
	var out struct {
		Value string `json:"value"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64*1024)).Decode(&out); err != nil {
		return "", fmt.Errorf("shipelle server: unreadable response")
	}
	return out.Value, nil
}

type SyncResult struct {
	Env         string   `json:"env"`
	App         string   `json:"app"`
	Names       []string `json:"names"`
	Secrets     []string `json:"secrets"`
	Mount       string   `json:"mount,omitempty"`
	NewRevision bool     `json:"newRevision"`
	Restarted   []string `json:"restarted"`
	State       string   `json:"state"`
}

type MissingSecretsError struct {
	Message string
	Missing []string
}

func (e *MissingSecretsError) Error() string {
	return e.Message + ": missing " + strings.Join(e.Missing, ", ")
}

func (c Client) Sync(ctx context.Context, app string, names []string) (SyncResult, error) {
	var out SyncResult
	if err := secretname.CheckApp(app); err != nil {
		return out, err
	}
	for _, n := range names {
		if err := secretname.CheckSecret(n); err != nil {
			return out, fmt.Errorf("%s: %w", n, err)
		}
	}
	if names == nil {
		names = []string{}
	}
	resp, err := c.do(ctx, http.MethodPost, path(app, "sync"), map[string][]string{"names": names})
	if err != nil {
		return out, err
	}
	defer resp.Body.Close()
	if err := c.conflictOr(resp); err != nil {
		return out, err
	}
	return out, json.NewDecoder(io.LimitReader(resp.Body, 64*1024)).Decode(&out)
}

func (c Client) conflictOr(resp *http.Response) error {
	if resp.StatusCode == http.StatusConflict && resp.Header.Get("X-Shipelle-Sandbox") == "" {
		var e struct {
			Error   string   `json:"error"`
			Missing []string `json:"missing"`
			Code    string   `json:"code"`
			Before  string   `json:"before"`
			Digest  string   `json:"digest"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 16*1024)).Decode(&e)
		if len(e.Missing) > 0 {
			return &MissingSecretsError{Message: e.Error, Missing: e.Missing}
		}
		if e.Code == "guarded" {
			return &GuardedError{Message: e.Error, Before: e.Before, Digest: e.Digest}
		}
		if e.Error == "" {
			e.Error = resp.Status
		}
		return fmt.Errorf("shipelle server: %s", e.Error)
	}
	if resp.StatusCode != http.StatusOK {
		return c.serverError(resp)
	}
	return nil
}

type DeployResult struct {
	Env      string   `json:"env"`
	App      string   `json:"app"`
	Image    string   `json:"image"`
	Revision string   `json:"revision"`
	Previous string   `json:"previous"`
	Created  bool     `json:"created"`
	Secrets  []string `json:"secrets"`
	State    string   `json:"state"`
	Sandbox  string   `json:"sandbox"`
	Group    string   `json:"group"`
	Problem  string   `json:"problem"`

	Request *DeployRequest `json:"request"`
}

const (
	DeployBuilding = "building"
	DeployStaged   = "staged"
)

var ErrNothingHealthy = errors.New("no earlier revision is healthy")

type RollbackResult struct {
	App         string `json:"app"`
	Failed      string `json:"failed"`
	Serving     string `json:"serving"`
	Activated   bool   `json:"activated"`
	Deactivated bool   `json:"deactivated"`
	Newer       string `json:"newer"`
	NewerShare  int    `json:"newerShare"`
}

func (c Client) Rollback(ctx context.Context, app, failed string) (RollbackResult, error) {
	var out RollbackResult
	p, err := appPath(app, "rollback")
	if err != nil {
		return out, err
	}
	resp, err := c.do(ctx, http.MethodPost, p, map[string]string{"failed": failed})
	if err != nil {
		return out, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusConflict {
		var refused struct {
			Error string `json:"error"`
			Code  string `json:"code"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&refused)
		if refused.Code == "over_limit" {
			return out, fmt.Errorf("shipelle server: %s", refused.Error)
		}
		return out, ErrNothingHealthy
	}
	if resp.StatusCode != http.StatusOK {
		return out, c.serverError(resp)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64*1024)).Decode(&out); err != nil || out.Serving == "" {
		return out, fmt.Errorf("shipelle server: unreadable response")
	}
	return out, nil
}

func (c Client) Deploy(ctx context.Context, app, config, tag string) (DeployResult, error) {
	return c.DeployFrom(ctx, app, config, tag, "")
}

func (c Client) DeployFrom(ctx context.Context, app, config, tag, source string) (DeployResult, error) {
	body := map[string]any{"config": config, "tag": tag}
	if source != "" {
		body["source"] = source
	}
	return c.deploy(ctx, app, "deploy", body)
}

func (c Client) DeployProved(ctx context.Context, app, config, tag, source, proof string) (DeployResult, error) {
	return c.deploy(ctx, app, "deploy", map[string]any{"config": config, "tag": tag, "source": source, "proof": proof})
}

func (c Client) DeploySandbox(ctx context.Context, app, config, tag, source, revision string, left time.Duration) (DeployResult, error) {
	return c.deploy(ctx, app, "deploy", map[string]any{"config": config, "tag": tag, "source": source, "revision": revision, "timeoutSeconds": int(math.Ceil(left.Seconds()))})
}

func (c Client) DeployCanary(ctx context.Context, app, config, tag, source, revision string, share int) (DeployResult, error) {
	return c.deploy(ctx, app, "canary", map[string]any{"config": config, "tag": tag, "source": source, "revision": revision, "share": share})
}

func (c Client) deploy(ctx context.Context, app, action string, body map[string]any) (DeployResult, error) {
	var out DeployResult
	p, err := appPath(app, action)
	if err != nil {
		return out, err
	}
	resp, err := c.do(ctx, http.MethodPost, p, body)
	if err != nil {
		return out, err
	}
	defer resp.Body.Close()
	if err := c.conflictOr(resp); err != nil {
		return out, err
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64*1024)).Decode(&out); err != nil {
		return out, fmt.Errorf("shipelle server: unreadable response")
	}
	return out, nil
}

func (c Client) call(ctx context.Context, method, p string, body, out any) error {
	resp, err := c.do(ctx, method, p, body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return c.serverError(resp)
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 64*1024)).Decode(out)
}

func appPath(app string, action string) (string, error) {
	if err := secretname.CheckApp(app); err != nil {
		return "", err
	}
	p := "/v1/apps/" + url.PathEscape(app)
	if action != "" {
		p += "/" + action
	}
	return p, nil
}

type Result map[string]any

func (c Client) Scale(ctx context.Context, app string, min, max int) (Result, error) {
	p, err := appPath(app, "scale")
	if err != nil {
		return nil, err
	}
	var out Result
	return out, c.call(ctx, http.MethodPost, p, map[string]int{"min": min, "max": max}, &out)
}

func (c Client) Action(ctx context.Context, app, action string) (Result, error) {
	switch action {
	case "restart", "stop", "start":
	default:
		return nil, fmt.Errorf("unknown action %q", action)
	}
	p, err := appPath(app, action)
	if err != nil {
		return nil, err
	}
	var out Result
	return out, c.call(ctx, http.MethodPost, p, nil, &out)
}

func (c Client) Destroy(ctx context.Context, app, confirm string) (Result, error) {
	p, err := appPath(app, "")
	if err != nil {
		return nil, err
	}
	var out Result
	return out, c.call(ctx, http.MethodDelete, p, map[string]string{"confirm": confirm}, &out)
}

type ExecOptions struct {
	Replica   string
	Container string
	Shell     string
}

type ExecSession struct {
	Conn      *websocket.Conn
	Revision  string
	Replica   string
	Container string
}

func (c Client) Exec(ctx context.Context, app string, o ExecOptions) (*ExecSession, error) {
	p, err := appPath(app, "exec")
	if err != nil {
		return nil, err
	}
	tok, err := c.Tokens.Token(ctx)
	if err != nil {
		return nil, err
	}
	q := url.Values{}
	for k, v := range map[string]string{"replica": o.Replica, "container": o.Container, "command": o.Shell} {
		if v != "" {
			q.Set(k, v)
		}
	}
	target := c.URL + p
	if len(q) > 0 {
		target += "?" + q.Encode()
	}
	conn, resp, err := websocket.Dial(ctx, target, &websocket.DialOptions{
		HTTPClient: c.HTTP,
		HTTPHeader: c.signed(http.Header{}, tok),
	})
	if err != nil {
		if resp != nil && resp.StatusCode != http.StatusSwitchingProtocols && resp.StatusCode != 0 {
			if resp.Body == nil {
				resp.Body = http.NoBody
			}
			if r := retryError(resp); r != nil {
				return nil, r
			}
			return nil, c.serverError(resp)
		}
		return nil, fmt.Errorf("shipelle server: %w", err)
	}
	conn.SetReadLimit(1 << 20)
	return &ExecSession{Conn: conn, Revision: resp.Header.Get("X-Shipelle-Revision"), Replica: resp.Header.Get("X-Shipelle-Replica"), Container: resp.Header.Get("X-Shipelle-Container")}, nil
}

type SandboxRun struct {
	Sandbox  string `json:"sandbox"`
	Revision string `json:"revision"`
	ExitCode int    `json:"exitCode"`
	Stdout   string `json:"stdout"`
	Stderr   string `json:"stderr"`
}

func (c Client) RunInSandbox(ctx context.Context, app string, command []string) (SandboxRun, error) {
	var out SandboxRun
	p, err := appPath(app, "exec")
	if err != nil {
		return out, err
	}
	resp, err := c.do(ctx, http.MethodPost, p, map[string]any{"command": command})
	if err != nil {
		return out, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return out, c.serverError(resp)
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return out, fmt.Errorf("shipelle server: the answer broke off, so the command's exit code is unknown: %w", err)
	}
	return out, nil
}

type TestStart struct {
	Test      string    `json:"test"`
	Job       string    `json:"job"`
	Execution string    `json:"execution"`
	Started   time.Time `json:"started"`
}

type TestRun struct {
	Test      string   `json:"test"`
	Job       string   `json:"job"`
	Execution string   `json:"execution"`
	Status    string   `json:"status"`
	Lines     []string `json:"lines"`
	Verdict   string   `json:"verdict"`
	Reason    string   `json:"reason"`
}

const testNotConfiguredCode = "test_not_configured"

type TestNotConfiguredError struct {
	Message string
}

func (e *TestNotConfiguredError) Error() string {
	return e.Message
}

func (c Client) StartTest(ctx context.Context, test string) (TestStart, error) {
	var out TestStart
	resp, err := c.do(ctx, http.MethodPost, "/v1/tests/"+url.PathEscape(test)+"/start", nil)
	if err != nil {
		return out, err
	}
	defer resp.Body.Close()
	body := io.LimitReader(resp.Body, 64*1024)
	if resp.StatusCode == http.StatusOK {
		return out, json.NewDecoder(body).Decode(&out)
	}
	raw, err := io.ReadAll(body)
	if err != nil {
		return out, err
	}
	var e struct {
		Error string `json:"error"`
		Code  string `json:"code"`
	}
	if json.Unmarshal(raw, &e) == nil && e.Code == testNotConfiguredCode {
		return out, &TestNotConfiguredError{Message: e.Error}
	}
	resp.Body = io.NopCloser(bytes.NewReader(raw))
	return out, c.serverError(resp)
}

func (c Client) TestRun(ctx context.Context, test, execution string) (TestRun, error) {
	var out TestRun
	return out, c.call(ctx, http.MethodGet, "/v1/tests/"+url.PathEscape(test)+"/runs/"+url.PathEscape(execution), nil, &out)
}

type Health struct {
	Status  string `json:"status"`
	Env     string `json:"env"`
	Version string `json:"version"`
}

func (c Client) Health(ctx context.Context) (Health, error) {
	var h Health
	return h, c.call(ctx, http.MethodGet, "/healthz", nil, &h)
}

func (c Client) CheckLogin(ctx context.Context) (Result, error) {
	var out Result
	return out, c.call(ctx, http.MethodPost, "/v1/checks/login", nil, &out)
}

func (c Client) Release(ctx context.Context, tag string) (Result, error) {
	var out Result
	return out, c.call(ctx, http.MethodPost, "/v1/release", map[string]string{"tag": tag}, &out)
}

type App struct {
	Name        string            `json:"name"`
	Image       string            `json:"image"`
	Tag         string            `json:"tag,omitempty"`
	Digest      string            `json:"digest,omitempty"`
	Revision    string            `json:"revision"`
	Health      string            `json:"health"`
	Replicas    int               `json:"replicas"`
	URL         string            `json:"url"`
	URLs        []string          `json:"urls"`
	Access      string            `json:"access"`
	Status      string            `json:"status"`
	Protected   bool              `json:"protected"`
	ProtectedBy string            `json:"protectedBy,omitempty"`
	Tags        map[string]string `json:"tags,omitempty"`

	Provisioning string `json:"provisioning,omitempty"`
}

type Revision struct {
	Name     string    `json:"name"`
	Active   bool      `json:"active"`
	Traffic  int       `json:"traffic"`
	Health   string    `json:"health"`
	State    string    `json:"state"`
	Replicas int       `json:"replicas"`
	Created  time.Time `json:"created"`
}

type Port struct {
	Port    int    `json:"port"`
	Address string `json:"address"`
}

type Status struct {
	Name        string            `json:"name"`
	Image       string            `json:"image"`
	Tag         string            `json:"tag,omitempty"`
	Digest      string            `json:"digest,omitempty"`
	URL         string            `json:"url"`
	URLs        []string          `json:"urls"`
	Access      string            `json:"access"`
	Identity    string            `json:"identity,omitempty"`
	Identities  []string          `json:"identities,omitempty"`
	Protected   bool              `json:"protected"`
	ProtectedBy string            `json:"protectedBy,omitempty"`
	Tags        map[string]string `json:"tags,omitempty"`
	LastDeploy  time.Time         `json:"lastDeploy"`
	Revisions   []Revision        `json:"revisions"`
	Ports       []Port            `json:"ports,omitempty"`
	Concurrency int               `json:"concurrency,omitempty"`

	Provisioning Provisioning `json:"provisioning"`

	Type     string   `json:"type,omitempty"`
	Revision string   `json:"revision,omitempty"`
	Sandbox  *Sandbox `json:"sandbox,omitempty"`
}

type Provisioning struct {
	State string    `json:"state"`
	Since time.Time `json:"since"`
	Stuck bool      `json:"stuck"`
	Note  string    `json:"note,omitempty"`
}

type Line struct {
	Time     time.Time `json:"time"`
	Revision string    `json:"revision"`
	Stream   string    `json:"stream"`
	Line     string    `json:"line"`
}

type Database struct {
	Server    string `json:"server"`
	Name      string `json:"name"`
	Charset   string `json:"charset"`
	Collation string `json:"collation"`
}

type Env struct {
	Account       string `json:"account"`
	Env           string `json:"env"`
	Subscription  string `json:"subscription"`
	ResourceGroup string `json:"resourceGroup"`
	Location      string `json:"location"`
	Registry      string `json:"registry,omitempty"`

	Apps []string `json:"apps,omitempty"`

	AppLimits *AppLimits `json:"appLimits,omitempty"`
}

type AppLimits struct {
	Count    int     `json:"count,omitempty"`
	CPU      float64 `json:"cpu,omitempty"`
	Memory   string  `json:"memory,omitempty"`
	Replicas int     `json:"replicas,omitempty"`
}

func (c Client) read(ctx context.Context, p string, out any) error {
	resp, err := c.do(ctx, http.MethodGet, p, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return c.serverError(resp)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(out); err != nil {
		return fmt.Errorf("shipelle server: unreadable response")
	}
	return nil
}

func (c Client) Env(ctx context.Context) (Env, error) {
	var out Env
	return out, c.read(ctx, "/v1/env", &out)
}

type Sandbox struct {
	ID      string            `json:"id"`
	Group   string            `json:"group"`
	Region  string            `json:"region"`
	Labels  map[string]string `json:"labels,omitempty"`
	CPU     string            `json:"cpu,omitempty"`
	Memory  string            `json:"memory,omitempty"`
	Disk    string            `json:"disk,omitempty"`
	State   string            `json:"state,omitempty"`
	Created time.Time         `json:"created,omitzero"`
}

type ListedSandbox struct {
	Name     string `json:"name,omitempty"`
	Image    string `json:"image,omitempty"`
	Tag      string `json:"tag,omitempty"`
	Digest   string `json:"digest,omitempty"`
	Revision string `json:"revision,omitempty"`
	Sandbox
}

type UnreadSandboxGroup struct {
	Group string `json:"group"`
	Error string `json:"error"`
}

type AppList struct {
	Apps                []App                `json:"apps"`
	Sandboxes           []ListedSandbox      `json:"sandboxes"`
	UnreadSandboxGroups []UnreadSandboxGroup `json:"unreadSandboxGroups"`
}

func (c Client) Apps(ctx context.Context) (AppList, error) {
	var out AppList
	if err := c.read(ctx, "/v1/apps", &out); err != nil {
		return AppList{}, err
	}
	if out.Apps == nil {
		out.Apps = []App{}
	}
	return out, nil
}

func (c Client) Status(ctx context.Context, app string) (Status, error) {
	p, err := appPath(app, "")
	if err != nil {
		return Status{}, err
	}
	var out struct {
		App Status `json:"app"`
	}
	return out.App, c.read(ctx, p, &out)
}

func (c Client) Logs(ctx context.Context, app string, after time.Time, limit int) ([]Line, error) {
	p, err := appPath(app, "logs")
	if err != nil {
		return nil, err
	}
	q := url.Values{"after": {after.UTC().Format(time.RFC3339Nano)}, "limit": {strconv.Itoa(limit)}}
	var out struct {
		Lines []Line `json:"lines"`
	}
	if err := c.read(ctx, p+"?"+q.Encode(), &out); err != nil {
		return nil, err
	}
	return out.Lines, nil
}

func (c Client) Databases(ctx context.Context) (int, []Database, error) {
	var out struct {
		Servers   int        `json:"servers"`
		Databases []Database `json:"databases"`
	}
	if err := c.read(ctx, "/v1/databases", &out); err != nil {
		return 0, nil, err
	}
	if out.Databases == nil {
		out.Databases = []Database{}
	}
	return out.Servers, out.Databases, nil
}

type RegistryToken struct {
	Env          string   `json:"env"`
	Registry     string   `json:"registry"`
	Username     string   `json:"username"`
	Password     string   `json:"password"`
	Expires      string   `json:"expires"`
	Repositories string   `json:"repositories"`
	ReadOnly     []string `json:"readOnly"`
	LeftOut      []struct {
		App    string `json:"app"`
		Reason string `json:"reason"`
	} `json:"leftOut"`
}

func (c Client) RegistryToken(ctx context.Context) (RegistryToken, error) {
	return c.RegistryTokenFor(ctx, "")
}

func (c Client) RegistryTokenFor(ctx context.Context, app string) (RegistryToken, error) {
	var out RegistryToken
	p := "/v1/registry/token"
	if app != "" {
		if err := secretname.CheckApp(app); err != nil {
			return out, err
		}
		p += "?app=" + url.QueryEscape(app)
	}
	resp, err := c.do(ctx, http.MethodPost, p, nil)
	if err != nil {
		return out, err
	}
	defer resp.Body.Close()
	if err := c.conflictOr(resp); err != nil {
		return out, err
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64*1024)).Decode(&out); err != nil || out.Password == "" || out.Registry == "" {
		return RegistryToken{}, fmt.Errorf("shipelle server: unreadable registry token")
	}
	return out, nil
}

type AppCreated struct {
	Env        string `json:"env"`
	App        string `json:"app"`
	Registry   string `json:"registry"`
	Repository string `json:"repository"`
	Deployed   bool   `json:"deployed"`
}

func (c Client) CreateApp(ctx context.Context, app string) (AppCreated, error) {
	var out AppCreated
	p, err := appPath(app, "create")
	if err != nil {
		return out, err
	}
	resp, err := c.do(ctx, http.MethodPost, p, nil)
	if err != nil {
		return out, err
	}
	defer resp.Body.Close()
	if err := c.conflictOr(resp); err != nil {
		return out, err
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64*1024)).Decode(&out); err != nil {
		return out, fmt.Errorf("shipelle server: unreadable response")
	}
	return out, nil
}

type DatabaseResult map[string]any

func dbPath(db, action string) string {
	p := "/v1/databases/" + url.PathEscape(db)
	if action != "" {
		p += "/" + action
	}
	return p
}

func (c Client) dbCall(ctx context.Context, p string, body any) (DatabaseResult, error) {
	resp, err := c.do(ctx, http.MethodPost, p, body)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		var e struct {
			Error string `json:"error"`
		}
		if json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&e) == nil && e.Error != "" {
			return nil, fmt.Errorf("shipelle server: %s", e.Error)
		}
		return nil, ErrNotFound
	}
	if err := c.conflictOr(resp); err != nil {
		return nil, err
	}
	var out DatabaseResult
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64*1024)).Decode(&out); err != nil {
		return nil, fmt.Errorf("shipelle server: unreadable response")
	}
	return out, nil
}

func (c Client) CreateDatabase(ctx context.Context, db string) (DatabaseResult, error) {
	return c.dbCall(ctx, dbPath(db, ""), nil)
}

func (c Client) AttachDatabase(ctx context.Context, db, app, role string) (DatabaseResult, error) {
	if err := secretname.CheckApp(app); err != nil {
		return nil, err
	}
	return c.dbCall(ctx, dbPath(db, "attach"), map[string]string{"app": app, "role": role})
}

func (c Client) DetachDatabase(ctx context.Context, db, app string) (DatabaseResult, error) {
	if err := secretname.CheckApp(app); err != nil {
		return nil, err
	}
	return c.dbCall(ctx, dbPath(db, "detach"), map[string]string{"app": app})
}

type DatabaseUser struct {
	Name     string `json:"name"`
	Role     string `json:"role"`
	Kind     string `json:"kind"`
	Attached bool   `json:"attached"`
}

func (c Client) dbDo(ctx context.Context, method, p string, body, out any) error {
	resp, err := c.do(ctx, method, p, body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed {
		var e struct {
			Error string `json:"error"`
		}
		if json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&e) == nil && e.Error != "" {
			return fmt.Errorf("shipelle server: %s", e.Error)
		}
		return ErrNotFound
	}
	if err := c.conflictOr(resp); err != nil {
		return err
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 256*1024)).Decode(out); err != nil {
		return fmt.Errorf("shipelle server: unreadable response")
	}
	return nil
}

func (c Client) DatabaseUsers(ctx context.Context, db string) ([]DatabaseUser, error) {
	var out struct {
		Users []DatabaseUser `json:"users"`
	}
	if err := c.dbDo(ctx, http.MethodGet, dbPath(db, "users"), nil, &out); err != nil {
		return nil, err
	}
	if out.Users == nil {
		out.Users = []DatabaseUser{}
	}
	return out.Users, nil
}

type DatabaseBackup struct {
	Name      string    `json:"name"`
	Type      string    `json:"type"`
	Completed time.Time `json:"completed"`
}

type DatabaseBackups struct {
	Env      string           `json:"env"`
	Database string           `json:"database"`
	Server   string           `json:"server"`
	Earliest time.Time        `json:"earliest,omitzero"`
	Latest   time.Time        `json:"latest,omitzero"`
	Backups  []DatabaseBackup `json:"backups"`
}

func (c Client) DatabaseBackups(ctx context.Context, db string) (DatabaseBackups, error) {
	var out DatabaseBackups
	if err := c.dbDo(ctx, http.MethodGet, dbPath(db, "backups"), nil, &out); err != nil {
		return out, err
	}
	if out.Backups == nil {
		out.Backups = []DatabaseBackup{}
	}
	return out, nil
}

func (c Client) AddDatabaseUser(ctx context.Context, db, who, role string) (DatabaseResult, error) {
	var out DatabaseResult
	return out, c.dbDo(ctx, http.MethodPost, dbPath(db, "users"), map[string]string{"who": who, "role": role}, &out)
}

func (c Client) SetDatabaseUserRole(ctx context.Context, db, who, role string) (DatabaseResult, error) {
	var out DatabaseResult
	return out, c.dbDo(ctx, http.MethodPut, dbPath(db, "users/"+url.PathEscape(who)), map[string]string{"role": role}, &out)
}

func (c Client) RemoveDatabaseUser(ctx context.Context, db, who string) (DatabaseResult, error) {
	var out DatabaseResult
	return out, c.dbDo(ctx, http.MethodDelete, dbPath(db, "users/"+url.PathEscape(who)), nil, &out)
}

type DatabaseConnection struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

type DatabaseDeletion struct {
	Env         string               `json:"env"`
	Database    string               `json:"database"`
	Server      string               `json:"server"`
	Deleted     bool                 `json:"deleted"`
	Users       []DatabaseUser       `json:"users"`
	Connections []DatabaseConnection `json:"connections"`
	RolesLeft   string               `json:"rolesLeft,omitempty"`
}

func (c Client) DatabaseDeletion(ctx context.Context, db string) (DatabaseDeletion, error) {
	var out DatabaseDeletion
	return out, c.dbDo(ctx, http.MethodGet, dbPath(db, "deletion"), nil, &out)
}

func (c Client) DeleteDatabase(ctx context.Context, db, confirm string) (DatabaseDeletion, error) {
	var out DatabaseDeletion
	return out, c.dbDo(ctx, http.MethodDelete, dbPath(db, ""), map[string]string{"confirm": confirm}, &out)
}

type Volume struct {
	Name       string `json:"name"`
	SizeGB     int    `json:"sizeGB"`
	Share      string `json:"share"`
	Registered bool   `json:"registered"`
	MountedAt  string `json:"mountedAt,omitempty"`
}

func (c Client) Volumes(ctx context.Context, app string) ([]Volume, error) {
	p, err := appPath(app, "volumes")
	if err != nil {
		return nil, err
	}
	var out struct {
		Volumes []Volume `json:"volumes"`
	}
	if err := c.read(ctx, p, &out); err != nil {
		return nil, err
	}
	if out.Volumes == nil {
		out.Volumes = []Volume{}
	}
	return out.Volumes, nil
}

func (c Client) CreateVolume(ctx context.Context, app, name string, sizeGB int) (Result, error) {
	p, err := appPath(app, "volumes")
	if err != nil {
		return nil, err
	}
	var out Result
	return out, c.call(ctx, http.MethodPost, p, map[string]any{"name": name, "sizeGB": sizeGB}, &out)
}

func (c Client) DestroyVolume(ctx context.Context, app, name, confirm string) (Result, error) {
	p, err := appPath(app, "volumes/"+url.PathEscape(name))
	if err != nil {
		return nil, err
	}
	var out Result
	return out, c.call(ctx, http.MethodDelete, p, map[string]string{"confirm": confirm}, &out)
}
