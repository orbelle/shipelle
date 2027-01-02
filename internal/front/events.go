package front

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/orbelle/shipelle/internal/dashpb"
)

const DefaultKeepAlive = 25 * time.Second

func (f *Front) keepAlive() time.Duration {
	if f.KeepAlive > 0 {
		return f.KeepAlive
	}
	return DefaultKeepAlive
}

func sinceVersion(r *http.Request) *uint64 {
	for _, v := range []string{r.Header.Get("Last-Event-ID"), r.URL.Query().Get("since")} {
		if n, err := strconv.ParseUint(v, 10, 64); err == nil {
			return &n
		}
	}
	return nil
}

func (f *Front) events(w http.ResponseWriter, r *http.Request, sess Session) {
	rc := http.NewResponseController(w)
	if err := rc.SetWriteDeadline(time.Time{}); err != nil {
		f.log().Warn("dashboard.events", "error", err.Error())
	}
	watch := &dashpb.WatchRequest{SinceVersion: sinceVersion(r)}
	stream, err := f.Backend.Watch(r.Context(), watch)
	if err != nil {
		_, msg := grpcHTTP(err)
		http.Error(w, "the dashboard backend is not reachable: "+msg, http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	if _, err := fmt.Fprint(w, "retry: 3000\n\n"); err != nil {
		return
	}
	_ = rc.Flush()
	f.log().Info("dashboard.events open", "caller", sess.Email, "since", watch.GetSinceVersion())
	changes := make(chan *dashpb.Change)
	done := make(chan error, 1)
	go func() {
		for {
			c, err := stream.Recv()
			if err != nil {
				done <- err
				return
			}
			select {
			case changes <- c:
			case <-r.Context().Done():
				done <- r.Context().Err()
				return
			}
		}
	}()
	tick := time.NewTicker(f.keepAlive())
	defer tick.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-done:
			return
		case <-tick.C:
			if _, err := fmt.Fprint(w, ": keep-alive\n\n"); err != nil {
				return
			}
			_ = rc.Flush()
		case c := <-changes:
			name := "collected"
			if len(c.GetChanged())+len(c.GetRemoved()) > 0 || c.GetSandboxes() || c.GetDataSources() || c.GetResync() {
				name = "change"
			}
			body, _ := json.Marshal(map[string]any{"version": c.GetVersion(), "collected": fromMs(c.GetCollectedUnixMs()).Format("15:04:05"), "changed": c.GetChanged(), "removed": c.GetRemoved()})
			if _, err := fmt.Fprintf(w, "event: %s\nid: %d\ndata: %s\n\n", name, c.GetVersion(), body); err != nil {
				return
			}
			_ = rc.Flush()
		}
	}
}

func (f *Front) refresh(w http.ResponseWriter, r *http.Request, sess Session) {
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	wantsJSON := r.Header.Get("Accept") == "application/json"
	if !sess.Agent && !csrfOK(r, sess) {
		f.log().Warn("dashboard.csrf refused", "caller", sess.Email, "action", "refresh")
		if wantsJSON {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "the form expired: reload the page"})
			return
		}
		f.failPage(w, http.StatusForbidden, "The form expired. Reload the page and try again.", &sess)
		return
	}
	rep, shared, err := f.startRefresh(r.Context(), sess)
	if err != nil {
		code, msg := grpcHTTP(err)
		if wantsJSON {
			writeJSON(w, code, map[string]string{"error": msg})
			return
		}
		f.failPage(w, code, "Refresh failed: "+msg, &sess)
		return
	}
	f.log().Info("dashboard.refresh", "caller", sess.Email, "collect", rep.CollectID, "started", rep.Started, "shared", shared)
	if wantsJSON || sess.Agent {
		writeJSON(w, http.StatusAccepted, rep)
		return
	}
	http.Redirect(w, r, backTo(r.PostFormValue("back")), http.StatusSeeOther)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
