package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func startGRPC(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: grpcHandler(), Protocols: h2c()}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return ln.Addr().String()
}

func TestCheckOverH2C(t *testing.T) {
	target := startGRPC(t)
	got, err := check(context.Background(), h2cClient(), target)
	if err != nil || got != "SERVING" {
		t.Fatalf("check: %q %v", got, err)
	}
}

func TestUnknownMethod(t *testing.T) {
	target := startGRPC(t)
	req, _ := http.NewRequest(http.MethodPost, "http://"+target+"/grpc.health.v1.Health/Watch", strings.NewReader(string(frame(nil))))
	req.Header.Set("Content-Type", "application/grpc")
	resp, err := h2cClient().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	if resp.ProtoMajor != 2 || resp.Trailer.Get("Grpc-Status") != "12" {
		t.Fatalf("proto %s, grpc-status %q", resp.Proto, resp.Trailer.Get("Grpc-Status"))
	}
}

func TestHTTP1IsRefusedOnTheGRPCPort(t *testing.T) {
	target := startGRPC(t)
	resp, err := http.Post("http://"+target+checkPath, "application/grpc", strings.NewReader(string(frame(nil))))
	if err == nil {
		_ = resp.Body.Close()
		if resp.ProtoMajor == 2 {
			t.Fatal("an HTTP/1 client got HTTP/2")
		}
	}
}

func TestCallEndpoint(t *testing.T) {
	target := startGRPC(t)
	srv := httptest.NewServer(httpHandler(h2cClient(), func(string) string { return target }))
	defer srv.Close()
	for _, path := range []string{"/call", "/call?target=" + target} {
		resp, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != 200 || !strings.Contains(string(b), "over h2c: SERVING") {
			t.Fatalf("%s: %d %s", path, resp.StatusCode, b)
		}
	}
	resp, err := http.Get(srv.URL + "/call?target=127.0.0.1:1")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("unreachable target: %d", resp.StatusCode)
	}
	resp, err = http.Get(srv.URL + "/healthz")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("healthz: %v", err)
	}
	_ = resp.Body.Close()
}
