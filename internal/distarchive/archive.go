package distarchive

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

const (
	sumsFile = "SHA256SUMS"
	maxFile  = 64 << 20
)

var (
	versionName = regexp.MustCompile(`^v(\d+)\.(\d+)\.(\d+)$`)
	binaryName  = regexp.MustCompile(`^shipelle-[a-z0-9]+-[a-z0-9]+(\.exe)?$`)
	sumName     = regexp.MustCompile(`^[0-9a-f]{64}$`)
	errNotFound = errors.New("not found")
)

type index struct {
	Version  string   `json:"version"`
	Versions []string `json:"versions"`
}

func Archive(ctx context.Context, c *http.Client, from, own string, keep int, out string) ([]string, error) {
	u, err := url.Parse(from)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return nil, fmt.Errorf("archive origin must be an http(s) URL, not %q", from)
	}
	from = strings.TrimRight(from, "/")
	if keep < 0 {
		return nil, fmt.Errorf("keep must not be negative: %d", keep)
	}
	var idx index
	b, _, err := get(ctx, c, from+"/download/", 1<<20)
	if err != nil {
		return nil, fmt.Errorf("reading %s/download/: %w", from, err)
	}
	if err := json.Unmarshal(b, &idx); err != nil {
		return nil, fmt.Errorf("reading %s/download/: %w", from, err)
	}
	if !versionName.MatchString(idx.Version) {
		return nil, fmt.Errorf("%s/download/ names no release version: %q", from, idx.Version)
	}
	versions := Choose(append([]string{idx.Version}, idx.Versions...), own, keep)
	for _, v := range versions {
		if err := archiveVersion(ctx, c, from, v, v == idx.Version, out); err != nil {
			return nil, fmt.Errorf("shipelle %s: %w", v, err)
		}
	}
	return versions, nil
}

func Choose(versions []string, own string, keep int) []string {
	seen := map[string]bool{}
	var out []string
	for _, v := range versions {
		if !versionName.MatchString(v) || v == own || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return newer(out[i], out[j]) })
	if len(out) > keep {
		out = out[:keep]
	}
	return out
}

func newer(a, b string) bool {
	ka, kb := key(a), key(b)
	for i := range ka {
		if ka[i] != kb[i] {
			return ka[i] > kb[i]
		}
	}
	return false
}

func key(v string) [3]int {
	var k [3]int
	m := versionName.FindStringSubmatch(v)
	for i := range k {
		k[i], _ = strconv.Atoi(m[i+1])
	}
	return k
}

func archiveVersion(ctx context.Context, c *http.Client, from, v string, live bool, out string) error {
	base := from + "/download/" + v + "/"
	sums, _, err := get(ctx, c, base+sumsFile, 1<<20)
	if errors.Is(err, errNotFound) && live {
		base = from + "/download/"
		var served string
		sums, served, err = get(ctx, c, base+sumsFile, 1<<20)
		if err == nil && served != "" && served != v {
			return fmt.Errorf("%s serves %s now, not %s", from, served, v)
		}
	}
	if err != nil {
		return fmt.Errorf("%s: %w", sumsFile, err)
	}
	want, err := parseSums(sums)
	if err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(out, "."+v+"-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	for _, name := range sortedNames(want) {
		body, _, err := get(ctx, c, base+name, maxFile)
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		h := sha256.Sum256(body)
		if got := hex.EncodeToString(h[:]); got != want[name] {
			return fmt.Errorf("%s: sha256 %s does not match %s", name, got, want[name])
		}
		if err := os.WriteFile(filepath.Join(tmp, name), body, 0o644); err != nil {
			return err
		}
	}
	if err := os.WriteFile(filepath.Join(tmp, sumsFile), sums, 0o644); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o755); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(out, v))
}

func parseSums(b []byte) (map[string]string, error) {
	want := map[string]string{}
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		f := strings.Fields(line)
		if len(f) != 2 {
			return nil, fmt.Errorf("%s line %q is not \"<sha256>  <file>\"", sumsFile, line)
		}
		name := strings.TrimPrefix(f[1], "*")
		if !sumName.MatchString(f[0]) || !binaryName.MatchString(name) {
			return nil, fmt.Errorf("%s line %q names no shipelle binary", sumsFile, line)
		}
		want[name] = f[0]
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if len(want) == 0 {
		return nil, fmt.Errorf("%s lists no files", sumsFile)
	}
	return want, nil
}

func sortedNames(m map[string]string) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func get(ctx context.Context, c *http.Client, u string, limit int64) ([]byte, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, "", err
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, "", errNotFound
	}
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("%s answered %d", u, resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, "", err
	}
	if int64(len(b)) > limit {
		return nil, "", fmt.Errorf("%s is over %d bytes", u, limit)
	}
	return b, resp.Header.Get("X-Shipelle-Version"), nil
}
