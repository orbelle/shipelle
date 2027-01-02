package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const (
	manifestType = "application/vnd.oci.image.manifest.v1+json"
	configType   = "application/vnd.oci.image.config.v1+json"
	layerType    = "application/vnd.oci.image.layer.v1.tar+gzip"
	rootsInImage = "etc/ssl/certs/ca-certificates.crt"
)

var rootFiles = []string{"/etc/ssl/certs/ca-certificates.crt", "/etc/pki/tls/certs/ca-bundle.crt", "/etc/ssl/ca-bundle.pem", "/etc/ssl/cert.pem"}

func buildProbe(ctx context.Context) ([]byte, error) {
	dir, err := os.MkdirTemp("", "limits-try-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	out := filepath.Join(dir, "probe")
	cmd := exec.CommandContext(ctx, "go", "build", "-trimpath", "-ldflags", "-s -w", "-o", out, "github.com/orbelle/shipelle/tests/limits")
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS=linux", "GOARCH=amd64")
	if said, err := cmd.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("building the probe: %s", oneLine(string(said)))
	}
	return os.ReadFile(out)
}

func trustedRoots() ([]byte, error) {
	for _, name := range rootFiles {
		if b, err := os.ReadFile(name); err == nil {
			return b, nil
		}
	}
	return nil, errors.New("this machine has no file of trusted certificates, which the probe needs: looked for " + strings.Join(rootFiles, ", "))
}

func probeLayer(probe, roots []byte) (packed []byte, diffID string, err error) {
	var plain bytes.Buffer
	tw := tar.NewWriter(&plain)
	for _, f := range []struct {
		name string
		mode int64
		text []byte
	}{{strings.TrimPrefix(probePath, "/"), 0o755, probe}, {rootsInImage, 0o644, roots}} {
		if err := tw.WriteHeader(&tar.Header{Name: f.name, Mode: f.mode, Size: int64(len(f.text)), Typeflag: tar.TypeReg}); err != nil {
			return nil, "", err
		}
		if _, err := tw.Write(f.text); err != nil {
			return nil, "", err
		}
	}
	if err := tw.Close(); err != nil {
		return nil, "", err
	}
	var zipped bytes.Buffer
	zw := gzip.NewWriter(&zipped)
	if _, err := zw.Write(plain.Bytes()); err != nil {
		return nil, "", err
	}
	if err := zw.Close(); err != nil {
		return nil, "", err
	}
	return zipped.Bytes(), digestOf(plain.Bytes()), nil
}

func digestOf(b []byte) string {
	return fmt.Sprintf("sha256:%x", sha256.Sum256(b))
}

type image struct {
	layer, config, manifest []byte
}

func newImage(layer []byte, diffID, tag string) (image, error) {
	config, err := json.Marshal(map[string]any{
		"architecture": "amd64", "os": "linux",
		"config": map[string]any{"Entrypoint": []string{probePath, "serve"}, "User": "65532", "Labels": map[string]string{"try": tag}},
		"rootfs": map[string]any{"type": "layers", "diff_ids": []string{diffID}},
	})
	if err != nil {
		return image{}, err
	}
	part := func(kind string, b []byte) map[string]any {
		return map[string]any{"mediaType": kind, "digest": digestOf(b), "size": len(b)}
	}
	manifest, err := json.Marshal(map[string]any{
		"schemaVersion": 2, "mediaType": manifestType, "config": part(configType, config), "layers": []any{part(layerType, layer)},
	})
	return image{layer, config, manifest}, err
}

type docker struct {
	base           string
	user, password string
	http           *http.Client
	token          string
}

var challengePart = regexp.MustCompile(`(\w+)="([^"]*)"`)

