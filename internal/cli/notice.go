package cli

import (
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"sync"
)

const (
	VersionHeader  = "X-Shipelle-Version"
	NoUpdateNotice = "SHIPELLE_NO_UPDATE_NOTICE"
)

type serverVersion struct {
	mu  sync.Mutex
	v   string
	env string
}

func (s *serverVersion) setEnv(env string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.env = env
}

func (s *serverVersion) updateCommand() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.env == "" {
		return "shipelle update"
	}
	return "shipelle update --env " + s.env
}

func (s *serverVersion) get() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.v
}

type versionTransport struct {
	base http.RoundTripper
	seen *serverVersion
}

func (t versionTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(r)
	if err == nil && resp != nil {
		if v := resp.Header.Get(VersionHeader); v != "" {
			t.seen.mu.Lock()
			t.seen.v = v
			t.seen.mu.Unlock()
		}
	}
	return resp, err
}

func watchVersion(d deps) (deps, *serverVersion) {
	seen := &serverVersion{}
	base := d.http
	if base == nil {
		base = http.DefaultClient
	}
	c := *base
	rt := c.Transport
	if rt == nil {
		rt = http.DefaultTransport
	}
	c.Transport = versionTransport{base: rt, seen: seen}
	d.http, d.seen = &c, seen
	return d, seen
}

var releaseVersion = regexp.MustCompile(`^v?(\d+)\.(\d+)\.(\d+)$`)

func parseVersion(v string) ([3]int, bool) {
	var out [3]int
	m := releaseVersion.FindStringSubmatch(v)
	if m == nil {
		return out, false
	}
	for i := range out {
		n, err := strconv.Atoi(m[i+1])
		if err != nil {
			return out, false
		}
		out[i] = n
	}
	return out, true
}

func olderThan(cli, server string) bool {
	a, ok := parseVersion(cli)
	if !ok {
		return false
	}
	b, ok := parseVersion(server)
	if !ok {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return a[i] < b[i]
		}
	}
	return false
}

func updateNotice(d deps, seen *serverVersion, stderr io.Writer) {
	server := seen.get()
	if d.getenvOr()(NoUpdateNotice) != "" || !olderThan(Version, server) {
		return
	}
	fmt.Fprintf(stderr, "shipelle: this shipelle is %s, the shipelle server runs %s: run %s\n", Version, server, seen.updateCommand())
}
