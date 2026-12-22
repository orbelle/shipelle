package install

import (
	"bytes"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/orbelle/shipelle/internal/clerkfake"
)

func tree(t *testing.T, roots ...string) map[string]string {
	t.Helper()
	held := map[string]string{}
	for _, root := range roots {
		err := filepath.WalkDir(root, func(path string, e fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			info, err := e.Info()
			if err != nil {
				return err
			}
			text := ""
			if !e.IsDir() {
				b, err := os.ReadFile(path)
				if err != nil {
					return err
				}
				text = string(b)
			}
			held[path] = info.Mode().String() + " " + info.ModTime().String() + " " + text
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return held
}

func TestAMachineThatHasLabKeepsIt(t *testing.T) {
	file, binary := buildCLI(t)
	alpha := namedServer(t, "alpha", file, binary)
	clerk := clerkfake.New(t)
	clerk.Interval = 1
	labServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("shipelle called lab's server: %s %s", r.Method, r.URL.Path)
	}))
	t.Cleanup(labServer.Close)
	home := t.TempDir()
	bin, labConfig, skill := filepath.Join(home, "bin"), filepath.Join(home, ".config", "lab"), filepath.Join(home, ".claude", "skills", "lab")
	for path, text := range map[string]string{
		filepath.Join(bin, "lab"):                    "#!/bin/sh\necho lab\n",
		filepath.Join(labConfig, "config.json"):      `{"server": "` + labServer.URL + `"}`,
		filepath.Join(labConfig, "credentials.json"): `{"access_token":"lab-access","refresh_token":"lab-refresh"}`,
		filepath.Join(skill, "SKILL.md"):             "lab\n",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Now().Add(-time.Hour)
	roots := []string{filepath.Join(bin, "lab"), labConfig, skill}
	for _, root := range roots {
		if err := os.Chtimes(root, old, old); err != nil {
			t.Fatal(err)
		}
	}
	before := tree(t, roots...)
	labVars := []string{"LAB_SERVER_URL=" + labServer.URL, "LAB_TOKEN=lab-token", "LAB_API_TOKEN=lab-api-token", "LAB_ENV=lab"}
	shipelle := func(want string, args ...string) {
		t.Helper()
		cmd := exec.Command(filepath.Join(bin, "shipelle"), args...)
		cmd.Dir = home
		cmd.Env = append([]string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "SHIPELLE_CLERK_ISSUER=" + clerk.Issuer(), "SHIPELLE_CLERK_CLIENT_ID=" + clerkfake.ClientID}, labVars...)
		out, _ := cmd.CombinedOutput()
		if !strings.Contains(string(out), want) || strings.Contains(string(out), "lab-") {
			t.Fatalf("shipelle %v: %q, want %q", args, out, want)
		}
	}

	r := run(t, "Linux", arch(), append([]string{"HOME=" + home, "XDG_CONFIG_HOME="}, labVars...), "--dir", bin)
	if r.code != 2 || !strings.Contains(r.out, "no shipelle server") {
		t.Fatalf("install.sh read a LAB_ variable: %d %q", r.code, r.out)
	}
	r = run(t, "Linux", arch(), append([]string{"HOME=" + home, "XDG_CONFIG_HOME="}, labVars...), "--dir", bin, "--from", alpha.URL)
	if r.code != 0 {
		t.Fatalf("install: %d %q", r.code, r.out)
	}
	shipelle("not signed in", "env")
	shipelle("Signed in to alpha", "login")
	shipelle(alpha.URL, "env", "list")
	shipelle("current with the shipelle server", "update")
	shipelle("wrote", "skill", "install")
	shipelle("Signed out of alpha", "logout")
	shipelle("removed environment alpha", "env", "remove", "alpha")
	shipelle("no shipelle server is configured", "apps")

	after := tree(t, roots...)
	for path, was := range before {
		if after[path] != was {
			t.Errorf("%s changed", path)
		}
	}
	if len(after) != len(before) {
		t.Errorf("lab had %d files and folders, now %d", len(before), len(after))
	}
}

const thisTest = "tests/install/neutral_test.go"

var dependencyFiles = map[string]bool{"go.mod": true, "go.sum": true, "package.json": true, "package-lock.json": true}

var origins = []struct {
	what    string
	pattern *regexp.Regexp
}{
	{"the word lab or labs", regexp.MustCompile(`(?i)(?:^|[^a-z0-9])labs?(?:[^a-z0-9]|$)`)},
	{"an identifier that says lab", regexp.MustCompile(`(?:^|[^A-Za-z0-9])labs?[A-Z]|[a-z0-9]Labs?(?:[^a-z]|$)|(?:^|[^A-Za-z0-9])Labs?[A-Z]|lab(?:server|client|front)`)},
	{"a LAB_ variable", regexp.MustCompile(`LAB_`)},
	{"a ticket number", regexp.MustCompile(`(?:^|[^A-Za-z0-9])(?:ID-[0-9]+|[A-Z]{2,10}-[0-9]{4,})(?:[^0-9A-Za-z]|$)`)},
	{"a story number", regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(?:sto|story|epic|tkt)[_-][0-9a-f]{3,}`)},
}

func originIn(line string) string {
	for _, o := range origins {
		if o.pattern.MatchString(line) {
			return o.what
		}
	}
	return ""
}

func TestNoTrackedFileNamesTheOrigin(t *testing.T) {
	root := filepath.Join("..", "..")
	list := exec.Command("git", "ls-files", "-z")
	list.Dir = root
	out, err := list.Output()
	if err != nil {
		t.Fatalf("git ls-files: %v", err)
	}
	read := 0
	for _, name := range strings.Split(strings.Trim(string(out), "\x00"), "\x00") {
		if name == thisTest || dependencyFiles[filepath.Base(name)] {
			continue
		}
		if what := originIn(name); what != "" {
			t.Errorf("%s: its path holds %s", name, what)
		}
		b, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if bytes.IndexByte(b, 0) >= 0 {
			continue
		}
		read++
		for i, line := range strings.Split(string(b), "\n") {
			if what := originIn(line); what != "" {
				t.Errorf("%s:%d: holds %s: %s", name, i+1, what, strings.TrimSpace(line))
			}
		}
	}
	if read < 100 {
		t.Fatalf("read only %d files", read)
	}
}

func TestTheOriginIsFoundInEachForm(t *testing.T) {
	for _, line := range []string{"the lab app", "Labs follows", "lab-server", "lab_session", "X-Lab-Agent", "labToken", "newLab()", "LabRegistry", "internal/labserver", "LAB_SERVER_URL", "see ID-1234", "PLAT-20481", "for sto_1234abcd"} {
		if originIn(line) == "" {
			t.Errorf("%q passed", line)
		}
	}
	for _, line := range []string{"label", "available", "Labels", "collaborate", "SHA-256", "UTF-8", "store_1", "syllable"} {
		if what := originIn(line); what != "" {
			t.Errorf("%q was taken for %s", line, what)
		}
	}
}
