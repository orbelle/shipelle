package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/orbelle/shipelle/internal/client"
)

const (
	EnvEnv       = "SHIPELLE_ENV"
	ServerURLEnv = "SHIPELLE_SERVER_URL"
	askTimeout   = 30 * time.Second
	envFlagUsage = "the environment, by name (default: SHIPELLE_ENV, else the default environment; shipelle env list shows them)"
)

var environmentName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

type environment struct {
	name     string
	server   string
	asked    bool
	verified bool
}

func (e environment) hint() string {
	if e.asked {
		return e.name
	}
	return ""
}

type unknownEnvError struct {
	name  string
	known []string
}

func (e *unknownEnvError) Error() string {
	known := "none is recorded yet"
	if len(e.known) > 0 {
		known = "the known ones are " + strings.Join(e.known, ", ")
	}
	return fmt.Sprintf("no environment %q: %s; shipelle env add <shipelle server URL> adds one", e.name, known)
}

type unansweredError struct{ error }

func (e *unansweredError) Unwrap() error { return e.error }

func exitFor(err error) int {
	var unknown *unknownEnvError
	if errors.As(err, &unknown) {
		return 2
	}
	return 1
}

func envFlag(fs *flag.FlagSet) *string {
	name := new(string)
	fs.Func("env", envFlagUsage, func(v string) error {
		if strings.TrimSpace(v) == "" {
			return errors.New("--env names no environment")
		}
		*name = strings.TrimSpace(v)
		return nil
	})
	return name
}

func (d deps) chosenEnv(flagName string) string {
	if flagName != "" {
		return flagName
	}
	return strings.TrimSpace(d.getenvOr()(EnvEnv))
}

func (d deps) serverOverride() string {
	return cleanServer(d.getenvOr()(ServerURLEnv))
}

func (d deps) environment(flagName string) (environment, error) {
	name := d.chosenEnv(flagName)
	e := environment{name: name, asked: name != ""}
	if e.server = d.serverOverride(); e.server != "" {
		return e, nil
	}
	cfg, err := d.readConfig()
	if err != nil {
		return e, err
	}
	if name == "" {
		if len(cfg.envs) == 0 {
			return e, cfg.noServer()
		}
		if e.name = cfg.defaultEnv(); e.name == "" {
			return e, fmt.Errorf("no default environment: give --env (%s), or choose one with shipelle env use <name>", strings.Join(cfg.names(), ", "))
		}
	}
	if e.server = cfg.server(e.name); e.server == "" {
		return e, &unknownEnvError{name: e.name, known: cfg.names()}
	}
	return e, nil
}

func (d deps) httpClient() *http.Client {
	if d.http != nil {
		return d.http
	}
	return http.DefaultClient
}

func (d deps) serverName(server string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), askTimeout)
	defer cancel()
	fail := func(err error) (string, error) {
		return "", fmt.Errorf("asking the shipelle server %s which environment it is: %w", server, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, server+"/healthz", nil)
	if err != nil {
		return fail(err)
	}
	req.Header.Set("Accept", "application/json")
	resp, err := d.httpClient().Do(req)
	if err != nil {
		return fail(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fail(errors.New(resp.Status))
	}
	var h client.Health
	if json.NewDecoder(io.LimitReader(resp.Body, 64*1024)).Decode(&h) != nil || h.Env == "" {
		return fail(errors.New("its /healthz names no environment, so it is not a shipelle server"))
	}
	if !environmentName.MatchString(h.Env) {
		return fail(fmt.Errorf("%q is not an environment name (letters, digits, . _ -, up to 64)", h.Env))
	}
	return h.Env, nil
}

func (d deps) identify(e environment) (environment, error) {
	if e.verified {
		return e, nil
	}
	got, err := d.serverName(e.server)
	if err != nil {
		return e, &unansweredError{err}
	}
	if e.name != "" && got != e.name {
		from := ""
		if d.serverOverride() != "" {
			from = ", from " + ServerURLEnv + ","
		}
		return e, fmt.Errorf("the shipelle server %s%s says it is environment %q, not %q: stopped, and no sign-in or secret was sent", e.server, from, got, e.name)
	}
	e.name, e.verified = got, true
	return e, nil
}

func (d deps) open(e environment) (client.Client, string, error) {
	if d.seen != nil {
		d.seen.setEnv(e.hint())
	}
	ts, err := d.tokenSource(e)
	if err != nil {
		return client.Client{}, "", err
	}
	e, err = d.identify(e)
	if err != nil {
		return client.Client{}, "", err
	}
	return client.Client{URL: e.server, Version: Version, Tokens: ts, HTTP: d.http, Agent: agentOf(d.getenvOr()), EnvName: e.hint()}, e.name, nil
}

func secretsClient(d deps, envName string) (client.Client, string, error) {
	e, err := d.environment(envName)
	if err != nil {
		return client.Client{}, "", err
	}
	return d.open(e)
}

func operateClient(d deps, envName string, stderr io.Writer) (client.Client, string, int) {
	c, label, err := secretsClient(d, envName)
	return c, label, reportOpen(stderr, err)
}

func (d deps) openNamed(e environment, stderr io.Writer) (client.Client, string, int) {
	c, label, err := d.open(e)
	return c, label, reportOpen(stderr, err)
}

func reportOpen(stderr io.Writer, err error) int {
	if err == nil {
		return 0
	}
	fmt.Fprintf(stderr, "shipelle: %v\n", err)
	return exitFor(err)
}

func (d deps) namedEnvironment(flagName string) (environment, error) {
	e, err := d.environment(flagName)
	if err != nil || e.name != "" {
		return e, err
	}
	return d.identify(e)
}

func (d deps) localEnvironment(flagName string, ask bool) (string, error) {
	find := d.environment
	if ask {
		find = d.namedEnvironment
	}
	e, err := find(flagName)
	var unknown *unknownEnvError
	if errors.As(err, &unknown) && len(unknown.known) == 0 {
		return unknown.name, nil
	}
	return e.name, err
}
