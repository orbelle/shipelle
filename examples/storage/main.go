package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"time"
)

const bootsBlob = "boots"

type bucket struct {
	endpoint, name, token string
	client                *http.Client
}

func bucketFrom(env func(string) string, client *http.Client) (bucket, bool) {
	b := bucket{endpoint: env("AZURE_STORAGE_BLOB_ENDPOINT"), name: env("BUCKET_NAME"), token: strings.TrimPrefix(env("AZURE_STORAGE_SAS_TOKEN"), "?"), client: client}
	if b.endpoint == "" || b.name == "" || b.token == "" {
		return bucket{}, false
	}
	if !strings.HasSuffix(b.endpoint, "/") {
		b.endpoint += "/"
	}
	return b, true
}

func (b bucket) url(blob string) string {
	return b.endpoint + b.name + "/" + blob + "?" + b.token
}

var errNoBlob = errors.New("no such blob")

func (b bucket) get(ctx context.Context, blob string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, b.url(blob), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("x-ms-version", "2021-12-02")
	resp, err := b.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	switch resp.StatusCode {
	case http.StatusOK:
		return string(body), nil
	case http.StatusNotFound:
		return "", errNoBlob
	}
	return "", fmt.Errorf("GET %s: %s", blob, resp.Status)
}

func (b bucket) put(ctx context.Context, blob, content string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, b.url(blob), strings.NewReader(content))
	if err != nil {
		return err
	}
	req.Header.Set("x-ms-version", "2021-12-02")
	req.Header.Set("x-ms-blob-type", "BlockBlob")
	req.Header.Set("Content-Type", "text/plain")
	resp, err := b.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		return fmt.Errorf("PUT %s: %s", blob, resp.Status)
	}
	return nil
}

func boot(ctx context.Context, b bucket, me string, now time.Time) (string, error) {
	earlier, err := b.get(ctx, bootsBlob)
	if err != nil && !errors.Is(err, errNoBlob) {
		return "", err
	}
	var lines []string
	for _, l := range strings.Split(earlier, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			lines = append(lines, l)
		}
	}
	all := append(append([]string{}, lines...), me+" "+now.UTC().Format(time.RFC3339))
	if err := b.put(ctx, bootsBlob, strings.Join(all, "\n")+"\n"); err != nil {
		return "", err
	}
	msg := fmt.Sprintf("storage: boot %d", len(all))
	if len(lines) > 0 {
		msg += "; earlier: " + strings.Join(lines, " | ")
	}
	return msg, nil
}

func whoami(env func(string) string) string {
	rev, replica := env("CONTAINER_APP_REVISION"), env("CONTAINER_APP_REPLICA_NAME")
	if rev == "" {
		rev = "local"
	}
	if replica == "" {
		replica, _ = os.Hostname()
	}
	return rev + " " + replica
}

func handler(b bucket, attached bool) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintln(w, "ok")
	})
	mux.HandleFunc("GET /boots", func(w http.ResponseWriter, r *http.Request) {
		if !attached {
			http.Error(w, "storage: not attached: shipelle storage create -a <app>", http.StatusServiceUnavailable)
			return
		}
		s, err := b.get(r.Context(), bootsBlob)
		if err != nil && !errors.Is(err, errNoBlob) {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		_, _ = io.WriteString(w, s)
	})
	return mux
}

func main() {
	client := &http.Client{Timeout: 30 * time.Second}
	b, attached := bucketFrom(os.Getenv, client)
	if attached {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		msg, err := boot(ctx, b, whoami(os.Getenv), time.Now())
		cancel()
		if err != nil {
			msg = "storage: FAILED: " + err.Error()
		}
		log.Println(msg)
	} else {
		log.Println("storage: not attached: shipelle storage create -a <app> sets BUCKET_NAME, AZURE_STORAGE_BLOB_ENDPOINT and AZURE_STORAGE_SAS_TOKEN")
	}
	addr := ":" + strings.TrimPrefix(os.Getenv("PORT"), ":")
	if addr == ":" {
		addr = ":8080"
	}
	log.Fatal(http.ListenAndServe(addr, handler(b, attached)))
}
