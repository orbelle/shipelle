package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/orbelle/shipelle/internal/auth"
	"github.com/orbelle/shipelle/internal/client"
)

func (d deps) credentialsPath() (string, error) {
	dir, err := d.userConfigDir()
	if err != nil {
		return "", fmt.Errorf("keeping shipelle's sign-in: %w", err)
	}
	return filepath.Join(dir, auth.CredentialsFile), nil
}

func (d deps) clerkOverride() auth.Clerk {
	return auth.Clerk{Issuer: strings.TrimSpace(d.getenvOr()("SHIPELLE_CLERK_ISSUER")), ClientID: strings.TrimSpace(d.getenvOr()("SHIPELLE_CLERK_CLIENT_ID")), HTTP: d.http}
}

func (d deps) clerk(server string) (auth.Clerk, error) {
	c := d.clerkOverride()
	if c.Issuer != "" && c.ClientID != "" {
		return c, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), askTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, server+"/v1/auth/config", nil)
	if err != nil {
		return auth.Clerk{}, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set(client.ClientHeader, Version)
	resp, err := d.httpClient().Do(req)
	if err != nil {
		return auth.Clerk{}, fmt.Errorf("asking the shipelle server %s how to sign in: %w", server, err)
	}
	defer resp.Body.Close()
	var cfg struct {
		Issuer   string `json:"issuer"`
		ClientID string `json:"clientId"`
		Error    string `json:"error"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 64*1024)).Decode(&cfg)
	if resp.StatusCode != http.StatusOK {
		return auth.Clerk{}, fmt.Errorf("the shipelle server %s cannot sign anyone in: %s %s", server, resp.Status, cfg.Error)
	}
	if c.Issuer == "" {
		c.Issuer = cfg.Issuer
	}
	if c.ClientID == "" {
		c.ClientID = cfg.ClientID
	}
	if c.Issuer == "" || c.ClientID == "" {
		return auth.Clerk{}, fmt.Errorf("the shipelle server %s names no Clerk issuer or client", server)
	}
	return c, nil
}

func (d deps) tokenSource(e environment) (auth.TokenSource, error) {
	if d.serverTokens != nil {
		return d.serverTokens()
	}
	if t := strings.TrimSpace(d.getenvOr()(APITokenEnv)); t != "" {
		return auth.Static(t), nil
	}
	if t := strings.TrimSpace(d.getenvOr()("SHIPELLE_TOKEN")); t != "" {
		return auth.Static(t), nil
	}
	path, err := d.credentialsPath()
	if err != nil {
		return nil, err
	}
	if _, err := auth.LoadCredentials(path, e.server); err != nil {
		return nil, auth.SignedOut(e.hint(), err)
	}
	return auth.Stored{Path: path, Server: e.server, Env: e.hint(), Clerk: d.clerkOverride(), Now: d.now}, nil
}

func (d deps) revoke(c auth.Credentials) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return d.clerkOverride().For(c).Revoke(ctx, c.RefreshToken)
}

func openBrowser(url string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

func (d deps) signOutEnvironment(flagName string) (environment, error) {
	e, err := d.environment(flagName)
	if e.name == "" && errors.Is(err, ErrNoServer) {
		return e, nil
	}
	if err != nil || e.name == "" {
		return e, err
	}
	checked, err := d.identify(e)
	var unanswered *unansweredError
	if errors.As(err, &unanswered) {
		if cfg, cfgErr := d.readConfig(); cfgErr == nil && cfg.server(e.name) == e.server {
			return e, nil
		}
	}
	return checked, err
}

func (d deps) signInEnvironment(flagName string) (environment, error) {
	e, err := d.environment(flagName)
	if err != nil || e.name == "" {
		return e, err
	}
	return d.identify(e)
}

func login(d deps, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("login", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	envName := envFlag(fs)
	asJSON := fs.Bool("json", false, "print JSON")
	if err := parseFlags(fs, args); err != nil || fs.NArg() != 0 {
		fmt.Fprintln(stderr, "shipelle: usage: shipelle login [--env NAME] [--json]")
		return 2
	}
	e, err := d.signInEnvironment(*envName)
	if err != nil {
		fmt.Fprintf(stderr, "shipelle: %v\n", err)
		return exitFor(err)
	}
	path, err := d.credentialsPath()
	if err != nil {
		fmt.Fprintf(stderr, "shipelle: %v\n", err)
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	w, err := d.clerk(e.server)
	if err != nil {
		fmt.Fprintf(stderr, "shipelle: %v\n", err)
		return 1
	}
	dev, err := w.StartDevice(ctx)
	if err != nil {
		fmt.Fprintf(stderr, "shipelle: %v\n", err)
		return 1
	}
	enc := json.NewEncoder(stdout)
	if *asJSON {
		_ = enc.Encode(map[string]any{"verification_uri_complete": dev.URL(), "user_code": dev.UserCode, "expires_in": dev.ExpiresIn})
	} else {
		fmt.Fprintf(stdout, "To sign in, open %s\nand enter or check the code %s (it expires in %s).\n", dev.URL(), dev.UserCode, time.Duration(dev.ExpiresIn)*time.Second)
		if d.terminal(stdout) {
			opener := d.openBrowser
			if opener == nil {
				opener = openBrowser
			}
			_ = opener(dev.URL())
		}
		fmt.Fprintln(stdout, "Waiting for the sign-in...")
	}
	wait := d.wait
	if wait == nil {
		wait = sleep
	}
	t, err := w.PollDevice(ctx, dev, wait)
	if err != nil {
		fmt.Fprintf(stderr, "shipelle: %v\n", err)
		return 1
	}
	email := t.Email()
	if email == "" {
		email = auth.Account(t.AccessToken)
	}
	now := time.Now
	if d.now != nil {
		now = d.now
	}
	if err := auth.SaveCredentials(path, e.server, auth.Credentials{AccessToken: t.AccessToken, RefreshToken: t.RefreshToken, Email: email, Expires: auth.ExpiresAt(now(), t.ExpiresIn), Issuer: w.Issuer, ClientID: w.ClientID}); err != nil {
		fmt.Fprintf(stderr, "shipelle: saving the sign-in: %v\n", err)
		return 1
	}
	if *asJSON {
		out := map[string]string{"email": email, "credentials": path}
		if e.name != "" {
			out["env"] = e.name
		}
		_ = enc.Encode(out)
		return 0
	}
	in, next := "", "shipelle env"
	if e.name != "" {
		in = " to " + e.name
	}
	if e.asked {
		next += " --env " + e.name
	}
	fmt.Fprintf(stdout, "Signed in%s as %s (kept in %s). Next: %s\n", in, email, path, next)
	return 0
}

func logout(d deps, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("logout", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	envName := envFlag(fs)
	asJSON := fs.Bool("json", false, "print JSON")
	if err := parseFlags(fs, args); err != nil || fs.NArg() != 0 {
		fmt.Fprintln(stderr, "shipelle: usage: shipelle logout [--env NAME] [--json]")
		return 2
	}
	e, err := d.signOutEnvironment(*envName)
	if err != nil {
		fmt.Fprintf(stderr, "shipelle: %v\n", err)
		return exitFor(err)
	}
	path, err := d.credentialsPath()
	if err != nil {
		fmt.Fprintf(stderr, "shipelle: %v\n", err)
		return 1
	}
	gone, err := d.signOut(e.server)
	if err != nil {
		fmt.Fprintf(stderr, "shipelle: %v\n", err)
		return 1
	}
	if *asJSON {
		out := map[string]any{"signedOut": true, "removed": gone.removed, "revoked": gone.revoked, "credentials": path}
		if gone.revokeErr != "" {
			out["revokeError"] = gone.revokeErr
		}
		printJSON(stdout, out)
		return 0
	}
	if gone.revokeErr != "" {
		fmt.Fprintf(stderr, "shipelle: could not revoke the sign-in at Clerk (it ends when it expires): %s\n", gone.revokeErr)
	}
	if gone.removed {
		from := ""
		if e.name != "" {
			from = " of " + e.name
		}
		fmt.Fprintf(stdout, "Signed out%s: removed from %s\n", from, path)
		return 0
	}
	fmt.Fprintln(stdout, "Already signed out")
	return 0
}
