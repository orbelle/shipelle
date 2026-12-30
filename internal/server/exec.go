package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"

	"github.com/orbelle/shipelle/internal/arm"
)

const (
	execStdin         = 0
	execResize        = 4
	tokenConflictCode = "ErrorGeneratingAuthToken"
	execTokenCode     = "exec_token"
)

var (
	errNoReplica      = errors.New("no running replica")
	errNotReady       = errors.New("not ready yet")
	errNoExecToken    = errors.New("Azure could not issue an exec token")
	execTokenWaits    = []time.Duration{time.Second, 2 * time.Second, 4 * time.Second}
	notReadyRetry     = 5 * time.Second
	throttledRetry    = 30 * time.Second
	errNoContainer    = errors.New("no such container")
	shellPath         = regexp.MustCompile(`^/[A-Za-z0-9_./-]+$`)
	execPingEvery     = 30 * time.Second
	execMaxFrameBytes = int64(1 << 20)
	execLogBodyBytes  = int64(512)
	execDefaultSize   = append([]byte{0, execResize}, `{"Width": 80, "Height": 24}`...)
)

type replicaDoc struct {
	Name       string `json:"name"`
	Properties struct {
		RunningState string `json:"runningState"`
		Containers   []struct {
			Name              string `json:"name"`
			LogStreamEndpoint string `json:"logStreamEndpoint"`
			Ready             *bool  `json:"ready"`
			RunningState      string `json:"runningState"`
		} `json:"containers"`
	} `json:"properties"`
}

func running(state string) bool {
	return state == "" || strings.EqualFold(state, "Running")
}

type execTarget struct {
	Revision  string
	Replica   string
	Container string
	Endpoint  string
}

func (s *Server) resolveExec(ctx context.Context, app, replica, container string) (execTarget, error) {
	var a struct {
		Properties struct {
			LatestReadyRevisionName string `json:"latestReadyRevisionName"`
		} `json:"properties"`
	}
	if err := s.ARM.Get(ctx, appPath(app), appsAPI, &a); err != nil {
		return execTarget{}, err
	}
	t := execTarget{Revision: a.Properties.LatestReadyRevisionName}
	if t.Revision == "" {
		return t, errNoReplica
	}
	var reps []replicaDoc
	err := s.ARM.List(ctx, appPath(app)+"/revisions/"+url.PathEscape(t.Revision)+"/replicas", appsAPI, func(raw json.RawMessage) error {
		var r replicaDoc
		if err := json.Unmarshal(raw, &r); err != nil {
			return err
		}
		reps = append(reps, r)
		return nil
	})
	if err != nil {
		return t, err
	}
	var notReady error
	for _, r := range reps {
		if replica != "" && r.Name != replica {
			continue
		}
		found := false
		for _, c := range r.Properties.Containers {
			if container != "" && c.Name != container {
				continue
			}
			found = true
			state := r.Properties.RunningState
			if running(state) {
				state = c.RunningState
			}
			if !running(state) || (c.Ready != nil && !*c.Ready) {
				if state == "" {
					state = "container not ready"
				}
				if notReady == nil {
					notReady = fmt.Errorf("replica %s of revision %s is %w (%s): it may be restarting after a deploy; try again in a few seconds", r.Name, t.Revision, errNotReady, state)
				}
				break
			}
			t.Replica, t.Container, t.Endpoint = r.Name, c.Name, c.LogStreamEndpoint
			return t, nil
		}
		if !found && (replica != "" || container != "") {
			return t, fmt.Errorf("%w %q in replica %s", errNoContainer, container, r.Name)
		}
	}
	if notReady != nil {
		return t, notReady
	}
	if replica != "" {
		return t, fmt.Errorf("%w named %s in revision %s", errNoReplica, replica, t.Revision)
	}
	return t, errNoReplica
}

func (s *Server) execURL(app, command string, t execTarget) (string, error) {
	u, err := url.Parse(t.Endpoint)
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("replica %s has no usable exec endpoint", t.Replica)
	}
	scheme := "wss"
	if u.Scheme == "http" {
		scheme = "ws"
	}
	sc := s.ARM.Scope
	p := "/subscriptions/" + sc.Subscription + "/resourceGroups/" + sc.ResourceGroup + "/containerApps/" + url.PathEscape(app) +
		"/revisions/" + url.PathEscape(t.Revision) + "/replicas/" + url.PathEscape(t.Replica) +
		"/containers/" + url.PathEscape(t.Container) + "/exec"
	return scheme + "://" + u.Host + p + "?command=" + url.QueryEscape(command), nil
}

