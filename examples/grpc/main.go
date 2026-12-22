package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"strings"
	"time"
)

const checkPath = "/grpc.health.v1.Health/Check"

var statuses = map[uint64]string{0: "UNKNOWN", 1: "SERVING", 2: "NOT_SERVING", 3: "SERVICE_UNKNOWN"}

func frame(msg []byte) []byte {
	b := make([]byte, 5+len(msg))
	binary.BigEndian.PutUint32(b[1:5], uint32(len(msg)))
	copy(b[5:], msg)
	return b
}

func readFrame(r io.Reader) ([]byte, error) {
	var head [5]byte
	if _, err := io.ReadFull(r, head[:]); err != nil {
		return nil, err
	}
	if head[0] != 0 {
		return nil, errors.New("compressed gRPC messages are not supported")
	}
	n := binary.BigEndian.Uint32(head[1:])
	if n > 1<<20 {
		return nil, errors.New("gRPC message too large")
	}
	msg := make([]byte, n)
	_, err := io.ReadFull(r, msg)
	return msg, err
}

func grpcHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Trailer", "Grpc-Status, Grpc-Message")
		w.Header().Set("Content-Type", "application/grpc")
		if r.Method != http.MethodPost || !strings.HasPrefix(r.Header.Get("Content-Type"), "application/grpc") {
			w.Header().Set("Grpc-Status", "3")
			w.Header().Set("Grpc-Message", "not a gRPC request")
			return
		}
		if _, err := readFrame(r.Body); err != nil {
			w.Header().Set("Grpc-Status", "3")
			w.Header().Set("Grpc-Message", err.Error())
			return
		}
		if r.URL.Path != checkPath {
			w.Header().Set("Grpc-Status", "12")
			w.Header().Set("Grpc-Message", "unknown method "+r.URL.Path)
			return
		}
		_, _ = w.Write(frame([]byte{0x08, 0x01}))
		w.Header().Set("Grpc-Status", "0")
	})
}

func h2c() *http.Protocols {
	var p http.Protocols
	p.SetUnencryptedHTTP2(true)
	return &p
}

func check(ctx context.Context, client *http.Client, target string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+target+checkPath, bytes.NewReader(frame(nil)))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/grpc")
	req.Header.Set("Te", "trailers")
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.ProtoMajor != 2 {
		return "", fmt.Errorf("answered over %s, not HTTP/2", resp.Proto)
	}
	msg, err := readFrame(resp.Body)
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	if s := resp.Trailer.Get("Grpc-Status"); s != "0" {
		return "", fmt.Errorf("grpc-status %s: %s", s, resp.Trailer.Get("Grpc-Message"))
	}
	if len(msg) < 2 || msg[0] != 0x08 {
		return "UNKNOWN", nil
	}
	v, _ := binary.Uvarint(msg[1:])
	return statuses[v], nil
}

func h2cClient() *http.Client {
	return &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{Protocols: h2c(), DialContext: (&net.Dialer{Timeout: 10 * time.Second}).DialContext}}
}

func httpHandler(client *http.Client, getenv func(string) string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintln(w, "ok")
	})
	mux.HandleFunc("GET /call", func(w http.ResponseWriter, r *http.Request) {
		target := r.URL.Query().Get("target")
		if target == "" {
			target = getenv("GRPC_TARGET")
		}
		if target == "" {
			http.Error(w, "no target: GET /call?target=<app>:<port>, or set GRPC_TARGET", http.StatusBadRequest)
			return
		}
		status, err := check(r.Context(), client, target)
		if err != nil {
			http.Error(w, "grpc.health.v1.Health/Check on "+target+" over h2c failed: "+err.Error(), http.StatusBadGateway)
			return
		}
		_, _ = fmt.Fprintf(w, "grpc.health.v1.Health/Check on %s over h2c: %s\n", target, status)
	})
	return mux
}

func getenv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func main() {
	grpcSrv := &http.Server{Addr: ":" + getenv("GRPC_PORT", "9090"), Handler: grpcHandler(), Protocols: h2c(), ReadHeaderTimeout: 10 * time.Second}
	go func() { log.Fatal(grpcSrv.ListenAndServe()) }()
	log.Printf("grpc-example: HTTP on :%s, gRPC (h2c) on %s", getenv("PORT", "8080"), grpcSrv.Addr)
	log.Fatal((&http.Server{Addr: ":" + getenv("PORT", "8080"), Handler: httpHandler(h2cClient(), os.Getenv), ReadHeaderTimeout: 10 * time.Second}).ListenAndServe())
}
