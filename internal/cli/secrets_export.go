package cli

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/orbelle/shipelle/internal/client"
	"github.com/orbelle/shipelle/internal/secretname"
)

func secretsExport(d deps, args []string, stdout, stderr io.Writer) int {
	var global, reveal *bool
	var format *string
	fs, envName, _, err := readFlags("secrets export", args, func(fs *flag.FlagSet) {
		global = fs.Bool("global", false, "the environment's global secrets, which every app gets")
		reveal = fs.Bool("reveal", false, "print the values even when stdout is not a terminal (a file or a pipe)")
		format = fs.String("format", "dotenv", "dotenv (NAME=VALUE lines, as shipelle secrets import reads) or json")
	})
	if err != nil || (*global && fs.NArg() != 0) || (!*global && fs.NArg() != 1) {
		return secretsUsage(stderr)
	}
	if *format != "dotenv" && *format != "json" {
		fmt.Fprintf(stderr, "shipelle: --format must be dotenv or json, not %q\n", *format)
		return 2
	}
	app, label := "", "global"
	if !*global {
		app, label = fs.Arg(0), fs.Arg(0)
		if err := secretname.CheckApp(app); err != nil {
			fmt.Fprintf(stderr, "shipelle: %v\n", err)
			return 2
		}
	}
	target := app
	if *global {
		target = "--global"
	}
	if d.getenvOr()("SHIPELLE_NO_REVEAL") != "" {
		fmt.Fprintln(stderr, "shipelle: SHIPELLE_NO_REVEAL is set: secret values are locked out of this environment, so shipelle secrets export is refused")
		return 2
	}
	if !*reveal && !d.terminal(stdout) {
		fmt.Fprintf(stderr, "shipelle: stdout is not a terminal: shipelle secrets export prints every value, so say so with --reveal (shipelle secrets export %s --reveal > %s.env)\n", target, label)
		return 2
	}
	c, _, err := secretsClient(d, *envName)
	if err != nil {
		fmt.Fprintf(stderr, "shipelle: %v\n", err)
		return exitFor(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	res, err := c.Export(ctx, app)
	if err != nil {
		fmt.Fprintf(stderr, "shipelle: secrets export %s: %v\n", target, err)
		return 1
	}
	if len(res.Withheld) > 0 {
		fmt.Fprintf(stderr, "shipelle: withheld from this agent run (operator only; a person exports them): %s\n", strings.Join(res.Withheld, ", "))
	}
	if *format == "json" {
		printJSON(stdout, exportJSON(res.Secrets))
		return 0
	}
	_, _ = io.WriteString(stdout, exportDotenv(res.Secrets))
	return 0
}

func exportName(s client.ExportedSecret) string {
	if s.Env != "" {
		return s.Env
	}
	return s.Name
}

func exportJSON(list []client.ExportedSecret) map[string]string {
	out := make(map[string]string, len(list))
	for _, s := range list {
		out[exportName(s)] = s.Value
	}
	return out
}

func exportDotenv(list []client.ExportedSecret) string {
	sorted := append([]client.ExportedSecret(nil), list...)
	sort.Slice(sorted, func(i, j int) bool { return exportName(sorted[i]) < exportName(sorted[j]) })
	var b strings.Builder
	for _, s := range sorted {
		b.WriteString(exportName(s))
		b.WriteByte('=')
		b.WriteString(quoteValue(s.Value))
		b.WriteByte('\n')
	}
	return b.String()
}

func quoteValue(v string) string {
	if !strings.ContainsAny(v, "\n\r") && (v == "" || (v[0] != '"' && v[0] != '\'')) {
		return v
	}
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
	return strings.TrimSuffix(b.String(), "\n")
}

func unquoteValue(v string) (string, error) {
	if len(v) < 2 {
		return v, nil
	}
	switch {
	case v[0] == '\'' && v[len(v)-1] == '\'':
		return v[1 : len(v)-1], nil
	case v[0] == '"' && v[len(v)-1] == '"':
		var out string
		if err := json.Unmarshal([]byte(v), &out); err != nil {
			return "", fmt.Errorf("a double-quoted value takes only \\n, \\\", \\\\ and the other JSON string escapes")
		}
		return out, nil
	}
	return v, nil
}
