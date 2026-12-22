package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestSkillIsAgentSkill(t *testing.T) {
	code, out, errOut := runCmd(deps{}, "--skill")
	if code != 0 || errOut != "" {
		t.Fatalf("--skill: %d %q", code, errOut)
	}
	parts := strings.SplitN(out, "---\n", 3)
	if len(parts) != 3 || parts[0] != "" {
		t.Fatalf("no frontmatter: %q", out[:min(len(out), 200)])
	}
	front := parts[1]
	if !regexp.MustCompile("(?m)^name: shipelle$").MatchString(front) {
		t.Fatalf("frontmatter name: %q", front)
	}
	desc := regexp.MustCompile("(?m)^description: (.+)$").FindStringSubmatch(front)
	if desc == nil || len(desc[1]) < 40 || len(desc[1]) > 1024 || strings.ContainsAny(desc[1], "<>") {
		t.Fatalf("frontmatter description: %q", front)
	}
	if strings.TrimSpace(parts[2]) == "" || !strings.Contains(parts[2], "install.sh") || !strings.Contains(parts[2], "## Command reference") {
		t.Fatal("skill body lacks the install line or the reference")
	}
	if !strings.Contains(parts[2], "curl -fsSL https://shipelle.example.com/download/install.sh | bash -s -- --from https://shipelle.example.com") {
		t.Fatal("the skill's install line does not name https://shipelle.example.com")
	}
	for _, tp := range topics {
		if topicText(tp.name) == "" || !strings.Contains(out, strings.TrimSpace(topicText(tp.name))) {
			t.Errorf("topic %s missing from the skill", tp.name)
		}
	}
}

func TestSkillNamesEveryCommandAndFlag(t *testing.T) {
	skill := skillText()
	cmds := describe()
	if len(cmds) != len(commands()) {
		t.Fatalf("described %d of %d commands", len(cmds), len(commands()))
	}
	check := func(c commandInfo) {
		if !strings.Contains(skill, "### shipelle "+c.Name+"\n") {
			t.Errorf("command %q missing from shipelle --skill", c.Name)
		}
		for _, u := range c.Usage {
			if !strings.Contains(skill, u) {
				t.Errorf("usage of %q missing: %q", c.Name, u)
			}
		}
		for _, f := range c.Flags {
			if !strings.Contains(skill, "`"+flagName(f.Name)+"`") {
				t.Errorf("flag %s of %q missing", flagName(f.Name), c.Name)
			}
		}
	}
	for _, c := range cmds {
		check(c)
		for _, s := range c.Subcommands {
			check(s)
		}
	}
	for _, c := range commands() {
		if len(c.subs) == 0 {
			continue
		}
		var info commandInfo
		for _, d := range cmds {
			if d.Name == c.name {
				info = d
			}
		}
		if len(info.Subcommands) != len(c.subs) {
			t.Errorf("%s: %d subcommands described, %d declared", c.name, len(info.Subcommands), len(c.subs))
		}
	}
	for _, f := range describeGlobal() {
		if !strings.Contains(skill, "`"+flagName(f.Name)+"`") {
			t.Errorf("global flag %s missing", f.Name)
		}
	}
}

func TestEveryFlagSetIsDescribed(t *testing.T) {
	noFlags := map[string]bool{"schema": true, "version": true}
	for _, c := range describe() {
		all := append([]commandInfo{}, c.Subcommands...)
		if len(c.Subcommands) == 0 {
			all = append(all, c)
		}
		for _, s := range all {
			if len(s.Flags) == 0 && !noFlags[s.Name] {
				t.Errorf("%s: no flags described: its flag set is not parsed through parseFlags", s.Name)
			}
			if len(s.Usage) == 0 || !strings.HasPrefix(s.Usage[0], "shipelle "+s.Name) {
				t.Errorf("%s: usage %q", s.Name, s.Usage)
			}
		}
	}
	allowed := map[string]map[string]bool{
		"describe.go": {"return fs.Parse(args)": true},
		"read.go":     {"if err := fs.Parse(args); err != nil {": true, "_ = fs.Parse(positional)": true},
	}
	files, _ := filepath.Glob("*.go")
	raw := regexp.MustCompile(`\.Parse\((args|positional)`)
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, _ := os.ReadFile(f)
		for _, line := range strings.Split(string(b), "\n") {
			line = strings.TrimSpace(line)
			if raw.MatchString(line) && !allowed[f][line] {
				t.Errorf("%s parses flags outside parseFlags: %s", f, line)
			}
		}
	}
}

