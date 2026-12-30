package front

import (
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/orbelle/shipelle/internal/age"
	"github.com/orbelle/shipelle/internal/appconfig"
	"github.com/orbelle/shipelle/internal/dashpb"
)

type sandboxRow struct {
	ID      string
	App     string
	Group   string
	Labels  []string
	Size    string
	State   string
	Age     string
	Created time.Time
}

type unreadGroup struct {
	Group string
	Error string
}

type sandboxList struct {
	Rows    []sandboxRow
	Unread  []unreadGroup
	Pending bool
}

func sandboxesOf(s *dashpb.Sandboxes, now time.Time) *sandboxList {
	if s == nil {
		return nil
	}
	out := &sandboxList{Pending: s.GetPending()}
	for _, u := range s.GetUnread() {
		out.Unread = append(out.Unread, unreadGroup{Group: u.GetGroup(), Error: u.GetError()})
	}
	for _, b := range s.GetList() {
		created := fromMs(b.GetCreatedUnixMs())
		r := sandboxRow{ID: b.GetId(), App: b.GetApp(), Group: b.GetGroup(), State: b.GetState(), Created: created, Age: age.Of(created, now)}
		for k, v := range b.GetLabels() {
			r.Labels = append(r.Labels, k+":"+v)
		}
		sort.Strings(r.Labels)
		var size []string
		for _, p := range [][2]string{{"cpu", b.GetCpu()}, {"memory", b.GetMemory()}, {"disk", b.GetDisk()}} {
			if p[1] != "" {
				size = append(size, p[0]+" "+p[1])
			}
		}
		r.Size = strings.Join(size, ", ")
		out.Rows = append(out.Rows, r)
	}
	return out
}

func sandboxApps(s *dashpb.Sandboxes) []App {
	var out []App
	for _, b := range s.GetList() {
		if b.GetApp() == "" || b.GetSuperseded() {
			continue
		}
		a := App{Name: b.GetApp(), Image: b.GetImage(), Revision: b.GetRevision(), Status: b.GetState(), Tags: map[string]string{}, Sandbox: true}
		for k, v := range b.GetLabels() {
			if !strings.HasPrefix(k, appconfig.SandboxTagPrefix) {
				a.Tags[k] = v
			}
		}
		out = append(out, a)
	}
	return out
}

func (l *sandboxList) notDeployed() *sandboxList {
	if l != nil {
		l.Rows = slices.DeleteFunc(l.Rows, func(r sandboxRow) bool { return r.App != "" })
	}
	return l
}

type sandboxPage struct {
	CSRF  string
	App   string
	Rows  []sandboxRow
	Stop  bool
	Start bool

	Limited bool
}

func (f *Front) sandboxView(w http.ResponseWriter, r *http.Request, sess Session, app string) bool {
	snap, err := f.Backend.ListApps(r.Context(), &dashpb.ListAppsRequest{Caller: callerOf(sess)})
	if err != nil {
		return false
	}
	data := sandboxPage{CSRF: sess.CSRF, App: app, Start: true, Limited: f.limitOf(sess) != nil}
	if list := sandboxesOf(snap.GetSandboxes(), time.Now()); list != nil {
		for _, b := range list.Rows {
			if b.App != app {
				continue
			}
			data.Rows = append(data.Rows, b)
			data.Stop = data.Stop || !strings.EqualFold(b.State, "Stopped")
			data.Start = data.Start && !strings.EqualFold(b.State, "Running")
		}
	}
	if len(data.Rows) == 0 {
		return false
	}
	f.log().Info("app.status", "caller", sess.Email, "oid", sess.UserID, "env", f.Env, "app", app, "via", "dashboard")
	if r.URL.Query().Get("part") == "state" {
		f.fragment(w, "sandbox.html", "state", data, snap.GetCollectedUnixMs())
		return true
	}
	f.render(w, http.StatusOK, "sandbox.html", page{Title: app, Me: sess.Email, CSRF: sess.CSRF, Notice: notices[r.URL.Query().Get("done")], Data: data, Collected: fromMs(snap.GetCollectedUnixMs()), Stale: staleNote(snap), Live: true, Version: snap.GetVersion(), Back: r.URL.RequestURI()})
	return true
}
