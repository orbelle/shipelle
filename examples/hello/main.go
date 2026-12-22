package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

func getenv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func handler(greetingFile string) http.Handler {
	return handlerWith(greetingFile, &http.Client{Timeout: 15 * time.Second}, os.Getenv)
}

func handlerWith(greetingFile string, client *http.Client, env func(string) string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintln(w, "ok")
	})
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		b, err := os.ReadFile(greetingFile)
		if err != nil {
			_, _ = fmt.Fprintf(w, "hello from shipelle: no greeting at %s (shipelle secrets set hello greeting, then shipelle secrets sync)\n", greetingFile)
			return
		}
		_, _ = fmt.Fprintf(w, "hello from shipelle: the greeting secret is mounted at %s (%d bytes)\n", greetingFile, len(b))
	})
	mux.HandleFunc("GET /data", func(w http.ResponseWriter, r *http.Request) {
		callData(w, r, client, env)
	})
	return mux
}

func callData(w http.ResponseWriter, r *http.Request, client *http.Client, env func(string) string) {
	base := strings.TrimRight(env("DATA_URL"), "/")
	if base == "" {
		http.Error(w, "no DATA_URL: in the environment, shipelle attach data-api/orders -a hello; on your machine, shipelle proxy data-api --as hello and DATA_URL=http://127.0.0.1:8765", http.StatusServiceUnavailable)
		return
	}
	dataset := env("DATA_SET")
	if dataset == "" {
		dataset = "orders"
	}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, base+"/whoami?dataset="+url.QueryEscape(dataset), nil)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if endpoint := env("IDENTITY_ENDPOINT"); endpoint != "" {
		tok, err := identityToken(r.Context(), client, endpoint, env("IDENTITY_HEADER"), env("DATA_AUDIENCE"))
		if err != nil {
			http.Error(w, "managed identity token: "+err.Error(), http.StatusBadGateway)
			return
		}
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := client.Do(req)
	if err != nil {
		http.Error(w, "the data service: "+err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, io.LimitReader(resp.Body, 1<<20))
}

func identityToken(ctx context.Context, client *http.Client, endpoint, header, audience string) (string, error) {
	if audience == "" {
		return "", fmt.Errorf("no DATA_AUDIENCE")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"?api-version=2019-08-01&resource="+url.QueryEscape(audience), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("X-IDENTITY-HEADER", header)
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("identity endpoint answered %s", resp.Status)
	}
	var out struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&out); err != nil || out.AccessToken == "" {
		return "", fmt.Errorf("identity endpoint gave no token")
	}
	return out.AccessToken, nil
}

func main() {
	addr := ":" + getenv("PORT", "8080")
	srv := &http.Server{Addr: addr, Handler: handler(getenv("GREETING_FILE", "/mnt/secrets/greeting")), ReadHeaderTimeout: 10 * time.Second}
	log.Printf("hello listening on %s", addr)
	log.Fatal(srv.ListenAndServe())
}
