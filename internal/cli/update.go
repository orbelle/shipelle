package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

type updateResult struct {
	Path            string `json:"path"`
	Current         string `json:"current"`
	Server          string `json:"server"`
	UpdateAvailable bool   `json:"update_available"`
	Updated         bool   `json:"updated"`
}

type downloadIndex struct {
	Version string `json:"version"`
	Files   []struct {
		Name   string `json:"name"`
		SHA256 string `json:"sha256"`
		URL    string `json:"url"`
	} `json:"files"`
}

func platformFile() string {
	name := "shipelle-" + runtime.GOOS + "-" + runtime.GOARCH
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return name
}

func sameVersion(a, b string) bool {
	return strings.TrimPrefix(a, "v") == strings.TrimPrefix(b, "v")
}

func updateCmd(d deps, args []string, stdout, stderr io.Writer) int {
	var check *bool
	fs, envName, asJSON, err := readFlags("update", args, func(fs *flag.FlagSet) {
		check = fs.Bool("check", false, "only report whether the shipelle server has another version; change nothing")
	})
	if err != nil || fs.NArg() != 0 {
		fmt.Fprintln(stderr, "shipelle: usage: shipelle update [--check] [--env NAME] [--json]")
		return 2
	}
	e, err := d.environment(*envName)
	if err == nil && e.name != "" {
		e, err = d.identify(e)
	}
	server := e.server
	if err != nil {
		fmt.Fprintf(stderr, "shipelle: %v\n", err)
		return exitFor(err)
	}
	install := "curl -fsSL " + server + "/download/install.sh | bash -s -- --from " + server
	fail := func(format string, a ...any) int {
		fmt.Fprintf(stderr, "shipelle: update: "+format+"; the installed shipelle is unchanged\n", a...)
		return 1
	}
	exe := d.executable
	if exe == nil {
		exe = os.Executable
	}
	path, err := exe()
	if err == nil {
		path, err = filepath.EvalSymlinks(path)
	}
	if err != nil {
		return fail("cannot find the running shipelle: %v", err)
	}
	hc := d.http
	if hc == nil {
		hc = http.DefaultClient
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	var idx downloadIndex
	if err := getJSON(ctx, hc, server+"/download/", &idx); err != nil {
		return fail("cannot read %s/download/: %v", server, err)
	}
	if idx.Version == "" {
		return fail("%s/download/ names no version", server)
	}
	res := updateResult{Path: path, Current: Version, Server: idx.Version, UpdateAvailable: !sameVersion(Version, idx.Version)}
	report := func() int {
		if *asJSON {
			printJSON(stdout, res)
			return 0
		}
		switch {
		case res.Updated:
			fmt.Fprintf(stdout, "updated shipelle %s -> %s (%s)\n", res.Current, res.Server, res.Path)
		case !res.UpdateAvailable:
			fmt.Fprintf(stdout, "shipelle %s is current with the shipelle server (%s)\n", res.Current, res.Path)
		default:
			fmt.Fprintf(stdout, "shipelle %s, the shipelle server runs %s: shipelle update installs it (%s)\n", res.Current, res.Server, res.Path)
		}
		return 0
	}
	if !res.UpdateAvailable || *check {
		return report()
	}
	name := platformFile()
	var want, rel string
	for _, f := range idx.Files {
		if f.Name == name {
			want, rel = strings.ToLower(f.SHA256), f.URL
		}
	}
	if want == "" || rel == "" {
		return fail("%s serves no %s for this machine", server, name)
	}
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".shipelle-update-*")
	if err != nil {
		return fail("cannot write %s (%v): install with %s", dir, err, install)
	}
	tmpName := tmp.Name()
	keep := false
	defer func() {
		if !keep {
			_ = os.Remove(tmpName)
		}
	}()
	got, err := download(ctx, hc, server+rel, tmp)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fail("download of %s failed: %v", name, err)
	}
	if got != want {
		return fail("checksum mismatch for %s: the shipelle server lists sha256 %s, the download is %s", name, want, got)
	}
	if err := os.Chmod(tmpName, 0o755); err != nil {
		return fail("cannot write %s (%v): install with %s", path, err, install)
	}
	if err := replaceBinary(tmpName, path); err != nil {
		return fail("cannot replace %s (%v): install with %s", path, err, install)
	}
	keep = true
	res.Updated = true
	return report()
}

func replaceBinary(src, dst string) error {
	if runtime.GOOS != "windows" {
		return os.Rename(src, dst)
	}
	old := dst + ".old"
	_ = os.Remove(old)
	if err := os.Rename(dst, old); err != nil {
		return err
	}
	if err := os.Rename(src, dst); err != nil {
		_ = os.Rename(old, dst)
		return err
	}
	return nil
}

func getJSON(ctx context.Context, hc *http.Client, url string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(out); err != nil {
		return errors.New("unreadable answer")
	}
	return nil
}

func download(ctx context.Context, hc *http.Client, url string, w io.Writer) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	resp, err := hc.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(w, h), resp.Body); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
