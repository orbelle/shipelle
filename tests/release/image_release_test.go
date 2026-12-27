package release

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const script = "../../scripts/image-release.sh"

const releases = "testdata/releases.md"

var digest = "sha256:" + strings.Repeat("0123456789abcdef", 4)

func notes(t *testing.T, args ...string) (string, error) {
	t.Helper()
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not installed")
	}
	dir := t.TempDir()
	out := filepath.Join(dir, "release")
	if _, err := exec.Command("bash", append([]string{script}, append(args, releases, out)...)...).Output(); err != nil {
		if _, serr := os.Stat(out); serr == nil {
			t.Errorf("%q: wrote %s on a refusal", args, out)
		}
		return "", err
	}
	b, err := os.ReadFile(filepath.Join(out, "notes.md"))
	if err != nil {
		t.Fatal(err)
	}
	j, err := os.ReadFile(filepath.Join(out, "image.json"))
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]string
	if err := json.Unmarshal(j, &got); err != nil {
		t.Fatalf("image.json is not JSON: %v %s", err, j)
	}
	want := map[string]string{"image": args[1], "tag": args[0], "digest": args[2]}
	if len(got) != len(want) {
		t.Errorf("image.json holds %v, want %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("image.json %s is %q, want %q", k, got[k], v)
		}
	}
	return string(b), nil
}

func TestNotesCarryTheReleaseLine(t *testing.T) {
	for _, image := range []string{"ghcr.io/orbelle/shipelle", "ghcr.io/orbelle/shipelle"} {
		out, err := notes(t, "v0.1.139", image, digest)
		if err != nil {
			t.Fatalf("%s: %v", image, err)
		}
		want := "image: " + image + ":v0.1.139@" + digest + "\n\n## v0.1.139\n\n### Settings\n\n- New: `ONE`.\n"
		if out != want {
			t.Errorf("notes are %q, want %q", out, want)
		}
		if !regexp.MustCompile(`^image: ghcr\.io/[a-z0-9-]+/[a-z0-9._-]+:v[0-9]+\.[0-9]+\.[0-9]+@sha256:[0-9a-f]{64}\n`).MatchString(out) {
			t.Errorf("notes %q do not hold the contract's release line", out)
		}
	}
}

func TestNotesRefuseWhatTheContractDoesNot(t *testing.T) {
	cases := map[string][]string{
		"short tag":        {"v0.1", "ghcr.io/orbelle/shipelle", digest},
		"no v":             {"0.1.139", "ghcr.io/orbelle/shipelle", digest},
		"prerelease":       {"v0.1.139-rc1", "ghcr.io/orbelle/shipelle", digest},
		"latest":           {"latest", "ghcr.io/orbelle/shipelle", digest},
		"other registry":   {"v0.1.139", "exampleacr.azurecr.io/shipelle", digest},
		"upper case":       {"v0.1.139", "ghcr.io/orbelle/SHIPELLE", digest},
		"no repository":    {"v0.1.139", "ghcr.io/orbelle", digest},
		"tagged image":     {"v0.1.139", "ghcr.io/orbelle/shipelle:v0.1.139", digest},
		"short digest":     {"v0.1.139", "ghcr.io/orbelle/shipelle", "sha256:abc"},
		"upper digest":     {"v0.1.139", "ghcr.io/orbelle/shipelle", strings.ToUpper(digest)},
		"no digest prefix": {"v0.1.139", "ghcr.io/orbelle/shipelle", strings.TrimPrefix(digest, "sha256:")},
		"no section":       {"v0.1.13", "ghcr.io/orbelle/shipelle", digest},
		"missing argument": {"v0.1.139", "ghcr.io/orbelle/shipelle"},
	}
	for name, args := range cases {
		out, err := notes(t, args...)
		if err == nil {
			t.Errorf("%s: accepted %q and wrote %q", name, args, out)
		}
		if out != "" {
			t.Errorf("%s: wrote %q on a refusal", name, out)
		}
	}
}
