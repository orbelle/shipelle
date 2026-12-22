package cli

import (
	"bytes"
	"errors"
	"flag"
	"net/http"
	"sort"
	"strings"
	"sync"
)

const describeArg = "--shipelle-describe-flags"

var errDescribe = errors.New("describing the command's flags")

var describer struct {
	mu   sync.Mutex
	seen func(*flag.FlagSet)
}

type flagInfo struct {
	Name    string `json:"name"`
	Default string `json:"default"`
	Usage   string `json:"usage"`
}

type commandInfo struct {
	Name        string        `json:"name"`
	Summary     string        `json:"summary"`
	Topic       string        `json:"topic"`
	Usage       []string      `json:"usage"`
	Flags       []flagInfo    `json:"flags"`
	Subcommands []commandInfo `json:"subcommands,omitempty"`
}

func describing(args []string) bool {
	for _, a := range args {
		if a == describeArg {
			return true
		}
	}
	return false
}

func parseFlags(fs *flag.FlagSet, args []string) error {
	if describing(args) && describer.seen != nil {
		describer.seen(fs)
		return errDescribe
	}
	return fs.Parse(args)
}

func flagsOf(fs *flag.FlagSet) []flagInfo {
	out := []flagInfo{}
	fs.VisitAll(func(f *flag.Flag) {
		out = append(out, flagInfo{Name: f.Name, Default: f.DefValue, Usage: f.Usage})
	})
	return out
}

type refuseTransport struct{}

func (refuseTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("describe makes no request")
}

func describeOne(c command, name string, args []string) commandInfo {
	flags := []flagInfo{}
	describer.seen = func(fs *flag.FlagSet) { flags = flagsOf(fs) }
	defer func() { describer.seen = nil }()
	var out, errOut bytes.Buffer
	d := deps{stdin: strings.NewReader(""), http: &http.Client{Transport: refuseTransport{}}, getenv: func(string) string { return "" }}
	c.run(d, append(args, describeArg), &out, &errOut)
	return commandInfo{Name: name, Summary: c.summary, Topic: c.topic, Usage: usageLines(errOut.String(), name), Flags: flags}
}

func usageLines(text, name string) []string {
	var lines []string
	for _, l := range strings.Split(text, "\n") {
		l = strings.TrimSpace(strings.TrimPrefix(l, "shipelle: usage:"))
		if l == "shipelle "+name || strings.HasPrefix(l, "shipelle "+name+" ") {
			lines = append(lines, l)
		}
	}
	if len(lines) == 0 {
		lines = []string{"shipelle " + name}
	}
	return lines
}

func describe() []commandInfo {
	describer.mu.Lock()
	defer describer.mu.Unlock()
	var out []commandInfo
	for _, c := range commands() {
		info := describeOne(c, c.name, nil)
		subs := append([]string{}, c.subs...)
		sort.Strings(subs)
		for _, s := range subs {
			sub := describeOne(c, c.name+" "+s, []string{s})
			sub.Summary = ""
			info.Subcommands = append(info.Subcommands, sub)
		}
		out = append(out, info)
	}
	return out
}

func globalFlags(fs *flag.FlagSet) (version, help, skill *bool) {
	version = fs.Bool("version", false, "print the shipelle version")
	help = fs.Bool("help", false, "show this help")
	fs.BoolVar(help, "h", false, "show this help")
	skill = fs.Bool("skill", false, "print the Agent Skill: how to operate apps with shipelle, every command and flag")
	return version, help, skill
}

func describeGlobal() []flagInfo {
	fs := flag.NewFlagSet("shipelle", flag.ContinueOnError)
	globalFlags(fs)
	return flagsOf(fs)
}
