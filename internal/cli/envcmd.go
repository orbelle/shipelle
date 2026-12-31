package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/orbelle/shipelle/internal/auth"
)

var envUsage = map[string]string{
	"":       "shipelle env [--env NAME] [--json]   the environment's scope, who is signed in and the limits on container apps",
	"add":    "shipelle env add <server URL> [--json]   asks the server its name and records it; the first one added becomes the default",
	"list":   "shipelle env list [--json]   the environments this machine knows, their servers, the default and your sign-ins",
	"use":    "shipelle env use <name> [--json]   makes it the default",
	"remove": "shipelle env remove <name|server URL> [--json]   forgets it and signs you out of it",
}

var envSubs = []string{"add", "list", "remove", "use"}

func envUsageError(stderr io.Writer, sub string) int {
	fmt.Fprintln(stderr, "shipelle: usage: "+envUsage[sub])
	if sub == "" {
		for _, s := range envSubs {
			fmt.Fprintln(stderr, "  "+envUsage[s])
		}
	}
	return 2
}

type envEntry struct {
	Name     string `json:"name"`
	Server   string `json:"server"`
	Default  bool   `json:"default"`
	SignedIn bool   `json:"signedIn"`
	Account  string `json:"account,omitempty"`
}

func envCmd(d deps, args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 {
		switch args[0] {
		case "add", "list", "use", "remove":
			return manageEnv(d, args[0], args[1:], stdout, stderr)
		}
	}
	return showEnv(d, args, stdout, stderr)
}

