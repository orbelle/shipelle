package cli

import (
	"embed"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

//go:embed docs/*.md
var docs embed.FS

type topic struct {
	name, title, summary string
}

var topics = []topic{
	{"overview", "shipelle and its CLI", "what shipelle is, install, sign-in, --json, exit codes and the safety rules"},
	{"deploy", "Deploy an app", "deploy/app.toml, the image tag, shipelle deploy and the examples/hello flow"},
	{"secrets", "Secrets", "secrets as environment variables, as fly secrets: set, import, list, unset, deploy"},
	{"access", "Access", "who can reach an app: access public, private (the default, behind Entra sign-in) or internal"},
	{"apps", "Operate apps", "list, status, releases (and releases rollback), logs, scale, restart, stop, start, destroy, exec, images prune, and certs for a domain of its own"},
	{"auth", "Sign-in", "environments and sign-ins: shipelle env, login and logout"},
	{"storage", "Object storage", "a persistent bucket per app, as fly storage: shipelle storage create, list and destroy, and the variables the app reads"},
	{"volumes", "Volumes", "persistent storage as fly volumes: shipelle volumes create, list and destroy, and [[mounts]] in deploy/app.toml"},
	{"data", "Data sets", "shared data sets through the environment's data service: shipelle data, DATA_URL, and never a provider key"},
	{"services", "Published APIs", "the register of internal APIs: shipelle services, shipelle attach, and shipelle proxy to test an app on your machine before deploying it"},
	{"server", "The shipelle server", "release, check login and the environment's tests, for the people who run a shipelle server"},
}

var skillPaths = []string{
	".claude/skills/shipelle/SKILL.md",
	".cursor/skills/shipelle/SKILL.md",
	".agents/skills/shipelle/SKILL.md",
}

func topicText(name string) string {
	b, err := docs.ReadFile("docs/" + name + ".md")
	if err != nil {
		return ""
	}
	text := string(b)
	return strings.ReplaceAll(text, "{{install}}", "curl -fsSL <shipelle-server-url>/download/install.sh | bash -s -- --from <shipelle-server-url>")
}

func flagName(n string) string {
	if len(n) == 1 {
		return "-" + n
	}
	return "--" + n
}

func writeFlags(w io.Writer, flags []flagInfo) {
	for _, f := range flags {
		def := ""
		if f.Default != "" && f.Default != "false" {
			def = " (default " + f.Default + ")"
		}
		fmt.Fprintf(w, "- `%s`%s: %s\n", flagName(f.Name), def, f.Usage)
	}
}

func writeCommand(w io.Writer, c commandInfo) {
	fmt.Fprintf(w, "### shipelle %s\n\n", c.Name)
	if c.Summary != "" {
		fmt.Fprintf(w, "%s (topic: `shipelle help %s`)\n\n", c.Summary, c.Topic)
	}
	fmt.Fprintln(w, "```")
	for _, u := range c.Usage {
		fmt.Fprintln(w, u)
	}
	fmt.Fprintln(w, "```")
	if len(c.Flags) > 0 {
		fmt.Fprintln(w)
		writeFlags(w, c.Flags)
	}
	fmt.Fprintln(w)
	for _, s := range c.Subcommands {
		writeCommand(w, s)
	}
}

func reference(w io.Writer, cmds []commandInfo) {
	fmt.Fprintf(w, "## Command reference\n\nGenerated from the command tree of shipelle %s.\n\n### shipelle (global flags)\n\n", Version)
	writeFlags(w, describeGlobal())
	fmt.Fprintln(w)
	for _, c := range cmds {
		writeCommand(w, c)
	}
}

func skillText() string {
	var b strings.Builder
	b.WriteString("---\n")
	b.WriteString("name: shipelle\n")
	b.WriteString("description: Operate apps with the shipelle CLI, as fly.io - deploy an app's pushed image, set secrets as environment variables, read status and logs, scale, exec and destroy, through the shipelle server. Use in an app repo with deploy/app.toml, or when asked to deploy to or operate an app with shipelle.\n")
	b.WriteString("---\n\n")
	fmt.Fprintf(&b, "# shipelle %s\n\n", Version)
	b.WriteString(topicText("overview"))
	for _, t := range topics[1:] {
		fmt.Fprintf(&b, "\n## %s (`shipelle help %s`)\n\n", t.title, t.name)
		b.WriteString(topicText(t.name))
	}
	b.WriteString("\n")
	reference(&b, describe())
	return b.String()
}

func helpCmd(_ deps, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("help", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	asJSON := fs.Bool("json", false, "print JSON: every topic, command, subcommand and flag")
	var positional []string
	for {
		if err := parseFlags(fs, args); err != nil {
			fmt.Fprintln(stderr, "shipelle: usage: shipelle help [<topic>|<command>] [--json]")
			return 2
		}
		if fs.NArg() == 0 {
			break
		}
		positional = append(positional, fs.Arg(0))
		args = fs.Args()[1:]
	}
	if len(positional) > 1 {
		fmt.Fprintln(stderr, "shipelle: usage: shipelle help [<topic>|<command>] [--json]")
		return 2
	}
	cmds := describe()
	if len(positional) == 0 {
		if *asJSON {
			ts := []map[string]string{}
			for _, t := range topics {
				ts = append(ts, map[string]string{"name": t.name, "title": t.title, "summary": t.summary})
			}
			printJSON(stdout, map[string]any{"version": Version, "topics": ts, "globalFlags": describeGlobal(), "commands": cmds})
			return 0
		}
		usage(stdout)
		return 0
	}
	name := positional[0]
	for _, t := range topics {
		if t.name != name {
			continue
		}
		var related []commandInfo
		for _, c := range cmds {
			if c.Topic == name {
				related = append(related, c)
			}
		}
		if *asJSON {
			printJSON(stdout, map[string]any{"topic": t.name, "title": t.title, "text": topicText(t.name), "commands": related})
			return 0
		}
		fmt.Fprintf(stdout, "# %s\n\n%s\n", t.title, topicText(t.name))
		for _, c := range related {
			writeCommand(stdout, c)
		}
		return 0
	}
	for _, c := range cmds {
		if c.Name != name {
			continue
		}
		if *asJSON {
			printJSON(stdout, c)
			return 0
		}
		writeCommand(stdout, c)
		return 0
	}
	names := []string{}
	for _, t := range topics {
		names = append(names, t.name)
	}
	fmt.Fprintf(stderr, "shipelle: no help topic or command %q; topics: %s; commands: shipelle help\n", name, strings.Join(names, ", "))
	return 2
}

func skillCmd(_ deps, args []string, stdout, stderr io.Writer) int {
	use := func() int {
		fmt.Fprintln(stderr, "shipelle: usage: shipelle skill install [--dir .] [--json]   writes .claude, .cursor and .agents skills/shipelle/SKILL.md; shipelle --skill prints it")
		return 2
	}
	if len(args) == 0 || args[0] != "install" {
		return use()
	}
	fs := flag.NewFlagSet("skill install", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	dir := fs.String("dir", ".", "the app repo to write the skill into")
	asJSON := fs.Bool("json", false, "print JSON")
	if err := parseFlags(fs, args[1:]); err != nil || fs.NArg() != 0 {
		return use()
	}
	if st, err := os.Stat(*dir); err != nil || !st.IsDir() {
		fmt.Fprintf(stderr, "shipelle: %s is not a directory\n", *dir)
		return 1
	}
	text := []byte(skillText())
	written := []string{}
	for _, p := range skillPaths {
		full := filepath.Join(*dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			fmt.Fprintf(stderr, "shipelle: %v\n", err)
			return 1
		}
		if err := os.WriteFile(full, text, 0o644); err != nil {
			fmt.Fprintf(stderr, "shipelle: %v\n", err)
			return 1
		}
		written = append(written, full)
	}
	if *asJSON {
		printJSON(stdout, map[string]any{"version": Version, "written": written})
		return 0
	}
	for _, p := range written {
		fmt.Fprintf(stdout, "wrote %s\n", p)
	}
	return 0
}
