package release

import (
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

const version = "v1.2.0"

const archiveName = "shipelle-v1.2.0-linux-amd64.oci.tar"

const image = "ghcr.io/orbelle/shipelle"

type world struct {
	t                  *testing.T
	repo, state, cache string
	env                []string
	commit             string
}

type record struct{ Commit, Version, SHA256, Digest string }

func newWorld(t *testing.T) *world {
	t.Helper()
	for _, tool := range []string{"bash", "git", "jq", "tar", "sha256sum"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not installed", tool)
		}
	}
	dir := t.TempDir()
	w := &world{t: t, repo: filepath.Join(dir, "repo"), state: filepath.Join(dir, "state"), cache: filepath.Join(dir, "cache")}
	bin := filepath.Join(dir, "bin")
	for _, d := range []string{w.repo, w.state, bin, filepath.Join(dir, "tmp")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"gh", "skopeo", "docker", "sleep"} {
		if err := os.Symlink(self, filepath.Join(bin, name)); err != nil {
			t.Fatal(err)
		}
	}
	w.env = []string{
		"PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH"),
		"HOME=" + dir, "TMPDIR=" + filepath.Join(dir, "tmp"), "XDG_CACHE_HOME=" + w.cache,
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=a", "GIT_AUTHOR_EMAIL=a@example.com", "GIT_COMMITTER_NAME=a", "GIT_COMMITTER_EMAIL=a@example.com",
		"STANDIN_STATE=" + w.state, "STANDIN_REPO=" + w.repo,
	}
	for _, path := range []string{"scripts", ".github"} {
		if err := os.CopyFS(filepath.Join(w.repo, path), os.DirFS(filepath.Join("..", "..", path))); err != nil {
			t.Fatal(err)
		}
	}
	w.write("Dockerfile", "FROM scratch\n")
	w.write("docs/releases.md", "# Releases\n\n## v1.2.0\n\n- New: `TWO`.\n\n## v1.1.0\n\n- New: `ONE`.\n")
	origin := filepath.Join(w.state, "origin.git")
	w.git("init", "-q", "--bare", "-b", "main", origin)
	w.git("init", "-q", "-b", "main")
	w.git("remote", "add", "origin", origin)
	for _, repo := range []string{origin, w.repo} {
		w.git("-C", repo, "config", "maintenance.auto", "false")
		w.git("-C", repo, "config", "gc.auto", "0")
	}
	w.commit = w.save()
	w.git("push", "-q", "origin", "main")
	return w
}