func (s *Server) execToken(ctx context.Context, app string) (string, error) {
	waits := s.TokenWaits
	if waits == nil {
		waits = execTokenWaits
	}
	for try := 0; ; try++ {
		tok, err := s.getAuthToken(ctx, app)
		var se *arm.StatusError
		if err == nil || !errors.As(err, &se) || se.Status != http.StatusConflict || se.Code != tokenConflictCode {
			return tok, err
		}
		if try >= len(waits) {
			return "", fmt.Errorf("%w for app %s (409 %s) after %d tries", errNoExecToken, app, tokenConflictCode, try+1)
		}
		s.Log.Warn("exec.token", "app", app, "try", try+1, "error", err.Error())
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(waits[try]):
		}
	}
}

func (s *Server) getAuthToken(ctx context.Context, app string) (string, error) {
	var out struct {
		Properties struct {
			Token string `json:"token"`
		} `json:"properties"`
	}
	if _, err := s.ARM.Do(ctx, http.MethodPost, appPath(app)+"/getAuthToken", appsAPI, nil, &out); err != nil {
		return "", err
	}
	if out.Properties.Token == "" {
		return "", errors.New("getAuthToken returned no token")
	}
	return out.Properties.Token, nil
}

func (s *Server) exec(w http.ResponseWriter, r *http.Request, caller Caller) {
	app := r.PathValue("app")
	q := r.URL.Query()
	command := q.Get("command")
	if command == "" {
		command = "/bin/sh"
	}
	if !shellPath.MatchString(command) || strings.Contains(command, "..") {
		fail(w, http.StatusBadRequest, "command must be an absolute path to a shell, with no arguments")
		return
	}
	if err := s.refuseUnlessOurs(r.Context(), "open a shell in", app); err != nil {
		if boxes, _ := asSandbox(err); len(boxes) > 0 {
			w.Header().Set(sandboxHeader, "true")
			fail(w, http.StatusConflict, noShell(app))
			return
		}
		s.armFail(w, "exec.start", app, caller, err)
		return
	}
	if caller.Apps != nil {
		_, leftOut, err := s.openToLimited(r.Context(), app)
		if err == nil && len(leftOut) > 0 {
			err = &AuthError{Status: http.StatusForbidden, Reason: leftOut[0].Reason}
		}
		if err != nil {
			s.armFail(w, "exec.start", app, caller, err)
			return
		}
	}
	t, err := s.resolveExec(r.Context(), app, q.Get("replica"), q.Get("container"))
	switch {
	case errors.Is(err, arm.ErrNotFound) && s.orUnread(app, err) == err:
		fail(w, http.StatusNotFound, "app "+app+" not found in env "+s.Env)
		return
	case errors.Is(err, errNotReady):
		w.Header().Set("Retry-After", strconv.Itoa(int(notReadyRetry.Seconds())))
		fail(w, http.StatusConflict, err.Error())
		return
	case errors.Is(err, errNoReplica):
		fail(w, http.StatusConflict, err.Error()+" for app "+app+": start or scale it first")
		return
	case errors.Is(err, errNoContainer):
		fail(w, http.StatusBadRequest, err.Error())
		return
	case err != nil:
		s.armFail(w, "exec.start", app, caller, s.orUnread(app, err))
		return
	}
	target, err := s.execURL(app, command, t)
	if err != nil {
		fail(w, http.StatusBadGateway, err.Error())
		return
	}
	tok, err := s.execToken(r.Context(), app)
	if errors.Is(err, errNoExecToken) {
		s.Log.Error("exec.start", "caller", caller.Name, "app", app, "error", err.Error())
		secs := strconv.Itoa(int(notReadyRetry.Seconds()))
		w.Header().Set("Retry-After", secs)
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error() + "; try again in " + secs + "s", "code": execTokenCode})
		return
	}
	if err != nil {
		s.armFail(w, "exec.start", app, caller, err)
		return
	}
	dialCtx, cancelDial := context.WithTimeout(r.Context(), 30*time.Second)
	up, resp, err := websocket.Dial(dialCtx, target, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": []string{"Bearer " + tok}},
	})
	cancelDial()
	if err != nil {
		status := 0
		if resp != nil {
			status = resp.StatusCode
		}
		attrs := []any{"caller", caller.Name, "app", app, "replica", t.Replica, "upstream_status", status}
		if resp != nil {
			attrs = append(attrs,
				"retry_after", resp.Header.Get("Retry-After"),
				"x_ms_request_id", resp.Header.Get("x-ms-request-id"),
				"x_ms_correlation_request_id", resp.Header.Get("x-ms-correlation-request-id"),
				"body", upstreamBody(resp))
		}
		s.Log.Error("exec.start", append(attrs, "error", err.Error())...)
		if status == http.StatusTooManyRequests {
			wait := throttledRetry
			if resp != nil {
				if n, err := strconv.Atoi(strings.TrimSpace(resp.Header.Get("Retry-After"))); err == nil && n > 0 && n <= 300 {
					wait = time.Duration(n) * time.Second
				}
			}
			secs := strconv.Itoa(int(wait.Seconds()))
			w.Header().Set("Retry-After", secs)
			fail(w, http.StatusTooManyRequests, "Azure is throttling exec sessions for app "+app+" (status 429); try again in "+secs+"s")
			return
		}
		fail(w, http.StatusBadGateway, fmt.Sprintf("could not open the replica's exec session (status %d)", status))
		return
	}
	defer up.CloseNow()
	up.SetReadLimit(execMaxFrameBytes)
	if err := up.Write(r.Context(), websocket.MessageBinary, execDefaultSize); err != nil {
		s.Log.Error("exec.start", "caller", caller.Name, "app", app, "replica", t.Replica, "step", "terminal size", "error", err.Error())
		fail(w, http.StatusBadGateway, "could not size the replica's terminal")
		return
	}
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Time{})
	_ = rc.SetWriteDeadline(time.Time{})
	w.Header().Set("X-Shipelle-Revision", t.Revision)
	w.Header().Set("X-Shipelle-Replica", t.Replica)
	w.Header().Set("X-Shipelle-Container", t.Container)
	down, err := websocket.Accept(w, r, nil)
	if err != nil {
		s.Log.Error("exec.start", "caller", caller.Name, "app", app, "error", err.Error())
		return
	}
	defer down.CloseNow()
	down.SetReadLimit(execMaxFrameBytes)
	attrs := []any{"revision", t.Revision, "replica", t.Replica, "container", t.Container, "command", command}
	s.audit("exec.start", caller, app, attrs...)
	start := time.Now()
	reason := relay(r.Context(), down, up)
	s.audit("exec.end", caller, app, append(attrs, "seconds", int(time.Since(start).Seconds()), "ended_by", reason)...)
}

