package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/redis/go-redis/v9"
)

const (
	probePath    = "/probe"
	answerMark   = "TRY-ANSWER "
	appHeader    = "X-Try-App"
	outVar       = "TRY_OUT"
	nameVar      = "TRY_APP"
	trialSet     = "trial"
	postgresFor  = "https://ossrdbms-aad.database.windows.net"
	registryFor  = "https://containerregistry.azure.net"
	probeTimeout = 20 * time.Second
)

type question struct {
	Do       string   `json:"do"`
	URL      string   `json:"url,omitempty"`
	Client   string   `json:"client,omitempty"`
	Resource string   `json:"resource,omitempty"`
	Names    []string `json:"names,omitempty"`
	Other    string   `json:"other,omitempty"`
}

type finding struct {
	Boot   string   `json:"boot,omitempty"`
	Got    bool     `json:"got"`
	Status int      `json:"status,omitempty"`
	App    string   `json:"app,omitempty"`
	Client string   `json:"client,omitempty"`
	Lacks  []string `json:"lacks,omitempty"`
	Count  int      `json:"count,omitempty"`
	Why    string   `json:"why,omitempty"`
}

type prober struct {
	http   *http.Client
	getenv func(string) string
}

func newProber(getenv func(string) string) prober {
	return prober{getenv: getenv, http: &http.Client{Timeout: probeTimeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

func (p prober) answer(in io.Reader, out io.Writer) error {
	line, err := bufio.NewReader(in).ReadBytes('\n')
	if err != nil {
		return err
	}
	var q question
	if err := json.Unmarshal(line, &q); err != nil {
		return errors.New("the question is not JSON")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*probeTimeout)
	defer cancel()
	b, err := json.Marshal(p.find(ctx, q))
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "\n%s%s\n", answerMark, b)
	return err
}

func (p prober) find(ctx context.Context, q question) finding {
	switch q.Do {
	case "boot":
		f, body := p.get(ctx, "http://127.0.0.1:8080/boot", "")
		f.Boot = body
		return f
	case "token":
		_, f := p.token(ctx, q.Resource, q.Client)
		return f
	case "get":
		f, _ := p.get(ctx, q.URL, "")
		return f
	case "sign-in":
		return p.signIn(ctx, q.URL)
	case "env":
		f := finding{Got: true}
		for _, n := range q.Names {
			if p.getenv(n) == "" {
				f.Got, f.Lacks = false, append(f.Lacks, n)
			}
		}
		return f
	case "bucket":
		return p.bucket(ctx, q.Other)
	case "redis":
		return p.redis(ctx, q.Other)
	case "postgres":
		return p.postgres(ctx)
	}
	return finding{Why: "no such question"}
}

func (p prober) token(ctx context.Context, resource, client string) (string, finding) {
	endpoint := p.getenv("IDENTITY_ENDPOINT")
	if endpoint == "" {
		return "", finding{Why: "the app has no identity endpoint"}
	}
	q := url.Values{"api-version": {"2019-08-01"}, "resource": {resource}}
	if client != "" {
		q.Set("client_id", client)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"?"+q.Encode(), nil)
	if err != nil {
		return "", finding{Why: "the identity endpoint is not an address"}
	}
	req.Header.Set("X-IDENTITY-HEADER", p.getenv("IDENTITY_HEADER"))
	resp, err := p.http.Do(req)
	if err != nil {
		return "", finding{Why: "the identity endpoint does not answer"}
	}
	defer resp.Body.Close()
	var out struct {
		Token string `json:"access_token"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 64*1024)).Decode(&out)
	return out.Token, finding{Got: resp.StatusCode == http.StatusOK && out.Token != "", Status: resp.StatusCode}
}

func (p prober) get(ctx context.Context, address, token string) (finding, string) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return finding{Why: "not an address"}, ""
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := p.http.Do(req)
	if err != nil {
		return finding{Why: "no answer"}, ""
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	f := finding{Got: resp.StatusCode == http.StatusOK, Status: resp.StatusCode, App: resp.Header.Get(appHeader)}
	if to, err := url.Parse(resp.Header.Get("Location")); err == nil {
		f.Client = to.Query().Get("client_id")
	}
	return f, strings.TrimSpace(string(body))
}

func (p prober) signIn(ctx context.Context, address string) finding {
	first, _ := p.get(ctx, address, "")
	if first.App != "" {
		return finding{Got: true, Status: first.Status, App: first.App, Why: "it answers without a sign-in"}
	}
	if first.Client == "" {
		return finding{Status: first.Status, Why: "the answer names no Entra application"}
	}
	var last finding
	for _, resource := range []string{first.Client, "api://" + first.Client} {
		token, f := p.token(ctx, resource, "")
		if token == "" {
			last = finding{Status: f.Status, Client: first.Client, Why: "Entra gives the app no token for the shared application"}
			continue
		}
		f, _ = p.get(ctx, address, token)
		f.Got = f.App != ""
		f.Client = first.Client
		if f.Got {
			return f
		}
		f.Why = "the other app refuses the token"
		last = f
	}
	return last
}

func (p prober) bucket(ctx context.Context, other string) finding {
	endpoint, name, key := p.getenv("AZURE_STORAGE_BLOB_ENDPOINT"), p.getenv("BUCKET_NAME"), p.getenv("AZURE_STORAGE_SAS_TOKEN")
	if endpoint == "" || name == "" || key == "" {
		return finding{Why: "the app has no bucket"}
	}
	list := func(bucket string) finding {
		f, _ := p.get(ctx, strings.TrimRight(endpoint, "/")+"/"+bucket+"?restype=container&comp=list&"+key, "")
		return f
	}
	if own := list(name); !own.Got {
		return finding{Status: own.Status, Why: "the app cannot list its own bucket"}
	}
	return list(other)
}

func (p prober) redis(ctx context.Context, other string) finding {
	opts, err := redis.ParseURL(p.getenv("REDIS_URL"))
	if err != nil {
		return finding{Why: "the app has no Redis"}
	}
	c := redis.NewClient(opts)
	defer c.Close()
	key := p.getenv("REDIS_KEY_PREFIX") + "try"
	if c.Set(ctx, key, "1", time.Minute).Err() != nil {
		return finding{Why: "the app cannot write its own key"}
	}
	c.Del(ctx, key)
	err = c.Get(ctx, other+":try").Err()
	switch {
	case err == nil || errors.Is(err, redis.Nil):
		return finding{Got: true}
	case strings.HasPrefix(err.Error(), "NOPERM"):
		return finding{Status: http.StatusForbidden}
	}
	return finding{Why: "Redis did not answer"}
}

func (p prober) postgres(ctx context.Context) finding {
	cfg, err := pgx.ParseConfig(p.getenv("DATABASE_URL"))
	if err != nil || p.getenv("DATABASE_URL") == "" {
		return finding{Why: "the app has no database"}
	}
	token, f := p.token(ctx, postgresFor, "")
	if token == "" {
		return finding{Status: f.Status, Why: "Entra gives the app no token for Postgres"}
	}
	cfg.Password = token
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		var refused *pgconn.PgError
		if errors.As(err, &refused) {
			return finding{Why: "Postgres refuses the app: " + refused.Code}
		}
		return finding{Why: "Postgres cannot be reached"}
	}
	defer conn.Close(ctx)
	if err := conn.QueryRow(ctx, "SELECT (SELECT count(*) FROM pg_database) + (SELECT count(*) FROM pg_roles)").Scan(&f.Count); err != nil {
		return finding{Why: "Postgres does not show its catalogue"}
	}
	return finding{Got: true, Count: f.Count}
}

func probeServer(getenv func(string) string) http.Handler {
	raw := make([]byte, 8)
	_, _ = rand.Read(raw)
	boot, name := hex.EncodeToString(raw), getenv(nameVar)
	mux := http.NewServeMux()
	say := func(pattern, text string) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set(appHeader, name)
			_, _ = io.WriteString(w, text)
		})
	}
	say("/", "app "+name+"\n")
	say("/{$}", "# "+name+"\n\n## Data sets\n\n- ["+trialSet+"](/docs/"+trialSet+")\n")
	say("/docs/"+trialSet, "# "+trialSet+"\n")
	say("/healthz", "ok\n")
	say("/boot", boot+"\n")
	mux.HandleFunc("/go", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, getenv(outVar)+"/followed", http.StatusFound)
	})
	return mux
}

func probeMain(args []string) int {
	if len(args) > 0 && args[0] == "serve" {
		srv := &http.Server{Addr: ":8080", Handler: probeServer(os.Getenv), ReadHeaderTimeout: probeTimeout}
		fmt.Fprintln(os.Stderr, srv.ListenAndServe())
		return 1
	}
	var in io.Reader = os.Stdin
	if len(args) > 1 && args[0] == "ask" {
		in = strings.NewReader(args[1] + "\n")
	}
	if err := newProber(os.Getenv).answer(in, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}