func (w *world) write(path, text string) {
	w.t.Helper()
	path = filepath.Join(w.repo, path)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) git(args ...string) string {
	w.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir, cmd.Env = w.repo, w.env
	out, err := cmd.CombinedOutput()
	if err != nil {
		w.t.Fatalf("git %q: %v %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (w *world) save() string {
	w.t.Helper()
	w.git("add", "-A")
	w.git("commit", "-q", "-m", "a change")
	return w.git("rev-parse", "HEAD")
}

func (w *world) run(env []string, script string, args ...string) (string, error) {
	w.t.Helper()
	cmd := exec.Command(filepath.Join(w.repo, "scripts", "release", script), args...)
	cmd.Dir, cmd.Env = w.t.TempDir(), append(slices.Clone(w.env), env...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func (w *world) must(script string, args ...string) string {
	w.t.Helper()
	out, err := w.run(nil, script, args...)
	if err != nil {
		w.t.Fatalf("%s %q: %v\n%s", script, args, err, out)
	}
	return out
}

func (w *world) refused(want, script string, args ...string) {
	w.t.Helper()
	out, err := w.run(nil, script, args...)
	if err == nil || !strings.Contains(out, want) {
		w.t.Errorf("%s %q: %v, want a refusal with %q:\n%s", script, args, err, want, out)
	}
}

func (w *world) buildDir() string { return filepath.Join(w.cache, "shipelle-release", w.commit) }

func (w *world) built() record {
	w.t.Helper()
	var r record
	if err := load(filepath.Join(w.buildDir(), "build.json"), &r); err != nil {
		w.t.Fatal(err)
	}
	return r
}

func (w *world) releases() map[string]*ghRelease {
	w.t.Helper()
	held := map[string]*ghRelease{}
	if err := load(filepath.Join(w.state, "releases.json"), &held); err != nil {
		w.t.Fatal(err)
	}
	return held
}

func (w *world) put(name string, v any) {
	w.t.Helper()
	if err := save(filepath.Join(w.state, name), v); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) registry(text string) {
	w.t.Helper()
	dir := filepath.Join(w.state, "registry")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, version), []byte(text), 0o644); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) pushed() string {
	b, err := os.ReadFile(filepath.Join(w.state, "registry", version))
	if err != nil {
		return ""
	}
	return string(b)
}

func (w *world) number(name string) int {
	b, _ := os.ReadFile(filepath.Join(w.state, name))
	n, _ := strconv.Atoi(string(b))
	return n
}

func (w *world) files(roots ...string) map[string]string {
	w.t.Helper()
	held := map[string]string{}
	for _, root := range roots {
		err := filepath.WalkDir(root, func(path string, e fs.DirEntry, err error) error {
			if err != nil || e.IsDir() || e.Name() == "calls" {
				return err
			}
			b, err := os.ReadFile(path)
			held[path] = string(b)
			return err
		})
		if err != nil && !os.IsNotExist(err) {
			w.t.Fatal(err)
		}
	}
	return held
}

func (w *world) checkPublished() {
	w.t.Helper()
	b := w.built()
	r := w.releases()[version]
	if r == nil || r.IsDraft {
		w.t.Fatalf("%s is not public: %+v", version, r)
	}
	if got := "sha256:" + sum([]byte(w.pushed())); got != b.Digest {
		w.t.Errorf("ghcr.io has %s, the build %s", got, b.Digest)
	}
	if want := "image: " + image + ":" + version + "@" + b.Digest + "\n\n## v1.2.0\n\n- New: `TWO`.\n"; r.Body != want {
		w.t.Errorf("the notes are %q, want %q", r.Body, want)
	}
	if r.Name != version || r.TargetCommitish != w.commit {
		w.t.Errorf("the release is %q at %s, want %s at %s", r.Name, r.TargetCommitish, version, w.commit)
	}
	if at := w.git("ls-remote", "origin", "refs/tags/"+version); !strings.HasPrefix(at, w.commit) {
		w.t.Errorf("the tag is %q, want it on %s", at, w.commit)
	}
	var got map[string]string
	if err := load(filepath.Join(w.state, "assets", version, "image.json"), &got); err != nil {
		w.t.Fatal(err)
	}
	if want := map[string]string{"image": image, "tag": version, "digest": b.Digest}; !maps.Equal(got, want) {
		w.t.Errorf("image.json holds %v, want %v", got, want)
	}
	if n := w.number("pushes"); n != 1 {
		w.t.Errorf("the image was pushed %d times", n)
	}
}

func TestBuildIsOfTheCommitAlone(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.write("Dockerfile", "FROM later\n")
	w.save()
	w.git("push", "-q", "origin", "main")
	w.write("Dockerfile", "FROM changed\n")
	w.write("untracked", "x")
	out := w.must("build.sh", w.commit)

	var context map[string]string
	var args []string
	if err := load(filepath.Join(w.state, "context.json"), &context); err != nil {
		t.Fatal(err)
	}
	if err := load(filepath.Join(w.state, "docker.json"), &args); err != nil {
		t.Fatal(err)
	}
	names := slices.Sorted(maps.Keys(context))
	want := strings.Split(w.git("ls-tree", "-r", "--name-only", w.commit), "\n")
	slices.Sort(want)
	if !slices.Equal(names, want) || context["Dockerfile"] != "FROM scratch\n" {
		t.Errorf("the image is built from %q with %q, want %q of the commit", names, context["Dockerfile"], want)
	}
	i := slices.Index(args, "--output")
	if i < 0 || !strings.HasPrefix(args[i+1], "type=oci,dest=") {
		t.Fatalf("docker %q writes no archive", args)
	}
	if got, want := slices.Delete(args, i, i+2), []string{
		"buildx", "build", "--platform", "linux/amd64", "--pull", "--no-cache", "--provenance=false", "--sbom=false",
		"--build-arg", "VERSION=" + version, "--build-arg", "COMMIT=" + w.commit,
		"--label", "org.opencontainers.image.source=https://github.com/orbelle/shipelle",
		"--label", "org.opencontainers.image.version=" + version,
		"--label", "org.opencontainers.image.revision=" + w.commit,
	}; !slices.Equal(got, want) {
		t.Errorf("docker runs with\n%q, want\n%q", got, want)
	}

	b := w.built()
	archive, err := os.ReadFile(filepath.Join(w.buildDir(), archiveName))
	if err != nil {
		t.Fatal(err)
	}
	if b.Commit != w.commit || b.Version != version || b.SHA256 != sum(archive) || !strings.HasPrefix(b.Digest, "sha256:") {
		t.Errorf("build.json holds %+v", b)
	}
	for _, want := range []string{filepath.Join(w.buildDir(), archiveName), b.SHA256, b.Digest} {
		if !strings.Contains(out, want) {
			t.Errorf("build.sh does not say %s: %s", want, out)
		}
	}
	w.must("build.sh", w.commit)
	if n := w.number("builds"); n != 1 || w.built() != b {
		t.Errorf("a whole build is built again: %d", n)
	}
}

func TestHalfABuildIsNotTaken(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	stops := filepath.Join(w.state, "docker-stops")
	if err := os.WriteFile(stops, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := w.run(nil, "build.sh", w.commit); err == nil {
		t.Fatalf("the build did not stop: %s", out)
	}
	w.refused("has no whole build", "publish.sh", w.commit)
	if err := os.Remove(stops); err != nil {
		t.Fatal(err)
	}
	w.must("build.sh", w.commit)
	first := w.built()

	for name, spoil := range map[string]func(string) error{
		"a cut archive": func(dir string) error { return os.Truncate(filepath.Join(dir, archiveName), 700) },
		"no archive":    func(dir string) error { return os.Remove(filepath.Join(dir, archiveName)) },
		"no record":     func(dir string) error { return os.Remove(filepath.Join(dir, "build.json")) },
		"another record": func(dir string) error {
			return save(filepath.Join(dir, "build.json"), map[string]string{"commit": strings.Repeat("a", 40)})
		},
	} {
		if err := spoil(w.buildDir()); err != nil {
			t.Fatal(err)
		}
		w.refused("has no whole build", "publish.sh", w.commit)
		w.must("build.sh", w.commit)
		if b := w.built(); b == first || b.Commit != w.commit {
			t.Errorf("%s is taken for a build: %+v", name, b)
		}
	}
	if len(w.releases()) != 0 {
		t.Errorf("a half build made a release: %v", w.releases())
	}
	w.must("publish.sh", w.commit)
	w.checkPublished()
}

func TestPublishMakesTheRelease(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.must("build.sh", w.commit)
	w.must("publish.sh", w.commit)
	w.checkPublished()
	before := w.files(w.state)
	if out := w.must("publish.sh", w.commit); !strings.Contains(out, "already public") {
		t.Errorf("a second publish says %q", out)
	}
	if !maps.Equal(before, w.files(w.state)) {
		t.Error("a second publish changed something")
	}
}

func TestAStoppedPublishGoesOn(t *testing.T) {
	ready := func(t *testing.T) *world {
		w := newWorld(t)
		w.must("build.sh", w.commit)
		if err := os.Remove(filepath.Join(w.state, "calls")); err != nil {
			t.Fatal(err)
		}
		return w
	}
	whole := ready(t)
	whole.must("publish.sh", whole.commit)
	calls := whole.number("calls")
	if calls < 9 {
		t.Fatalf("a whole publish makes only %d calls", calls)
	}
	for call := 1; call <= calls; call++ {
		for _, mode := range []string{"", "+"} {
			stop := strconv.Itoa(call) + mode
			t.Run(stop, func(t *testing.T) {
				t.Parallel()
				w := ready(t)
				if out, err := w.run([]string{"STANDIN_STOP=" + stop}, "publish.sh", w.commit); err == nil {
					t.Fatalf("it did not stop: %s", out)
				}
				w.must("publish.sh", w.commit)
				w.checkPublished()
			})
		}
	}
}

func TestAFailedRunIsNotMadePublicAndIsStartedAgain(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.must("build.sh", w.commit)
	broken := filepath.Join(w.state, "registry-error")
	if err := os.WriteFile(broken, []byte("connection refused"), 0o644); err != nil {
		t.Fatal(err)
	}
	w.refused("image.yml ended as failure: https://github.example/runs/1", "publish.sh", w.commit)
	if r := w.releases()[version]; r == nil || !r.IsDraft || w.pushed() != "" {
		t.Fatalf("after a failed run: %+v, pushed %q", r, w.pushed())
	}
	if err := os.Remove(broken); err != nil {
		t.Fatal(err)
	}
	w.must("publish.sh", w.commit)
	w.checkPublished()
}

func TestPublishReplacesNothing(t *testing.T) {
	other := strings.Repeat("b", 40)
	for name, c := range map[string]struct {
		want string
		set  func(*world)
	}{
		"a tag on another commit": {"the tag v1.2.0 is on ", func(w *world) {
			w.write("later", "x")
			w.git("push", "-q", "origin", w.save()+":refs/tags/"+version)
		}},
		"an annotated tag on another commit": {"the tag v1.2.0 is on ", func(w *world) {
			w.write("later", "x")
			w.save()
			w.git("tag", "-a", "-m", "x", version)
			w.git("push", "-q", "origin", version)
		}},
		"a draft of another commit": {"a draft of v1.2.0 is for " + other, func(w *world) {
			w.put("releases.json", map[string]*ghRelease{version: {IsDraft: true, TargetCommitish: other}})
		}},
		"a public release": {"already public with another image", func(w *world) {
			w.put("releases.json", map[string]*ghRelease{version: {TargetCommitish: "main", Body: "image: " + image + ":" + version + "@" + digest + "\n"}})
		}},
		"a pushed image": {"image.yml ended as failure", func(w *world) { w.registry("another image") }},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			w.must("build.sh", w.commit)
			c.set(w)
			before, tags := w.files(w.state), w.git("ls-remote", "origin")
			w.refused(c.want, "publish.sh", w.commit)
			w.refused(c.want, "publish.sh", w.commit)
			if tags != w.git("ls-remote", "origin") {
				t.Error("a tag changed")
			}
			if name == "a pushed image" {
				if r := w.releases()[version]; w.pushed() != "another image" || !r.IsDraft {
					t.Errorf("the image is %q, the release %+v", w.pushed(), r)
				}
				return
			}
			if !maps.Equal(before, w.files(w.state)) {
				t.Error("a refused publish changed something")
			}
		})
	}
}

func TestOnlyACommitOfMainWithASectionIsReleased(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.write("docs/releases.md", "# Releases\n\n## Next\n\nx\n\n## v1.2.0\n\nx\n")
	noVersion := w.save()
	w.write("docs/releases.md", "# Releases\n")
	noSection := w.save()
	w.git("push", "-q", "origin", "main")
	w.git("checkout", "-q", "-b", "side", w.commit)
	w.write("side", "x")
	side := w.save()
	before := w.files(w.state, w.cache)
	for _, script := range []string{"build.sh", "publish.sh"} {
		w.refused(side+" is not on main", script, side)
		w.refused("is not on main", script, strings.Repeat("a", 40))
		w.refused("no section vX.Y.Z at its top", script, noVersion)
		w.refused("no section vX.Y.Z at its top", script, noSection)
		w.refused("not a full commit", script, "main")
		w.refused("not a full commit", script, w.commit[:12])
	}
	if after := w.files(w.state, w.cache); !maps.Equal(before, after) {
		t.Errorf("a refusal changed something: %q", slices.Sorted(maps.Keys(after)))
	}
}

func TestPushTakesOnlyTheArchiveItWasStartedWith(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.env = append(w.env, "GH_TOKEN=standin-token", "GITHUB_ACTOR=someone")
	w.must("build.sh", w.commit)
	b := w.built()
	archive, err := os.ReadFile(filepath.Join(w.buildDir(), archiveName))
	if err != nil {
		t.Fatal(err)
	}
	assets := filepath.Join(w.state, "assets", version)
	if err := os.MkdirAll(assets, 0o755); err != nil {
		t.Fatal(err)
	}
	draft := func(b []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(assets, archiveName), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	draft(archive)

	w.put("releases.json", map[string]*ghRelease{version: {}})
	w.refused("is not a draft", "push.sh", version, b.SHA256, b.Digest)
	w.put("releases.json", map[string]*ghRelease{version: {IsDraft: true}})
	w.refused("not a release tag", "push.sh", "latest", b.SHA256, b.Digest)
	w.refused("the sha256 of the archive is", "push.sh", version, strings.Repeat("a", 64), b.Digest)
	w.refused("the digest of the archive is", "push.sh", version, b.SHA256, digest)

	forged := filepath.Join(t.TempDir(), "forged")
	if err := writeArchive(forged,
		[2]string{"blobs/sha256/" + strings.TrimPrefix(b.Digest, "sha256:"), "another manifest"},
		[2]string{"index.json", `{"manifests":[{"digest":"` + b.Digest + `"}]}`}); err != nil {
		t.Fatal(err)
	}
	text, err := os.ReadFile(forged)
	if err != nil {
		t.Fatal(err)
	}
	draft(text)
	w.refused("is not one whole image", "push.sh", version, sum(text), b.Digest)
	draft(archive)

	broken := filepath.Join(w.state, "registry-error")
	if err := os.WriteFile(broken, []byte("lookup ghcr.io: host not found"), 0o644); err != nil {
		t.Fatal(err)
	}
	w.refused("could not tell whether", "push.sh", version, b.SHA256, b.Digest)
	if err := os.Remove(broken); err != nil {
		t.Fatal(err)
	}
	if w.number("pushes") != 0 {
		t.Fatal("a refused archive is pushed")
	}

	w.registry("another image")
	w.refused("already exists as sha256:"+sum([]byte("another image")), "push.sh", version, b.SHA256, b.Digest)
	if w.pushed() != "another image" {
		t.Fatal("a pushed image is replaced")
	}
	if err := os.Remove(filepath.Join(w.state, "registry", version)); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if out := w.must("push.sh", version, b.SHA256, b.Digest); strings.Contains(out, "standin-token") {
			t.Error("the token is printed")
		}
	}
	if n := w.number("pushes"); n != 1 || "sha256:"+sum([]byte(w.pushed())) != b.Digest {
		t.Errorf("pushed %d times, as %q", n, w.pushed())
	}
}

func readWorkflow(t *testing.T) string {
	t.Helper()
	return readDoc(t, ".github/workflows/image.yml")
}

func TestWorkflowOnlyPushesAndOnlyWhenStarted(t *testing.T) {
	y := readWorkflow(t)
	_, on, _ := strings.Cut(y, "\non:\n")
	on, _, _ = strings.Cut(on, "\n\n")
	if events := regexp.MustCompile(`(?m)^  (\S+):`).FindAllString(on, -1); !slices.Equal(events, []string{"  workflow_dispatch:"}) {
		t.Errorf("image.yml is started by %q, want workflow_dispatch alone", events)
	}
	if runs := regexp.MustCompile(`(?m)^ +(?:- )?run: .*$`).FindAllString(y, -1); !slices.Equal(runs, []string{`        run: scripts/release/push.sh "$TAG" "$SHA256" "$DIGEST"`}) {
		t.Errorf("image.yml runs %q, want push.sh alone", runs)
	}
	for _, want := range []string{
		"run-name: image ${{ inputs.tag }} ${{ inputs.sha256 }}\n",
		"TAG: ${{ inputs.tag }}\n", "SHA256: ${{ inputs.sha256 }}\n", "DIGEST: ${{ inputs.digest }}\n",
		"GH_TOKEN: ${{ secrets.GITHUB_TOKEN }}\n", "GH_REPO: ${{ github.repository }}\n",
	} {
		if !strings.Contains(y, want) {
			t.Errorf("image.yml lacks %q", want)
		}
	}
	for _, m := range regexp.MustCompile(`secrets\.[A-Za-z_]+`).FindAllString(y, -1) {
		if m != "secrets.GITHUB_TOKEN" {
			t.Errorf("image.yml reads %s; only the job's GITHUB_TOKEN is allowed", m)
		}
	}
	perms := regexp.MustCompile(`(?m)^permissions:\n((?:  .*\n)+)`).FindStringSubmatch(y)
	if perms == nil || strings.TrimSpace(perms[1]) != "contents: write\n  packages: write" {
		t.Errorf("image.yml's permissions are not exactly contents: write and packages: write: %q", perms)
	}
}

func TestDocsSayHowAReleaseIsMade(t *testing.T) {
	for path, wants := range map[string][]string{
		"README.md":    {"scripts/release/build.sh <commit>", "scripts/release/publish.sh <commit>", "GitHub builds nothing"},
		"docs/SPEC.md": {"The image is built on a machine", "GitHub builds nothing"},
	} {
		doc := readDoc(t, path)
		for _, want := range wants {
			if !strings.Contains(doc, want) {
				t.Errorf("%s lacks %q", path, want)
			}
		}
		if strings.Contains(doc, "The tag runs") {
			t.Errorf("%s says that a tag builds the image", path)
		}
	}
}
