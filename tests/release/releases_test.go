package release

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func readDoc(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", filepath.FromSlash(path)))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func versionSections(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, part := range strings.Split(readDoc(t, "docs/releases.md"), "\n## ")[1:] {
		version, body, _ := strings.Cut(part, "\n")
		if !regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+$`).MatchString(version) {
			t.Errorf("docs/releases.md: the heading %q is not a version", version)
		}
		if _, dup := out[version]; dup {
			t.Errorf("docs/releases.md has two sections %s", version)
		}
		out[version] = body
	}
	return out
}

func TestEachVersionSaysWhatChangedAndWhatGoingBackLoses(t *testing.T) {
	sections := versionSections(t)
	if len(sections) == 0 {
		t.Fatal("docs/releases.md has no version")
	}
	for version, body := range sections {
		for _, point := range []string{
			`(?m)^### Settings$`,
			`(?m)^- New: \S`,
			`(?m)^- Changed: \S`,
			`(?m)^- Removed: \S`,
			`(?m)^### Rights and resources\n\n[^#\s]`,
			`(?m)^### Going back( to v[0-9.]+)?\n\n[^#\s]`,
		} {
			if !regexp.MustCompile(point).MatchString(body) {
				t.Errorf("docs/releases.md: %s has nothing for %s", version, point)
			}
		}
	}
}

func TestV030SaysWhatChangedSinceV020(t *testing.T) {
	body := versionSections(t)["v0.3.0"]
	settings, back, ok := strings.Cut(body, "\n### Going back to v0.2.0\n")
	if !ok {
		t.Fatalf("v0.3.0 does not say what going back to v0.2.0 loses: %q", body)
	}
	for _, want := range []string{"- New: `SHIPELLE_SERVER_DEPLOYERS`", "Only an admin now reads or changes the secrets of the server itself"} {
		if !strings.Contains(settings, want) {
			t.Errorf("the settings of v0.3.0 lack %q", want)
		}
	}
	for _, want := range []string{"v0.2.0 ignores `SHIPELLE_SERVER_DEPLOYERS`", "everyone of the email domain who signs in may deploy"} {
		if !strings.Contains(back, want) {
			t.Errorf("going back to v0.2.0 lacks %q", want)
		}
	}
}

func TestWorkflowRefusesATagWithoutASectionBeforeItBuilds(t *testing.T) {
	y := readWorkflow(t)
	m := regexp.MustCompile(`(?m)^        run: (workflow/scripts/release-section\.sh .*)$`).FindStringSubmatchIndex(y)
	if m == nil {
		t.Fatal("image.yml does not check for the section")
	}
	for _, later := range []string{"docker login", "docker build", "docker push", "gh release create"} {
		if i := strings.Index(y, later); i < m[0] {
			t.Errorf("image.yml runs %q before it checks for the section, or never", later)
		}
	}
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not installed")
	}
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	section, err := os.ReadFile(releases)
	if err != nil {
		t.Fatal(err)
	}
	check := func(version string, held bool) (string, error) {
		dir := t.TempDir()
		if err := os.Symlink(root, filepath.Join(dir, "workflow")); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(dir, "src", "docs"), 0o755); err != nil {
			t.Fatal(err)
		}
		if held {
			if err := os.WriteFile(filepath.Join(dir, "src", "docs", "releases.md"), section, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		cmd := exec.Command("bash", "-e", "-c", y[m[2]:m[3]])
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "VERSION="+version)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	if out, err := check("v0.1.139", true); err != nil {
		t.Errorf("a tag with a section is refused: %v %s", err, out)
	}
	for version, held := range map[string]bool{"v0.1.13": true, "v0.1.141": true, "v0.1.139": false} {
		if out, err := check(version, held); err == nil || !strings.Contains(out, `docs/releases.md has no section "## `+version+`"`) {
			t.Errorf("%s without a section: %v %q", version, err, out)
		}
	}
}

func TestDocsSayHowFarBackIsSupported(t *testing.T) {
	for _, path := range []string{"docs/install.md", "docs/SPEC.md"} {
		doc := readDoc(t, path)
		if !regexp.MustCompile(`Going back one version is supported, unless the section of the newer version in \S+ says otherwise\.`).MatchString(doc) {
			t.Errorf("%s does not say that going back one version is supported", path)
		}
		if !strings.Contains(doc, "Going back further is not promised.") {
			t.Errorf("%s does not say that going back further is not promised", path)
		}
	}
}

func TestDocsSayReleasesAreOnMain(t *testing.T) {
	for _, path := range []string{"README.md", "docs/SPEC.md"} {
		doc := strings.ReplaceAll(readDoc(t, path), "`", "")
		if !strings.Contains(doc, "tag on the branch main, which releases are published from") {
			t.Errorf("%s does not say that a release tag is on the branch main", path)
		}
	}
}

func TestNoTrackedFileNamesTheRenamedBranch(t *testing.T) {
	list := exec.Command("git", "ls-files", "-z")
	list.Dir = filepath.Join("..", "..")
	out, err := list.Output()
	if err != nil {
		t.Fatalf("git ls-files: %v", err)
	}
	names := strings.Split(strings.Trim(string(out), "\x00"), "\x00")
	if len(names) < 100 {
		t.Fatalf("git ls-files lists only %d files", len(names))
	}
	renamed := regexp.MustCompile(`(?i)\b(?:origin|heads)/fresh\b|\bfresh\W+branch|\bbranch(?:es)?\b[^.]*\bfresh\b`)
	for _, name := range names {
		for i, line := range strings.Split(readDoc(t, name), "\n") {
			if renamed.MatchString(line) {
				t.Errorf("%s:%d names the renamed branch: %s", name, i+1, strings.TrimSpace(line))
			}
		}
	}
}