func TestDescribeDoesNothing(t *testing.T) {
	dir := t.TempDir()
	wd, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(wd)
	describe()
	entries, _ := os.ReadDir(dir)
	if len(entries) != 0 {
		t.Fatalf("describe wrote %v", entries)
	}
}

func TestDocsNameOnlyLandedCommands(t *testing.T) {
	cmds := map[string]map[string]bool{}
	flags := map[string]bool{"--from": true}
	for _, f := range describeGlobal() {
		flags[flagName(f.Name)] = true
	}
	for _, c := range describe() {
		cmds[c.Name] = map[string]bool{}
		for _, f := range c.Flags {
			flags[flagName(f.Name)] = true
		}
		for _, s := range c.Subcommands {
			cmds[c.Name][strings.TrimPrefix(s.Name, c.Name+" ")] = true
			for _, f := range s.Flags {
				flags[flagName(f.Name)] = true
			}
		}
	}
	code := regexp.MustCompile("(?s)```[a-z]*\n(.*?)```|`([^`\n]+)`")
	use := regexp.MustCompile(`\bshipelle ([a-z][a-z-]*)(?: ([a-z][a-z-]*))?`)
	flag := regexp.MustCompile(`(?:^|\s)(--[a-z][a-z-]*)`)
	for _, tp := range topics {
		for _, m := range code.FindAllStringSubmatch(topicText(tp.name), -1) {
			span := m[1] + m[2]
			for _, u := range use.FindAllStringSubmatch(span, -1) {
				subs, ok := cmds[u[1]]
				if !ok {
					t.Errorf("%s names %q: shipelle has no command %s", tp.name, u[0], u[1])
					continue
				}
				if len(subs) > 0 && u[2] != "" && !subs[u[2]] {
					t.Errorf("%s names %q: shipelle %s has no subcommand %s", tp.name, u[0], u[1], u[2])
				}
			}
			for _, f := range flag.FindAllStringSubmatch(span, -1) {
				if !flags[f[1]] {
					t.Errorf("%s names flag %s, which no command has", tp.name, f[1])
				}
			}
		}
	}
}

func TestHelpEveryTopicAndCommand(t *testing.T) {
	for _, tp := range topics {
		code, out, errOut := runCmd(deps{}, "help", tp.name)
		if code != 0 || !strings.Contains(out, tp.title) || errOut != "" {
			t.Errorf("help %s: %d %q", tp.name, code, errOut)
		}
	}
	for _, c := range commands() {
		code, out, _ := runCmd(deps{}, "help", c.name)
		if code != 0 || !strings.Contains(out, "### shipelle "+c.name) {
			t.Errorf("help %s: %d %q", c.name, code, out)
		}
	}
	code, out, _ := runCmd(deps{}, "help", "deploy")
	if code != 0 || !strings.Contains(out, "### shipelle deploy") || !strings.Contains(out, "examples/hello") {
		t.Errorf("help deploy shows neither the topic nor its commands: %q", out)
	}
	if code, _, errOut := runCmd(deps{}, "help", "nope"); code != 2 || !strings.Contains(errOut, "topics: overview, deploy, secrets") {
		t.Errorf("unknown topic: %d %q", code, errOut)
	}
	if code, out, _ := runCmd(deps{}, "help"); code != 0 || !strings.Contains(out, "Help topics") || !strings.Contains(out, "--skill") {
		t.Errorf("help: %d %q", code, out)
	}
	if code, _, _ := runCmd(deps{}, "help", "a", "b"); code != 2 {
		t.Error("two topics accepted")
	}
}

