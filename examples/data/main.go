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
	"strconv"
	"strings"
	"time"
)

func getenv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func handler(client *http.Client, env func(string) string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintln(w, "ok")
	})
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintln(w, "data example: GET /orders, GET /products?q=<words>")
	})
	mux.HandleFunc("GET /orders", func(w http.ResponseWriter, r *http.Request) {
		q := url.Values{"per_page": {"10"}}
		if n, err := strconv.Atoi(r.URL.Query().Get("per_page")); err == nil && n >= 1 && n <= 100 {
			q.Set("per_page", strconv.Itoa(n))
		}
		callData(w, r, client, env, "/orders", q)
	})
	mux.HandleFunc("GET /products", func(w http.ResponseWriter, r *http.Request) {
		words := strings.TrimSpace(r.URL.Query().Get("q"))
		if words == "" {
			http.Error(w, "q is required: the words to search for", http.StatusBadRequest)
			return
		}
		callData(w, r, client, env, "/products", url.Values{"q": {words}})
	})
	return mux
}

func callData(w http.ResponseWriter, r *http.Request, client *http.Client, env func(string) string, path string, query url.Values) {
	base := strings.TrimRight(env("DATA_URL"), "/")
	if base == "" {
		http.Error(w, "no DATA_URL: in the environment, shipelle data attach orders|products -a data-example; on your machine, shipelle proxy data-api --as data-example and DATA_URL=http://127.0.0.1:8765", http.StatusServiceUnavailable)
		return
	}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, base+path+"?"+query.Encode(), nil)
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
	srv := &http.Server{Addr: addr, Handler: handler(&http.Client{Timeout: 20 * time.Second}, os.Getenv), ReadHeaderTimeout: 10 * time.Second}
	log.Printf("data example listening on %s", addr)
	log.Fatal(srv.ListenAndServe())
}