func (d *docker) signIn(ctx context.Context, challenge string) error {
	if !strings.HasPrefix(strings.ToLower(challenge), "bearer ") {
		return errors.New("the registry asks for no token")
	}
	said := map[string]string{}
	for _, m := range challengePart.FindAllStringSubmatch(challenge, -1) {
		said[m[1]] = m[2]
	}
	q := url.Values{"service": {said["service"]}}
	for _, scope := range strings.Fields(said["scope"]) {
		q.Add("scope", scope)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, said["realm"]+"?"+q.Encode(), nil)
	if err != nil {
		return err
	}
	req.SetBasicAuth(d.user, d.password)
	resp, err := d.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	var out struct {
		Token string `json:"access_token"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 64*1024)).Decode(&out)
	if resp.StatusCode != http.StatusOK || out.Token == "" {
		return &registryRefusal{resp.StatusCode}
	}
	d.token = out.Token
	return nil
}

type registryRefusal struct{ status int }

func (e *registryRefusal) Error() string { return fmt.Sprintf("the registry answers %d", e.status) }

func deniedByRegistry(err error) bool {
	var refused *registryRefusal
	return errors.As(err, &refused) && (refused.status == http.StatusUnauthorized || refused.status == http.StatusForbidden)
}

func (d *docker) send(ctx context.Context, method, address string, header map[string]string, body []byte) (*http.Response, []byte, error) {
	for tries := 0; ; tries++ {
		req, err := http.NewRequestWithContext(ctx, method, address, bytes.NewReader(body))
		if err != nil {
			return nil, nil, err
		}
		for k, v := range header {
			req.Header.Set(k, v)
		}
		if d.token != "" {
			req.Header.Set("Authorization", "Bearer "+d.token)
		}
		resp, err := d.http.Do(req)
		if err != nil {
			return nil, nil, errors.New("the registry does not answer")
		}
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
		resp.Body.Close()
		if resp.StatusCode == http.StatusUnauthorized && tries == 0 {
			if err := d.signIn(ctx, resp.Header.Get("WWW-Authenticate")); err != nil {
				return nil, nil, err
			}
			continue
		}
		return resp, raw, err
	}
}

func (d *docker) want(ctx context.Context, method, address string, header map[string]string, body []byte, status ...int) (*http.Response, []byte, error) {
	resp, raw, err := d.send(ctx, method, address, header, body)
	if err != nil {
		return nil, nil, err
	}
	for _, s := range status {
		if resp.StatusCode == s {
			return resp, raw, nil
		}
	}
	return nil, nil, &registryRefusal{resp.StatusCode}
}

func (d *docker) absolute(location string) string {
	if strings.HasPrefix(location, "/") {
		if u, err := url.Parse(d.base); err == nil {
			return u.Scheme + "://" + u.Host + location
		}
	}
	return location
}

func (d *docker) startUpload(ctx context.Context, repo, query string) (*http.Response, error) {
	resp, _, err := d.want(ctx, http.MethodPost, d.base+"/v2/"+repo+"/blobs/uploads/"+query, nil, nil, http.StatusAccepted, http.StatusCreated)
	return resp, err
}

func (d *docker) mayPush(ctx context.Context, repo string) error {
	d.token = ""
	resp, err := d.startUpload(ctx, repo, "")
	if err != nil {
		return err
	}
	_, _, _ = d.send(ctx, http.MethodDelete, d.absolute(resp.Header.Get("Location")), nil, nil)
	return nil
}

func (d *docker) finishUpload(ctx context.Context, resp *http.Response, blob []byte) error {
	to := d.absolute(resp.Header.Get("Location"))
	if strings.Contains(to, "?") {
		to += "&"
	} else {
		to += "?"
	}
	_, _, err := d.want(ctx, http.MethodPut, to+"digest="+url.QueryEscape(digestOf(blob)), map[string]string{"Content-Type": "application/octet-stream"}, blob, http.StatusCreated)
	return err
}

func (d *docker) push(ctx context.Context, repo, tag string, img image) error {
	d.token = ""
	for _, blob := range [][]byte{img.layer, img.config} {
		resp, err := d.startUpload(ctx, repo, "")
		if err != nil {
			return err
		}
		if err := d.finishUpload(ctx, resp, blob); err != nil {
			return err
		}
	}
	_, _, err := d.want(ctx, http.MethodPut, d.base+"/v2/"+repo+"/manifests/"+tag, map[string]string{"Content-Type": manifestType}, img.manifest, http.StatusCreated)
	return err
}

func (d *docker) pull(ctx context.Context, repo, tag string) error {
	d.token = ""
	accept := map[string]string{"Accept": manifestType + ", application/vnd.docker.distribution.manifest.v2+json, application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.list.v2+json"}
	_, _, err := d.want(ctx, http.MethodGet, d.base+"/v2/"+repo+"/manifests/"+tag, accept, nil, http.StatusOK)
	return err
}

func (d *docker) tags(ctx context.Context, repo string) ([]string, error) {
	d.token = ""
	_, raw, err := d.want(ctx, http.MethodGet, d.base+"/v2/"+repo+"/tags/list", nil, nil, http.StatusOK)
	if err != nil {
		return nil, err
	}
	var out struct {
		Tags []string `json:"tags"`
	}
	return out.Tags, json.Unmarshal(raw, &out)
}

func (d *docker) mount(ctx context.Context, repo, from string, blob []byte) (string, error) {
	d.token = ""
	resp, err := d.startUpload(ctx, repo, "?mount="+url.QueryEscape(digestOf(blob))+"&from="+url.QueryEscape(from))
	switch {
	case deniedByRegistry(err):
		d.token = ""
		if resp, err = d.startUpload(ctx, repo, ""); err == nil {
			err = d.finishUpload(ctx, resp, blob)
		}
		return "the mount is refused, and a plain upload follows it", err
	case err != nil:
		return "", err
	case resp.StatusCode == http.StatusCreated:
		return "the layer is mounted", nil
	}
	return "the registry answers a mount with an upload", d.finishUpload(ctx, resp, blob)
}

type signIn struct {
	docker
	name     string
	repos    string
	readOnly []string
	leftOut  []string
}

func (t *try) signIn(ctx context.Context, who caller, query string) (*signIn, reply) {
	r := t.call(ctx, who, http.MethodPost, "/v1/registry/token"+query, nil)
	if !r.ok() {
		return nil, r
	}
	s := &signIn{docker: docker{base: t.registryURL, user: r.text("username"), password: r.text("password"), http: t.http}, name: r.text("username"), repos: r.text("repositories")}
	t.report.hide(s.password)
	list := func(key string, name func(any) string) (out []string) {
		values, _ := r.body[key].([]any)
		for _, v := range values {
			out = append(out, name(v))
		}
		return out
	}
	s.readOnly = list("readOnly", func(v any) string { text, _ := v.(string); return text })
	s.leftOut = list("leftOut", func(v any) string { m, _ := v.(map[string]any); text, _ := m["app"].(string); return text })
	if err := t.journal.add(item{Kind: kindSignIn, Name: s.name}); err != nil {
		t.report.lose(err.Error())
	}
	return s, r
}

func (t *try) pushWhenReady(ctx context.Context, s *signIn, repo, tag string) (time.Duration, error) {
	var err error
	start := time.Now()
	t.until(ctx, 2*time.Minute, 5*time.Second, func() bool {
		err = s.push(ctx, repo, tag, t.images[tag])
		return !deniedByRegistry(err)
	})
	return time.Since(start).Round(time.Second), err
}
