package client

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/orbelle/shipelle/internal/auth"
)

func TestExecRetryErrors(t *testing.T) {
	cases := []struct {
		status    int
		retry     string
		body      string
		throttled bool
		wait      time.Duration
		retryable bool
	}{
		{429, "30", `{"error":"Azure is throttling exec sessions for app web (status 429); try again in 30s"}`, true, 30 * time.Second, true},
		{409, "5", `{"error":"replica web--r2-a of revision web--r2 is not ready yet (Activating): it may be restarting after a deploy; try again in a few seconds"}`, false, 5 * time.Second, true},
		{409, "", `{"error":"no running replica for app web: start or scale it first"}`, false, 0, false},
		{429, "", `{"error":"slow down"}`, false, 0, false},
	}
	for _, tc := range cases {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if tc.retry != "" {
				w.Header().Set("Retry-After", tc.retry)
			}
			w.WriteHeader(tc.status)
			_, _ = w.Write([]byte(tc.body))
		}))
		c := Client{URL: srv.URL, Tokens: auth.Static("tok"), HTTP: srv.Client()}
		_, err := c.Exec(context.Background(), "web", ExecOptions{})
		srv.Close()
		var re *RetryError
		if errors.As(err, &re) != tc.retryable {
			t.Fatalf("%d %q: retryable %v, err %v", tc.status, tc.retry, !tc.retryable, err)
		}
		if !tc.retryable {
			if err == nil || !strings.Contains(err.Error(), "shipelle server:") {
				t.Fatalf("%d: %v", tc.status, err)
			}
			continue
		}
		if re.Throttled() != tc.throttled || re.RetryAfter != tc.wait || !strings.Contains(err.Error(), strings.SplitN(tc.body, `"`, 5)[3][:20]) {
			t.Fatalf("%d: %+v", tc.status, re)
		}
	}
}