func TestHelpJSON(t *testing.T) {
	code, out, _ := runCmd(deps{}, "help", "--json")
	var v struct {
		Topics      []map[string]string `json:"topics"`
		GlobalFlags []flagInfo          `json:"globalFlags"`
		Commands    []commandInfo       `json:"commands"`
	}
	if code != 0 || json.Unmarshal([]byte(out), &v) != nil {
		t.Fatalf("help --json: %d %q", code, out)
	}
	if len(v.Topics) != len(topics) || len(v.Commands) != len(commands()) || len(v.GlobalFlags) == 0 {
		t.Fatalf("help --json: %d topics, %d commands", len(v.Topics), len(v.Commands))
	}
	want, _ := json.Marshal(describe())
	got, _ := json.Marshal(v.Commands)
	if !bytes.Equal(want, got) {
		t.Fatal("help --json differs from the command tree")
	}
	for _, c := range v.Commands {
		if c.Name == "secrets" && len(c.Subcommands) != 9 {
			t.Fatalf("secrets subcommands: %v", c.Subcommands)
		}
	}
	code, out, _ = runCmd(deps{}, "help", "secrets", "--json")
	if code != 0 || !strings.Contains(out, `"topic": "secrets"`) || !strings.Contains(out, `"name": "secrets set"`) {
		t.Fatalf("help secrets --json: %d %q", code, out)
	}
	code, out, _ = runCmd(deps{}, "help", "--json", "deploy")
	if code != 0 || !strings.Contains(out, `"topic": "deploy"`) {
		t.Fatalf("help --json deploy: %d %q", code, out)
	}
	code, out, _ = runCmd(deps{}, "help", "logs", "--json")
	if code != 0 || !strings.Contains(out, `"name": "follow"`) {
		t.Fatalf("help logs --json: %d %q", code, out)
	}
}