func upstreamBody(resp *http.Response) string {
	if resp.Body == nil {
		return ""
	}
	b, _ := io.ReadAll(io.LimitReader(resp.Body, execLogBodyBytes))
	return string(b)
}

func relay(parent context.Context, down, up *websocket.Conn) string {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	ended := make(chan string, 3)
	go func() {
		for {
			typ, b, err := down.Read(ctx)
			if err != nil {
				ended <- "client"
				return
			}
			if len(b) < 2 || b[0] != 0 || (b[1] != execStdin && b[1] != execResize) {
				continue
			}
			if err := up.Write(ctx, typ, b); err != nil {
				ended <- "replica"
				return
			}
		}
	}()
	go func() {
		for {
			typ, b, err := up.Read(ctx)
			if err != nil {
				ended <- "replica"
				return
			}
			if err := down.Write(ctx, typ, b); err != nil {
				ended <- "client"
				return
			}
		}
	}()
	go func() {
		tick := time.NewTicker(execPingEvery)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				pctx, pcancel := context.WithTimeout(ctx, execPingEvery)
				err := down.Ping(pctx)
				pcancel()
				if err != nil && ctx.Err() == nil {
					ended <- "client"
					return
				}
			}
		}
	}()
	reason := <-ended
	if reason == "replica" {
		_ = down.Close(websocket.StatusNormalClosure, "session ended")
	} else {
		_ = up.Close(websocket.StatusNormalClosure, "client left")
	}
	return reason
}
