package server

import (
	"bufio"
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	sumsFile    = "SHA256SUMS"
	installFile = "install.sh"
)

var versionName = regexp.MustCompile(`^v(\d+)\.(\d+)\.(\d+)$`)

type distFile struct {
	Name   string `json:"name"`
	SHA256 string `json:"sha256"`
	URL    string `json:"url"`
}

func readSums(dir, urlPrefix string) ([]distFile, error) {
	b, err := os.ReadFile(filepath.Join(dir, sumsFile))
	if err != nil {
		return nil, err
	}
	var files []distFile
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) != 2 {
			continue
		}
		name := strings.TrimPrefix(f[1], "*")
		if name == "" || name != filepath.Base(name) || strings.ContainsAny(name, "/\\") || name == "." || name == ".." {
			continue
		}
		files = append(files, distFile{Name: name, SHA256: f[0], URL: urlPrefix + name})
	}
	return files, sc.Err()
}

func (s *Server) distFiles() ([]distFile, error) {
	return readSums(s.Dist, "/download/")
}

func versionKey(v string) [3]int {
	var k [3]int
	m := versionName.FindStringSubmatch(v)
	if m == nil {
		return k
	}
	for i := range k {
		k[i], _ = strconv.Atoi(m[i+1])
	}
	return k
}

func newerFirst(vs []string) {
	sort.Slice(vs, func(i, j int) bool {
		a, b := versionKey(vs[i]), versionKey(vs[j])
		for k := range a {
			if a[k] != b[k] {
				return a[k] > b[k]
			}
		}
		return vs[i] > vs[j]
	})
}

func (s *Server) versionDir(v string) (string, bool) {
	if !versionName.MatchString(v) {
		return "", false
	}
	dir := filepath.Join(s.Dist, v)
	if v == s.Version {
		dir = s.Dist
	}
	info, err := os.Stat(filepath.Join(dir, sumsFile))
	if err != nil || !info.Mode().IsRegular() {
		return "", false
	}
	return dir, true
}

func (s *Server) servedVersions() []string {
	var out []string
	if _, ok := s.versionDir(s.Version); ok {
		out = append(out, s.Version)
	}
	entries, _ := os.ReadDir(s.Dist)
	for _, e := range entries {
		if !e.IsDir() || e.Name() == s.Version {
			continue
		}
		if _, ok := s.versionDir(e.Name()); ok {
			out = append(out, e.Name())
		}
	}
	newerFirst(out)
	if out == nil {
		out = []string{}
	}
	return out
}

func (s *Server) downloadIndex(w http.ResponseWriter, _ *http.Request) {
	files, err := s.distFiles()
	if err != nil {
		fail(w, http.StatusNotFound, "this server carries no downloads")
		return
	}
	out := map[string]any{"version": s.Version, "files": files, "sums": "/download/" + sumsFile, "versions": s.servedVersions()}
	if _, err := os.Stat(filepath.Join(s.Dist, installFile)); err == nil {
		out["install"] = "/download/" + installFile
	}
	w.Header().Set("Cache-Control", "no-cache")
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) download(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("file")
	files, err := s.distFiles()
	if err != nil {
		http.NotFound(w, r)
		return
	}
	serveDistFile(w, r, s.Dist, name, files, name == installFile)
}

func (s *Server) downloadVersion(w http.ResponseWriter, r *http.Request) {
	v := r.PathValue("version")
	if !versionName.MatchString(v) {
		http.NotFound(w, r)
		return
	}
	dir, ok := s.versionDir(v)
	if !ok {
		w.Header().Set("Cache-Control", "no-cache")
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "shipelle " + v + " is not served here", "versions": s.servedVersions()})
		return
	}
	files, err := readSums(dir, "/download/"+v+"/")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	serveDistFile(w, r, dir, r.PathValue("file"), files, false)
}

func serveDistFile(w http.ResponseWriter, r *http.Request, dir, name string, files []distFile, allowInstall bool) {
	allowed := name == sumsFile || allowInstall
	for _, f := range files {
		if f.Name == name {
			allowed = true
		}
	}
	if !allowed {
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(filepath.Join(dir, name))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	switch name {
	case sumsFile:
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	case installFile:
		w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
	default:
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeContent(w, r, name, time.Time{}, f)
}