func manageEnv(d deps, sub string, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("env "+sub, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs, asJSON, err := jsonFlags(fs, args)
	want := 1
	if sub == "list" {
		want = 0
	}
	if err != nil || fs.NArg() != want {
		return envUsageError(stderr, sub)
	}
	var out any
	var text string
	switch sub {
	case "add":
		out, text, err = addEnv(d, fs.Arg(0))
	case "use":
		out, text, err = useEnv(d, fs.Arg(0))
	case "remove":
		out, text, err = removeEnv(d, fs.Arg(0), stderr)
	default:
		out, text, err = listEnvs(d, stderr)
	}
	if err != nil {
		fmt.Fprintf(stderr, "shipelle: %v\n", err)
		return exitFor(err)
	}
	if *asJSON {
		printJSON(stdout, out)
		return 0
	}
	fmt.Fprint(stdout, text)
	return 0
}

func addEnv(d deps, address string) (any, string, error) {
	server, err := checkServer(address)
	if err != nil {
		return nil, "", err
	}
	name, err := d.serverName(server)
	if err != nil {
		return nil, "", err
	}
	added, isDefault := false, false
	err = d.changeConfig(func(c *configDoc) (bool, error) {
		added = false
		for _, n := range c.names() {
			at := c.server(n)
			switch {
			case n == name && at == server:
				isDefault = c.defaultEnv() == name
				return false, nil
			case n == name:
				return false, fmt.Errorf("environment %s is already recorded at %s: shipelle env remove %s first, then add %s", name, at, name, server)
			case at == server:
				return false, fmt.Errorf("the shipelle server %s is recorded as %s but now says it is %s: shipelle env remove %s first, then add it again", server, n, name, n)
			}
		}
		c.put(name, server)
		added, isDefault = true, c.defaultEnv() == name
		return true, nil
	})
	if err != nil {
		return nil, "", err
	}
	text := fmt.Sprintf("environment %s is already recorded (%s)", name, server)
	if added {
		text = fmt.Sprintf("added environment %s (%s)", name, server)
	}
	next := "shipelle login --env " + name
	if isDefault {
		text += ", the default"
		next = "shipelle login"
	}
	return map[string]any{"name": name, "server": server, "default": isDefault, "added": added}, text + "\nnext: " + next + "\n", nil
}

func useEnv(d deps, name string) (any, string, error) {
	changed := false
	server := ""
	err := d.changeConfig(func(c *configDoc) (bool, error) {
		changed = false
		if server = c.server(name); server == "" {
			return false, &unknownEnvError{name: name, known: c.names()}
		}
		if c.defaultEnv() == name {
			return false, nil
		}
		c.setDefault(name)
		changed = true
		return true, nil
	})
	if err != nil {
		return nil, "", err
	}
	text := fmt.Sprintf("%s is already the default environment (%s)\n", name, server)
	if changed {
		text = fmt.Sprintf("%s is now the default environment (%s)\n", name, server)
	}
	return map[string]any{"name": name, "server": server, "default": true, "changed": changed}, text, nil
}

func removeEnv(d deps, ref string, stderr io.Writer) (any, string, error) {
	name, server, wasDefault, left := "", "", false, []string{}
	var gone signedOut
	err := d.changeConfig(func(c *configDoc) (bool, error) {
		name, server = "", ""
		address := cleanServer(ref)
		for _, n := range c.names() {
			if n == ref || c.server(n) == address {
				name, server, wasDefault = n, c.server(n), c.defaultEnv() == n
			}
		}
		if server == "" {
			return false, &unknownEnvError{name: ref, known: c.names()}
		}
		out, err := d.signOut(server)
		if err != nil {
			return false, err
		}
		if !gone.removed {
			gone = out
		}
		c.remove(name)
		left = c.names()
		return true, nil
	})
	if err != nil {
		return nil, "", err
	}
	if gone.revokeErr != "" {
		fmt.Fprintf(stderr, "shipelle: could not revoke the sign-in at Clerk (it ends when it expires): %s\n", gone.revokeErr)
	}
	text := "removed environment " + name
	if gone.removed {
		text += " and its sign-in"
	}
	text += "\n"
	if wasDefault && len(left) > 0 {
		text += "there is no default environment now: shipelle env use <name> (" + strings.Join(left, ", ") + ")\n"
	}
	return map[string]any{"name": name, "server": server, "removed": true, "signedOut": gone.removed, "wasDefault": wasDefault}, text, nil
}

func listEnvs(d deps, stderr io.Writer) (any, string, error) {
	c, err := d.readConfig()
	if err != nil {
		return nil, "", err
	}
	path, err := d.credentialsPath()
	if err != nil {
		return nil, "", err
	}
	entries := []envEntry{}
	def := c.defaultEnv()
	for _, n := range c.names() {
		entries = append(entries, envEntry{Name: n, Server: c.server(n), Default: n == def})
	}
	for i := range entries {
		if cred, err := auth.LoadCredentials(path, entries[i].Server); err == nil {
			entries[i].SignedIn, entries[i].Account = true, cred.Email
		}
	}
	if v := d.serverOverride(); v != "" {
		fmt.Fprintf(stderr, "shipelle: %s is set, so commands use %s and not this list\n", ServerURLEnv, v)
	}
	if len(entries) == 0 {
		return map[string]any{"default": "", "environments": entries}, "no environments: shipelle env add <shipelle server URL> adds one\n", nil
	}
	var b strings.Builder
	tw := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tDEFAULT\tSIGNED IN\tSERVER")
	for _, e := range entries {
		who := "-"
		if e.SignedIn {
			who = "yes"
			if e.Account != "" {
				who = e.Account
			}
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", e.Name, yesDash(e.Default), who, e.Server)
	}
	_ = tw.Flush()
	return map[string]any{"default": def, "environments": entries}, b.String(), nil
}

type signedOut struct {
	removed   bool
	revoked   bool
	revokeErr string
}

func (d deps) signOut(server string) (signedOut, error) {
	var out signedOut
	path, err := d.credentialsPath()
	if err != nil {
		return out, err
	}
	c, err := auth.LoadCredentials(path, server)
	if errors.Is(err, auth.ErrSignedOut) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	if err := d.revoke(c); err != nil {
		out.revokeErr = err.Error()
	} else {
		out.revoked = true
	}
	out.removed, err = auth.RemoveCredentials(path, server)
	return out, err
}