func TestSkillInstall(t *testing.T) {
	dir := t.TempDir()
	keep := map[string]string{"CLAUDE.md": "# mine\n", "AGENTS.md": "# agents\n"}
	for n, s := range keep {
		if err := os.WriteFile(filepath.Join(dir, n), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	code, out, errOut := runCmd(deps{}, "skill", "install", "--dir", dir)
	if code != 0 || strings.Count(out, "wrote ") != 3 {
		t.Fatalf("install: %d %q %q", code, out, errOut)
	}
	want := skillText()
	for _, p := range []string{".claude/skills/shipelle/SKILL.md", ".cursor/skills/shipelle/SKILL.md", ".agents/skills/shipelle/SKILL.md"} {
		b, err := os.ReadFile(filepath.Join(dir, p))
		if err != nil || string(b) != want {
			t.Errorf("%s: %v", p, err)
		}
	}
	for n, s := range keep {
		if b, _ := os.ReadFile(filepath.Join(dir, n)); string(b) != s {
			t.Errorf("%s changed", n)
		}
	}
	var files []string
	_ = filepath.Walk(dir, func(p string, info os.FileInfo, _ error) error {
		if !info.IsDir() {
			rel, _ := filepath.Rel(dir, p)
			files = append(files, filepath.ToSlash(rel))
		}
		return nil
	})
	if strings.Join(files, ",") != ".agents/skills/shipelle/SKILL.md,.claude/skills/shipelle/SKILL.md,.cursor/skills/shipelle/SKILL.md,AGENTS.md,CLAUDE.md" {
		t.Fatalf("files: %v", files)
	}
	_ = os.WriteFile(filepath.Join(dir, ".claude/skills/shipelle/SKILL.md"), []byte("old"), 0o644)
	code, out, _ = runCmd(deps{}, "skill", "install", "--dir", dir, "--json")
	if b, _ := os.ReadFile(filepath.Join(dir, ".claude/skills/shipelle/SKILL.md")); code != 0 || string(b) != want || !strings.Contains(out, `"written"`) {
		t.Fatalf("reinstall: %d %q", code, out)
	}
	if code, _, errOut := runCmd(deps{}, "skill", "install", "--dir", filepath.Join(dir, "missing")); code != 1 || !strings.Contains(errOut, "not a directory") {
		t.Fatalf("missing dir: %d %q", code, errOut)
	}
	for _, args := range [][]string{{"skill"}, {"skill", "bogus"}, {"skill", "install", "extra"}} {
		if code, _, _ := runCmd(deps{}, args...); code != 2 {
			t.Errorf("%v: %d", args, code)
		}
	}
}

func TestAccessTopicAgentKey(t *testing.T) {
	code, out, errOut := runCmd(deps{}, "help", "access")
	if code != 0 {
		t.Fatalf("help access: %d %q", code, errOut)
	}
	for _, want := range []string{"## Agents checking the dashboard", "AGENT_KEY", "SHIPELLE_AGENT_HEADER_FILE", "scripts/agent-check.sh <base-url> <app>", "scripts/agent-browse.sh <base-url> <app>", "Secrets table", "never sees a secret value", "shipelle secrets set shipelle AGENT_KEY --stage"} {
		if !strings.Contains(out, want) {
			t.Errorf("shipelle help access lacks %q", want)
		}
	}
}

func TestAccessTopic(t *testing.T) {
	code, out, errOut := runCmd(deps{}, "help", "access")
	if code != 0 {
		t.Fatalf("help access: %d %q", code, errOut)
	}
	for _, want := range []string{`access = "private"`, `access = "public"`, `access = "internal"`, "the default", "Entra sign-in", `ingress = "external"`} {
		if !strings.Contains(out, want) {
			t.Errorf("shipelle help access lacks %q", want)
		}
	}
	_, skill, _ := runCmd(deps{}, "--skill")
	if !strings.Contains(skill, `access = "private"`) || strings.Contains(skill, "ingress external or internal") {
		t.Fatal("the skill does not carry the access types")
	}
	_, list, _ := runCmd(deps{}, "help")
	if !strings.Contains(list, "private (the default, behind Entra sign-in)") {
		t.Fatalf("shipelle help does not name the access types: %s", list)
	}
}

func TestDataTopic(t *testing.T) {
	code, out, errOut := runCmd(deps{}, "help", "data")
	if code != 0 || errOut != "" {
		t.Fatalf("help data: %d %q", code, errOut)
	}
	_, skill, _ := runCmd(deps{}, "--skill")
	if !strings.Contains(skill, "## Data sets (`shipelle help data`)") {
		t.Fatal("the skill has no data section")
	}
	for _, want := range []string{
		"# Data sets", "data service",
		"shipelle data list", "shipelle data describe orders", "shipelle data attach orders -a web", "shipelle data detach products -a web",
		"DATA_URL", "DATA_AUDIENCE", "IDENTITY_ENDPOINT", "shipelle proxy data-api --as",
		"never the key of a system behind it", "no data service is configured",
		"examples/data",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("shipelle help data lacks %q", want)
		}
		if !strings.Contains(skill, want) && want != "# Data sets" {
			t.Errorf("shipelle --skill lacks %q", want)
		}
	}
	for _, sub := range []string{"list", "describe", "attach", "detach"} {
		if !strings.Contains(out, "### shipelle data "+sub+"\n") {
			t.Errorf("shipelle help data does not list shipelle data %s", sub)
		}
	}
	for _, c := range commands() {
		if c.name == "data" && c.topic != "data" {
			t.Errorf("the data command sits under topic %q, not data", c.topic)
		}
	}
	if _, list, _ := runCmd(deps{}, "help"); !strings.Contains(list, "  data ") {
		t.Errorf("shipelle help does not list the data topic: %s", list)
	}
}

func TestSkillDocumentsUpdate(t *testing.T) {
	code, out, _ := runCmd(deps{}, "--skill")
	if code != 0 {
		t.Fatalf("--skill: %d", code)
	}
	for _, s := range []string{"### shipelle update\n", "shipelle update [--check] [--env NAME] [--json]", "SHIPELLE_NO_UPDATE_NOTICE", "when you see that line, run `shipelle update`", "the shipelle server runs <version>: run shipelle update"} {
		if !strings.Contains(out, s) {
			t.Errorf("shipelle --skill lacks %q", s)
		}
	}
}

func TestHelpListsUpdate(t *testing.T) {
	code, out, _ := runCmd(deps{}, "help")
	if code != 0 || !strings.Contains(out, "  update     Install the shipelle server's version of the CLI") {
		t.Fatalf("help: %d %q", code, out)
	}
	code, out, _ = runCmd(deps{}, "help", "update")
	if code != 0 || !strings.Contains(out, "### shipelle update") || !strings.Contains(out, "`--check`") || !strings.Contains(out, "`--json`") {
		t.Fatalf("help update: %d %q", code, out)
	}
	code, out, _ = runCmd(deps{}, "help", "overview")
	if code != 0 || !strings.Contains(out, "## Keep shipelle up to date") {
		t.Fatalf("help overview: %d %q", code, out)
	}
}
