package release

import (
	"archive/tar"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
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

func TestMain(m *testing.M) {
	name := filepath.Base(os.Args[0])
	standin, ok := map[string]func(string, []string) error{"gh": gh, "skopeo": skopeo, "docker": docker, "sleep": func(string, []string) error { return nil }}[name]
	if !ok {
		os.Exit(m.Run())
	}
	state := os.Getenv("STANDIN_STATE")
	stop := os.Getenv("STANDIN_STOP")
	at, after := strings.CutSuffix(stop, "+")
	calls := 0
	if os.Getenv("STANDIN_WORK") == "" {
		calls = count(filepath.Join(state, "calls"))
	}
	if stop != "" && at == strconv.Itoa(calls) && !after {
		syscall.Kill(0, syscall.SIGKILL)
	}
	err := standin(state, os.Args[1:])
	if stop != "" && at == strconv.Itoa(calls) {
		syscall.Kill(0, syscall.SIGKILL)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

func count(path string) int {
	b, _ := os.ReadFile(path)
	n, _ := strconv.Atoi(string(b))
	n++
	if err := os.WriteFile(path, []byte(strconv.Itoa(n)), 0o644); err != nil {
		panic(err)
	}
	return n
}

func sum(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }

type asset struct {
	Name   string `json:"name"`
	Digest string `json:"digest"`
}

type ghRelease struct {
	IsDraft         bool    `json:"isDraft"`
	TargetCommitish string  `json:"targetCommitish"`
	Name            string  `json:"name"`
	Body            string  `json:"body"`
	Assets          []asset `json:"assets"`
}

type ghRun struct {
	DatabaseID   int    `json:"databaseId"`
	Status       string `json:"status"`
	Conclusion   string `json:"conclusion"`
	URL          string `json:"url"`
	DisplayTitle string `json:"displayTitle"`
	Tag          string `json:"tag"`
	SHA256       string `json:"sha256"`
	Digest       string `json:"digest"`
}

func load(path string, v any) error {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

func save(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o644)
}

func flag(args []string, name string) string {
	for i, a := range args {
		if a == name && i+1 < len(args) {
			return args[i+1]
		}
		if v, ok := strings.CutPrefix(a, name+"="); ok {
			return v
		}
	}
	return ""
}

func gh(state string, args []string) error {
	if len(args) < 2 {
		return fmt.Errorf("the stand-in for gh does not know %q", args)
	}
	releasesFile, runsFile := filepath.Join(state, "releases.json"), filepath.Join(state, "runs.json")
	held := map[string]*ghRelease{}
	runs := []*ghRun{}
	if err := errors.Join(load(releasesFile, &held), load(runsFile, &runs)); err != nil {
		return err
	}
	command := args[0] + " " + args[1]
	if command == "run list" {
		for _, r := range runs {
			switch r.Status {
			case "queued":
				r.Status = "in_progress"
			case "in_progress":
				r.Status, r.Conclusion = "completed", "success"
				if err := work(state, r); err != nil {
					r.Conclusion = "failure"
				}
			}
		}
		if err := save(runsFile, runs); err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(runs)
	}
	if command == "workflow run" {
		if args[2] != "image.yml" || flag(args, "--ref") != "main" {
			return fmt.Errorf("another workflow: %q", args)
		}
		r := &ghRun{DatabaseID: len(runs) + 1, Status: "queued"}
		for _, a := range args {
			k, v, _ := strings.Cut(a, "=")
			switch k {
			case "tag":
				r.Tag = v
			case "sha256":
				r.SHA256 = v
			case "digest":
				r.Digest = v
			}
		}
		r.URL = fmt.Sprintf("https://github.example/runs/%d", r.DatabaseID)
		r.DisplayTitle = "image " + r.Tag + " " + r.SHA256
		return save(runsFile, append(runs, r))
	}
	tag := args[2]
	files := filepath.Join(state, "assets", tag)
	r := held[tag]
	if command == "release create" {
		if r != nil || !slices.Contains(args, "--draft") {
			return fmt.Errorf("a second release or one that is no draft: %q", args)
		}
		body, err := os.ReadFile(flag(args, "--notes-file"))
		if err != nil {
			return err
		}
		held[tag] = &ghRelease{IsDraft: true, TargetCommitish: flag(args, "--target"), Name: flag(args, "--title"), Body: string(body)}
		return save(releasesFile, held)
	}
	if r == nil {
		return errors.New("release not found")
	}
	switch command {
	case "release view":
		return json.NewEncoder(os.Stdout).Encode(r)
	case "release upload":
		if !r.IsDraft {
			return errors.New("a public release is changed")
		}
		b, err := os.ReadFile(args[3])
		if err != nil {
			return err
		}
		name := filepath.Base(args[3])
		r.Assets = slices.DeleteFunc(r.Assets, func(a asset) bool { return a.Name == name })
		r.Assets = append(r.Assets, asset{name, "sha256:" + sum(b)})
		if err := errors.Join(os.MkdirAll(files, 0o755), os.WriteFile(filepath.Join(files, name), b, 0o644)); err != nil {
			return err
		}
		return save(releasesFile, held)
	case "release download":
		name := flag(args, "--pattern")
		b, err := os.ReadFile(filepath.Join(files, name))
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(flag(args, "--dir"), name), b, 0o644)
	case "release edit":
		if !r.IsDraft || flag(args, "--draft") != "false" {
			return fmt.Errorf("a public release is changed: %q", args)
		}
		if _, err := os.Stat(filepath.Join(state, "registry", tag)); err != nil {
			return errors.New("the release is made public before its image is pushed")
		}
		body, err := os.ReadFile(flag(args, "--notes-file"))
		if err != nil {
			return err
		}
		origin := filepath.Join(state, "origin.git")
		if exec.Command("git", "-C", origin, "rev-parse", "-q", "--verify", "refs/tags/"+tag).Run() != nil {
			if out, err := exec.Command("git", "-C", origin, "update-ref", "refs/tags/"+tag, r.TargetCommitish).CombinedOutput(); err != nil {
				return fmt.Errorf("%w: %s", err, out)
			}
		}
		r.IsDraft, r.Body = false, string(body)
		return save(releasesFile, held)
	}
	return fmt.Errorf("the stand-in for gh does not know %q", args)
}

func work(state string, r *ghRun) error {
	repo := os.Getenv("STANDIN_REPO")
	y, err := os.ReadFile(filepath.Join(repo, ".github", "workflows", "image.yml"))
	if err != nil {
		return err
	}
	m := regexp.MustCompile(`(?m)^        run: (.*)$`).FindSubmatch(y)
	if m == nil {
		return errors.New("image.yml runs nothing")
	}
	cmd := exec.Command("bash", "-e", "-c", string(m[1]))
	cmd.Dir = repo
	cmd.Env = append(os.Environ(), "STANDIN_WORK=1", "GH_TOKEN=standin-token", "GITHUB_ACTOR=someone", "TAG="+r.Tag, "SHA256="+r.SHA256, "DIGEST="+r.Digest)
	out, err := cmd.CombinedOutput()
	return errors.Join(err, os.WriteFile(filepath.Join(state, fmt.Sprintf("run-%d.log", r.DatabaseID)), out, 0o644))
}

func inArchive(path, name string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	for r := tar.NewReader(f); ; {
		h, err := r.Next()
		if err != nil {
			return nil, fmt.Errorf("%s in %s: %w", name, path, err)
		}
		if h.Name == name {
			return io.ReadAll(r)
		}
	}
}

func skopeo(state string, args []string) error {
	last := args[len(args)-1]
	file := filepath.Join(state, "registry", last[strings.LastIndex(last, ":")+1:])
	switch args[0] {
	case "login":
		token, err := io.ReadAll(os.Stdin)
		if err != nil || string(token) != "standin-token" {
			return errors.New("no token on stdin")
		}
		return nil
	case "inspect":
		if b, err := os.ReadFile(filepath.Join(state, "registry-error")); err == nil {
			return errors.New(string(b))
		}
		b, err := os.ReadFile(file)
		if err != nil {
			return errors.New("reading manifest: manifest unknown")
		}
		_, err = os.Stdout.Write(b)
		return err
	case "copy":
		if !slices.Contains(args, "--preserve-digests") || !strings.HasPrefix(last, "docker://ghcr.io/orbelle/shipelle:v") {
			return fmt.Errorf("another copy: %q", args)
		}
		archive := strings.TrimPrefix(args[len(args)-2], "oci-archive:")
		b, err := inArchive(archive, "index.json")
		if err != nil {
			return err
		}
		var index struct{ Manifests []struct{ Digest string } }
		if err := json.Unmarshal(b, &index); err != nil {
			return err
		}
		manifest, err := inArchive(archive, "blobs/sha256/"+strings.TrimPrefix(index.Manifests[0].Digest, "sha256:"))
		if err != nil {
			return err
		}
		count(filepath.Join(state, "pushes"))
		return errors.Join(os.MkdirAll(filepath.Dir(file), 0o755), os.WriteFile(file, manifest, 0o644))
	}
	return fmt.Errorf("the stand-in for skopeo does not know %q", args)
}

func writeArchive(path string, files ...[2]string) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	w := tar.NewWriter(f)
	for _, file := range files {
		if err := w.WriteHeader(&tar.Header{Name: file[0], Mode: 0o644, Size: int64(len(file[1]))}); err != nil {
			return err
		}
		if _, err := io.WriteString(w, file[1]); err != nil {
			return err
		}
	}
	return errors.Join(w.Close(), f.Close())
}

func docker(state string, args []string) error {
	n := count(filepath.Join(state, "builds"))
	context := args[len(args)-1]
	seen := map[string]string{}
	err := filepath.WalkDir(context, func(path string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		b, err := os.ReadFile(path)
		name, _ := filepath.Rel(context, path)
		seen[name] = string(b)
		return err
	})
	if err := errors.Join(err, save(filepath.Join(state, "context.json"), seen), save(filepath.Join(state, "docker.json"), args[:len(args)-1])); err != nil {
		return err
	}
	_, dest, _ := strings.Cut(flag(args, "--output"), "dest=")
	if _, err := os.Stat(filepath.Join(state, "docker-stops")); err == nil {
		if err := os.WriteFile(dest, []byte("half"), 0o644); err != nil {
			return err
		}
		syscall.Kill(0, syscall.SIGKILL)
	}
	manifest := fmt.Sprintf(`{"schemaVersion":2,"build":%d}`, n)
	return writeArchive(dest,
		[2]string{"blobs/sha256/" + sum([]byte(manifest)), manifest},
		[2]string{"index.json", `{"manifests":[{"digest":"sha256:` + sum([]byte(manifest)) + `"}]}`})
}
