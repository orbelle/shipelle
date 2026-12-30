package cli

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/orbelle/shipelle/internal/appconfig"
)

func printSchema(_ deps, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("schema", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	if err := parseFlags(fs, args); err != nil || fs.NArg() != 0 {
		fmt.Fprintln(stderr, "shipelle: usage: shipelle schema")
		return 2
	}
	_, _ = stdout.Write(appconfig.Schema)
	return 0
}

type configView struct {
	Env string `json:"env"`
	appconfig.Config
}

func showConfig(d deps, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("config", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	cf := configFlags(fs, "the app repo")
	envName := envFlag(fs)
	asJSON := fs.Bool("json", false, "print JSON")
	if err := parseFlags(fs, args); err != nil || fs.NArg() != 0 {
		fmt.Fprintln(stderr, "shipelle: usage: shipelle config [--dir . | --config <file>] [--env NAME] [--json]")
		return 2
	}
	if cf.both() {
		fmt.Fprintf(stderr, "shipelle: %v\n", errDirAndConfig)
		return 2
	}
	raw, err := cf.read()
	if err != nil {
		reportConfigFileError(stderr, cf.label(), err)
		return 1
	}
	name, err := d.localEnvironment(*envName, true)
	if err != nil && d.chosenEnv(*envName) != "" {
		return reportOpen(stderr, err)
	}
	if known := appconfig.Environments(string(raw)); err != nil && len(known) > 0 {
		fmt.Fprintf(stderr, "shipelle: shown without the overrides of any environment (%s has %s; --env shows one): %v\n", cf.label(), strings.Join(known, ", "), err)
	}
	cfg, err := appconfig.Parse(string(raw), name)
	if err != nil {
		reportConfigFileError(stderr, cf.label(), err)
		return 1
	}
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(configView{Env: name, Config: cfg})
		return 0
	}
	row := func(k string, v any) { fmt.Fprintf(stdout, "%-9s %v\n", k, v) }
	row("env", orDash(name))
	row("name", cfg.Name)
	row("image", cfg.Image)
	if cfg.IsSandbox() {
		row("type", cfg.Type)
		suspend := "never"
		if d := cfg.SuspendAfter(); d > 0 {
			suspend = "after " + cfg.Sandbox.SuspendAfter
		}
		row("suspend", suspend)
	} else {
		row("port", cfg.Port)
		row("health", cfg.Health)
	}
	if cfg.CPU != 0 {
		row("cpu", cfg.CPU)
	}
	if cfg.Memory != "" {
		row("memory", cfg.Memory)
	}
	if cfg.Scale != nil {
		row("scale", fmt.Sprintf("%d-%d", cfg.Scale.Min, cfg.Scale.Max))
		if n := cfg.Scale.Concurrency; n > 0 {
			row("requests", fmt.Sprintf("%d at once per replica", n))
		}
	}
	if !cfg.IsSandbox() {
		row("access", cfg.AccessType())
	}
	if len(cfg.Secrets) > 0 {
		row("secrets", strings.Join(cfg.Secrets, ", "))
	}
	if len(cfg.Vars) > 0 {
		keys := make([]string, 0, len(cfg.Vars))
		for k := range cfg.Vars {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		row("vars", strings.Join(keys, ", "))
	}
	for _, p := range cfg.Ports {
		label := ""
		if p.Name != "" {
			label = " " + p.Name
		}
		row("ports", fmt.Sprintf("%d/tcp%s (internal: %s:%d)", p.Port, label, cfg.Name, p.Port))
	}
	if len(cfg.Tags) > 0 {
		keys := make([]string, 0, len(cfg.Tags))
		for k := range cfg.Tags {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		tags := make([]string, 0, len(keys))
		for _, k := range keys {
			tags = append(tags, k+":"+cfg.Tags[k])
		}
		row("tags", strings.Join(tags, " "))
	}
	if cmd := cfg.ReleaseCommand(); len(cmd) > 0 {
		row("release", strings.Join(quoteArgs(cmd), " "))
	}
	for _, sc := range cfg.Schedules {
		row("schedule", fmt.Sprintf("%s: %s (UTC): %s", sc.Name, sc.Schedule, strings.Join(quoteArgs(sc.Command), " ")))
	}
	if cfg.Database != "" {
		row("database", cfg.Database)
	}
	if cfg.Redis {
		row("redis", true)
	}
	return 0
}

func quoteArgs(args []string) []string {
	out := make([]string, len(args))
	for i, a := range args {
		out[i] = a
		if a == "" || strings.ContainsAny(a, " \t\"'\\$") {
			out[i] = strconv.Quote(a)
		}
	}
	return out
}

func reportConfigError(stderr io.Writer, err error) {
	reportConfigFileError(stderr, appconfig.File, err)
}

func reportConfigFileError(stderr io.Writer, name string, err error) {
	var p appconfig.Problems
	if errors.As(err, &p) {
		fmt.Fprintf(stderr, "shipelle: %s is not valid:\n", name)
		for _, line := range p {
			fmt.Fprintf(stderr, "  %s\n", line)
		}
		return
	}
	fmt.Fprintf(stderr, "shipelle: %v\n", err)
}

func initApp(d deps, args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("init", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	cf := configFlags(flags, "the app repo")
	dir := cf.dir
	name := flags.String("name", "", "the app's name (default: the directory's name, or with --config the file's name without .toml)")
	port := flags.Int("port", 8080, "the port the app serves on")
	envName := envFlag(flags)
	force := flags.Bool("force", false, "overwrite an existing "+appconfig.File+" (or --config file)")
	if err := parseFlags(flags, args); err != nil || flags.NArg() != 0 {
		fmt.Fprintln(stderr, "shipelle: usage: shipelle init [--dir . | --config <file>] [--name <app>] [--port 8080] [--env NAME] [--force]")
		return 2
	}
	path, err := cf.path()
	if err != nil {
		fmt.Fprintf(stderr, "shipelle: %v\n", err)
		return 2
	}
	if *name == "" {
		*name = appconfig.NameFrom(*dir)
		if *cf.config != "" {
			*name = nameFromConfig(*cf.config)
		}
	}
	forEnv, err := d.localEnvironment(*envName, false)
	if err != nil && d.chosenEnv(*envName) != "" {
		return reportOpen(stderr, err)
	}
	text := appconfig.Starter(*name, *port, forEnv)
	if _, err := appconfig.Parse(text, forEnv); err != nil {
		reportConfigError(stderr, err)
		fmt.Fprintln(stderr, "shipelle: pass --name and --port that the schema accepts (shipelle schema)")
		return 2
	}
	if _, err := os.Stat(path); err == nil && !*force {
		fmt.Fprintf(stderr, "shipelle: %s already exists: pass --force to overwrite it\n", path)
		return 1
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		fmt.Fprintf(stderr, "shipelle: %v\n", err)
		return 1
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		fmt.Fprintf(stderr, "shipelle: %v\n", err)
		return 1
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		fmt.Fprintf(stderr, "shipelle: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "wrote %s for %s on port %d\n", path, *name, *port)
	problems := appconfig.CheckDockerfile(*dir, *port)
	if len(problems) == 0 {
		fmt.Fprintln(stdout, "Dockerfile: ok")
		return 0
	}
	fmt.Fprintln(stderr, "Dockerfile problems:")
	for _, p := range problems {
		fmt.Fprintf(stderr, "  %s\n", p)
	}
	return 1
}
