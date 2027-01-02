package front

import (
	"context"
	"crypto/subtle"
	"embed"
	"errors"
	"html/template"
	"io/fs"
	"log/slog"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sync/singleflight"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/orbelle/shipelle/internal/buildinfo"
	"github.com/orbelle/shipelle/internal/dashpb"
	"github.com/orbelle/shipelle/internal/secretname"
)

//go:embed templates static
var dashFiles embed.FS

const ContentPolicy = "default-src 'none'; script-src 'self'; connect-src 'self'; style-src 'self'; img-src 'self'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'"

var LogWindows = []string{"15m", "1h", "6h", "24h"}

var staticFiles = map[string]bool{"site.css": true, "favicon.svg": true, "favicon.ico": true, "live.js": true, "theme.js": true}

var pages = parsePages("signin.html", "install.html", "apps.html", "data_sources.html", "app.html", "sandbox.html", "logs.html", "load.html", "signed_out.html", "error.html", "settings.html")

func parsePages(names ...string) map[string]*template.Template {
	funcs := template.FuncMap{
		"footer": buildinfo.Footer,
		"when": func(t time.Time) string {
			if t.IsZero() || t.Year() < 2000 {
				return ""
			}
			return t.UTC().Format("2006-01-02 15:04 UTC")
		},
		"clock": func(t time.Time) string { return t.UTC().Format("15:04:05") },
		"https": func(u string) bool { return strings.HasPrefix(u, "https://") },
	}
	out := map[string]*template.Template{}
	for _, n := range names {
		out[n] = template.Must(template.New(n).Funcs(funcs).ParseFS(dashFiles, "templates/layout.html", "templates/"+n))
	}
	return out
}

type Front struct {
	Env         string
	PublicURL   string
	Domain      string
	SignIn      SignIn
	Sessions    *Sessions
	AgentKey    AgentKey
	Admit       func(email string) error
	LimitOf     func(email string) []string
	Backend     dashpb.DashboardClient
	Install     func() *InstallPanel
	Log         *slog.Logger
	KeepAlive   time.Duration
	DestroyWait time.Duration
	refreshing  singleflight.Group
}

type page struct {
	Title     string
	Env       string
	Me        string
	CSRF      string
	Notice    string
	Error     string
	Data      any
	Install   *InstallPanel
	Collected time.Time
	Stale     string
	Live      bool
	Version   uint64
	Back      string
}

type appPage struct {
	CSRF         string
	App          Status
	Secrets      []string
	SecretsError string
	Access       *accessView
	Limited      bool
	DataSources  appSources
	Since        string
	Windows      []string
}

type logsPage struct {
	Name      string
	Windows   []string
	Lines     []Line
	LogsError string
	Since     string
}

func pageHeaders(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", ContentPolicy)
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "same-origin")
		w.Header().Set("Cache-Control", "no-store")
		h.ServeHTTP(w, r)
	})
}

func (f *Front) log() *slog.Logger {
	if f.Log == nil {
		return slog.New(slog.DiscardHandler)
	}
	return f.Log
}

func (f *Front) Register(mux *http.ServeMux) {
	page := func(h http.Handler) http.Handler { return pageHeaders(f.readOnlyKey(h)) }
	mux.Handle("GET /{$}", page(http.HandlerFunc(f.home)))
	mux.Handle("GET /install", page(f.signedIn(f.installPage)))
	mux.Handle("GET /landing", page(f.signedIn(f.landing)))
	mux.Handle("GET /login", page(http.HandlerFunc(f.login)))
	mux.Handle("POST /logout", page(f.sameOrigin(f.logout)))
	mux.Handle("GET /signed-out", page(http.HandlerFunc(f.signedOut)))
	mux.Handle("GET /events", page(f.signedIn(f.events)))
	mux.Handle("POST /refresh", page(f.sameOrigin(f.signedIn(f.refresh))))
	mux.Handle("GET /data-sources", page(f.signedIn(f.dataSources)))
	mux.Handle("GET /apps/{app}", page(f.signedIn(f.appView)))
	mux.Handle("GET /apps/{app}/logs", page(f.signedIn(f.appLogs)))
	mux.Handle("GET /apps/{app}/load", page(f.signedIn(f.appLoad)))
	mux.Handle("POST /apps/{app}/secrets-access", page(f.sameOrigin(f.signedIn(f.appSecretsAccess))))
	mux.Handle("POST /apps/{app}/{action}", page(f.sameOrigin(f.signedIn(f.appAction))))
	mux.Handle("GET /settings", page(f.signedIn(f.settingsView)))
	mux.Handle("POST /settings/user", page(f.sameOrigin(f.signedIn(f.userSetting))))
	mux.Handle("POST /settings/company", page(f.sameOrigin(f.signedIn(f.companySetting))))
	mux.Handle("POST /settings/global-access", page(f.sameOrigin(f.signedIn(f.globalSecretsAccess))))
	static, err := fs.Sub(dashFiles, "static")
	if err != nil {
		panic(err)
	}
	serve := func(w http.ResponseWriter, r *http.Request, name string) {
		if !staticFiles[name] {
			http.NotFound(w, r)
			return
		}
		if strings.HasSuffix(name, ".ico") {
			w.Header().Set("Content-Type", "image/x-icon")
		}
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeFileFS(w, r, static, name)
	}
	mux.Handle("GET /static/{file}", page(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		serve(w, r, r.PathValue("file"))
	})))
	for _, icon := range []string{"favicon.svg", "favicon.ico"} {
		mux.Handle("GET /"+icon, page(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			serve(w, r, icon)
		})))
	}
}

func (f *Front) render(w http.ResponseWriter, code int, name string, p page) {
	p.Env = f.Env
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(code)
	if err := pages[name].ExecuteTemplate(w, "layout", p); err != nil {
		f.log().Error("dashboard.render", "page", name, "error", err.Error())
	}
}

func (f *Front) failPage(w http.ResponseWriter, code int, msg string, sess *Session) {
	p := page{Title: http.StatusText(code), Error: msg}
	if sess != nil {
		p.Me, p.CSRF = sess.Email, sess.CSRF
	}
	f.render(w, code, "error.html", p)
}

func fromSameOrigin(publicURL, origin, fetchSite string) bool {
	switch fetchSite {
	case "same-origin":
		return true
	case "cross-site", "same-site":
		return false
	}
	return origin == "" || origin == publicURL
}

func (f *Front) sameOrigin(next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if origin := r.Header.Get("Origin"); !fromSameOrigin(f.PublicURL, origin, r.Header.Get("Sec-Fetch-Site")) {
			f.log().Warn("dashboard.cross-origin", "origin", origin, "path", r.URL.Path)
			f.failPage(w, http.StatusForbidden, "Cross-origin request refused.", nil)
			return
		}
		next(w, r)
	})
}

func isRead(r *http.Request) bool {
	return r.Method == http.MethodGet || r.Method == http.MethodHead
}

func agentMay(r *http.Request) bool {
	return isRead(r) || (r.Method == http.MethodPost && r.URL.Path == "/refresh")
}

func (f *Front) readOnlyKey(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" && !agentMay(r) {
			f.log().Warn("dashboard.agent refused", "method", r.Method, "path", r.URL.Path, "reason", "the agent key is read-only")
			f.failPage(w, http.StatusForbidden, "The agent key is read-only: it loads pages and takes no action.", nil)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (f *Front) agentSession(w http.ResponseWriter, r *http.Request) (Session, bool) {
	if !agentMay(r) || !f.AgentKey.Admits(r.Header.Get("Authorization")) {
		f.log().Warn("dashboard.agent refused", "method", r.Method, "path", r.URL.Path, "reason", "not the agent key")
		f.failPage(w, http.StatusUnauthorized, "The agent key was refused.", nil)
		return Session{}, false
	}
	f.log().Info("dashboard.agent admitted", "method", r.Method, "path", r.URL.Path)
	return Session{Email: agentShown, UserID: "agent-key", Agent: true}, true
}

func (f *Front) admitted(w http.ResponseWriter, r *http.Request, sess Session) bool {
	if f.Admit == nil {
		return true
	}
	err := f.Admit(sess.Email)
	if err != nil {
		f.log().Warn("denied", "caller", sess.Email, "oid", sess.UserID, "method", r.Method, "path", r.URL.Path, "status", http.StatusForbidden, "reason", err.Error(), "via", "dashboard")
		f.failPage(w, http.StatusForbidden, err.Error(), &sess)
	}
	return err == nil
}

func (f *Front) signedIn(h func(http.ResponseWriter, *http.Request, Session)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			if sess, ok := f.agentSession(w, r); ok {
				h(w, r, sess)
			}
			return
		}
		sess, ok := f.Sessions.Get(w, r)
		if !ok {
			if r.Method == http.MethodGet {
				http.Redirect(w, r, "/", http.StatusSeeOther)
				return
			}
			f.failPage(w, http.StatusUnauthorized, "You are signed out. Sign in again.", nil)
			return
		}
		if f.admitted(w, r, sess) {
			h(w, r, sess)
		}
	}
}

func (f *Front) limitOf(sess Session) []string {
	if f.LimitOf == nil {
		return nil
	}
	return f.LimitOf(sess.Email)
}

func callerOf(sess Session) *dashpb.Caller {
	return &dashpb.Caller{Name: sess.Email, Oid: sess.UserID}
}

func (f *Front) home(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "" {
		f.signedIn(f.appList)(w, r)
		return
	}
	q := r.URL.Query()
	if q.Has("code") || q.Has("state") || q.Has("error") {
		f.callback(w, r)
		return
	}
	sess, ok := f.Sessions.Get(w, r)
	if !ok {
		f.render(w, http.StatusOK, "signin.html", page{Title: "Sign in", Data: f.Domain})
		return
	}
	if f.admitted(w, r, sess) {
		f.appList(w, r, sess)
	}
}

func grpcHTTP(err error) (int, string) {
	st := status.Convert(err)
	switch st.Code() {
	case codes.NotFound:
		return http.StatusNotFound, st.Message()
	case codes.InvalidArgument:
		return http.StatusBadRequest, st.Message()
	case codes.FailedPrecondition:
		return http.StatusConflict, st.Message()
	case codes.PermissionDenied:
		return http.StatusForbidden, st.Message()
	}
	return http.StatusBadGateway, st.Message()
}

func staleNote(snap interface{ GetError() string }) string {
	if e := snap.GetError(); e != "" {
		return "The last collect failed (" + e + "); this is the collection before it."
	}
	return ""
}

func (f *Front) appList(w http.ResponseWriter, r *http.Request, sess Session) {
	snap, err := f.Backend.ListApps(r.Context(), &dashpb.ListAppsRequest{Caller: callerOf(sess)})
	if err != nil {
		_, msg := grpcHTTP(err)
		f.log().Error("apps.list", "caller", sess.Email, "error", msg)
		f.failPage(w, http.StatusBadGateway, "Could not list the apps: "+msg, &sess)
		return
	}
	list := make([]App, 0, len(snap.GetApps()))
	for _, a := range snap.GetApps() {
		list = append(list, appOf(a))
	}
	list = append(list, sandboxApps(snap.GetSandboxes())...)
	if limit := f.limitOf(sess); limit != nil {
		for i := range list {
			list[i].Outside = !slices.Contains(limit, list[i].Name)
		}
	}
	f.log().Info("apps.list", "caller", sess.Email, "oid", sess.UserID, "env", f.Env, "via", "dashboard", "collected", snap.GetCollectedUnixMs())
	data := buildAppList(list, r.URL.Query())
	data.Sandboxes = sandboxesOf(snap.GetSandboxes(), time.Now()).notDeployed()
	switch part := r.URL.Query().Get("part"); {
	case part == "rows":
		f.fragment(w, "apps.html", "rows", data, snap.GetCollectedUnixMs())
		return
	case part == "sandboxes" && data.Sandboxes != nil:
		f.fragment(w, "apps.html", "sandboxes", data.Sandboxes, snap.GetCollectedUnixMs())
		return
	}
	f.render(w, http.StatusOK, "apps.html", page{Title: "Apps", Me: sess.Email, CSRF: sess.CSRF, Notice: listNotice(r), Data: data, Collected: fromMs(snap.GetCollectedUnixMs()), Stale: staleNote(snap), Live: true, Version: snap.GetVersion(), Back: r.URL.RequestURI()})
}

const (
	RepositoryKept   = "destroy, repository kept"
	RepositoryShared = "destroy, shared repository kept"
)

var keptBecause = map[string]string{"repository": "something else runs an image of it", "shared": "it is a shared image"}

func listNotice(r *http.Request) string {
	q := r.URL.Query()
	if q.Get("done") != "destroy" || secretname.CheckApp(q.Get("app")) != nil {
		return ""
	}
	note := "Deleted " + q.Get("app") + ". The apps list shows it until the next collect."
	if why := keptBecause[q.Get("kept")]; why != "" {
		note += " Its registry repository apps/" + q.Get("app") + " is kept, because " + why + ". Someone without a limit removes it with shipelle destroy " + q.Get("app") + "."
	}
	return note
}

func (f *Front) login(w http.ResponseWriter, r *http.Request) {
	state, verifier := randomToken(24), randomToken(48)
	target, err := f.SignIn.AuthURL(r.Context(), state, verifier, f.PublicURL+"/")
	if err != nil {
		f.log().Error("dashboard.signin", "error", err.Error())
		f.failPage(w, http.StatusBadGateway, "Sign-in is not reachable right now. Try again.", nil)
		return
	}
	http.SetCookie(w, f.Sessions.cookie(stateCookie, state+"."+verifier, "/", 600))
	http.Redirect(w, r, target, http.StatusFound)
}

func (f *Front) callback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	c, err := r.Cookie(stateCookie)
	state := q.Get("state")
	http.SetCookie(w, f.Sessions.cookie(stateCookie, "", "/", -1))
	saved, verifier, _ := strings.Cut(cookieValue(c, err), ".")
	if err != nil || state == "" || verifier == "" || subtle.ConstantTimeCompare([]byte(saved), []byte(state)) != 1 {
		f.log().Warn("dashboard.signin refused", "reason", "state does not match")
		f.failPage(w, http.StatusBadRequest, "Sign-in expired or did not start here. Sign in again.", nil)
		return
	}
	code := q.Get("code")
	if code == "" {
		f.failPage(w, http.StatusBadRequest, "Sign-in did not complete. Sign in again.", nil)
		return
	}
	id, err := f.SignIn.Authenticate(r.Context(), code, verifier, f.PublicURL+"/")
	switch {
	case errors.Is(err, ErrImpersonated):
		f.log().Warn("dashboard.signin refused", "reason", "impersonation")
		f.failPage(w, http.StatusForbidden, "An impersonated sign-in is refused.", nil)
		return
	case errors.Is(err, ErrNoVerifiedEmail):
		f.log().Warn("dashboard.signin refused", "reason", "email not verified")
		f.failPage(w, http.StatusForbidden, "Verify your email address, then sign in again.", nil)
		return
	case err != nil:
		f.log().Error("dashboard.signin", "error", err.Error())
		f.failPage(w, http.StatusBadGateway, "Sign-in failed. Try again.", nil)
		return
	}
	if !inDomain(id.Email, f.Domain) {
		f.log().Warn("dashboard.signin refused", "caller", id.Email, "reason", "not @"+f.Domain)
		f.failPage(w, http.StatusForbidden, "The shipelle dashboard is only for @"+f.Domain+" addresses.", nil)
		return
	}
	if _, err := f.Sessions.Create(w, id); err != nil {
		f.log().Error("dashboard.signin", "caller", id.Email, "error", err.Error())
		f.failPage(w, http.StatusInternalServerError, "Sign-in failed. Try again.", nil)
		return
	}
	f.log().Info("dashboard.signin", "caller", id.Email, "oid", id.UserID, "env", f.Env)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (f *Front) landing(w http.ResponseWriter, r *http.Request, _ Session) {
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (f *Front) installPage(w http.ResponseWriter, r *http.Request, sess Session) {
	var panel *InstallPanel
	if f.Install != nil {
		panel = f.Install()
	}
	f.render(w, http.StatusOK, "install.html", page{Title: "Install the CLI", Me: sess.Email, CSRF: sess.CSRF, Install: panel})
}

func csrfOK(r *http.Request, sess Session) bool {
	tok := r.PostFormValue("csrf")
	return tok != "" && subtle.ConstantTimeCompare([]byte(tok), []byte(sess.CSRF)) == 1
}

func (f *Front) logout(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	sess, ok := f.Sessions.Peek(r)
	if ok && !csrfOK(r, sess) {
		f.failPage(w, http.StatusForbidden, "The form expired. Reload the page and try again.", &sess)
		return
	}
	f.Sessions.Delete(w, r)
	if ok {
		revoked := "yes"
		if sess.Refresh != "" {
			if err := f.SignIn.Revoke(r.Context(), sess.Refresh); err != nil {
				revoked = "failed: " + err.Error()
			}
		}
		f.log().Info("dashboard.signout", "caller", sess.Email, "oid", sess.UserID, "env", f.Env, "revoked", revoked)
	}
	http.Redirect(w, r, "/signed-out", http.StatusSeeOther)
}

func (f *Front) signedOut(w http.ResponseWriter, r *http.Request) {
	f.render(w, http.StatusOK, "signed_out.html", page{Title: "Signed out"})
}

var notices = map[string]string{
	"scale":   "Scale requested.",
	"restart": "Restart requested.",
	"stop":    "Stop requested.",
	"start":   "Start requested.",
	"refresh": "Refresh requested.",
	"access":  "Secret access saved.",
	"user":    "Your setting is saved.",
	"company": "The company setting is saved.",
}

func sinceOf(r *http.Request) string {
	for _, v := range LogWindows {
		if r.URL.Query().Get("since") == v {
			return v
		}
	}
	return "1h"
}

func (f *Front) appView(w http.ResponseWriter, r *http.Request, sess Session) {
	app := r.PathValue("app")
	if err := secretname.CheckApp(app); err != nil {
		f.failPage(w, http.StatusBadRequest, err.Error(), &sess)
		return
	}
	d, err := f.Backend.GetApp(r.Context(), &dashpb.GetAppRequest{Name: app, Caller: callerOf(sess)})
	if err != nil {
		code, msg := grpcHTTP(err)
		if code == http.StatusNotFound && f.sandboxView(w, r, sess, app) {
			return
		}
		if code == http.StatusNotFound {
			msg = "app " + app + " not found in env " + f.Env
			if r.URL.Query().Get("part") == "state" {
				f.fragment(w, "error.html", "gone", msg, 0)
				return
			}
		} else if code != http.StatusForbidden {
			f.log().Error("app.status", "caller", sess.Email, "app", app, "error", msg)
		}
		f.failPage(w, code, msg, &sess)
		return
	}
	f.log().Info("app.status", "caller", sess.Email, "oid", sess.UserID, "env", f.Env, "app", app, "via", "dashboard")
	data := appPage{CSRF: sess.CSRF, App: statusOf(d), Since: sinceOf(r), Windows: LogWindows, Limited: f.limitOf(sess) != nil, DataSources: f.sourcesOf(r, sess, app)}
	switch {
	case d.GetSecretsError() != "":
		data.SecretsError = d.GetSecretsError()
	default:
		data.Secrets = append([]string(nil), d.GetSecretNames()...)
		sort.Strings(data.Secrets)
		data.Access = f.accessOf(r, sess, app, "/apps/"+app+"/secrets-access")
	}
	if r.URL.Query().Get("part") == "state" {
		f.fragment(w, "app.html", "state", data, d.GetCollectedUnixMs())
		return
	}
	f.render(w, http.StatusOK, "app.html", page{Title: app, Me: sess.Email, CSRF: sess.CSRF, Notice: notices[r.URL.Query().Get("done")], Data: data, Collected: fromMs(d.GetCollectedUnixMs()), Live: true, Version: d.GetVersion(), Back: r.URL.RequestURI()})
}

func (f *Front) appLogs(w http.ResponseWriter, r *http.Request, sess Session) {
	app := r.PathValue("app")
	if err := secretname.CheckApp(app); err != nil {
		f.failPage(w, http.StatusBadRequest, err.Error(), &sess)
		return
	}
	data := logsPage{Name: app, Since: sinceOf(r), Windows: LogWindows}
	logs, err := f.Backend.AppLogs(r.Context(), &dashpb.AppLogsRequest{Name: app, Since: data.Since, Caller: callerOf(sess)})
	if err != nil {
		var code int
		if code, data.LogsError = grpcHTTP(err); code == http.StatusForbidden {
			f.failPage(w, code, data.LogsError, &sess)
			return
		}
	}
	for _, l := range logs.GetLines() {
		data.Lines = append(data.Lines, Line{Time: fromMs(l.GetTimeUnixMs()), Revision: l.GetRevision(), Stream: l.GetStream(), Line: l.GetLine()})
	}
	if r.URL.Query().Get("part") == "1" {
		f.fragment(w, "logs.html", "logs", data, 0)
		return
	}
	f.render(w, http.StatusOK, "logs.html", page{Title: app + " logs", Me: sess.Email, CSRF: sess.CSRF, Data: data})
}

func (f *Front) appAction(w http.ResponseWriter, r *http.Request, sess Session) {
	app, action := r.PathValue("app"), r.PathValue("action")
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if !csrfOK(r, sess) {
		f.log().Warn("dashboard.csrf refused", "caller", sess.Email, "app", app, "action", action)
		f.failPage(w, http.StatusForbidden, "The form expired. Reload the page and try again.", &sess)
		return
	}
	if err := secretname.CheckApp(app); err != nil {
		f.failPage(w, http.StatusBadRequest, err.Error(), &sess)
		return
	}
	req := &dashpb.ActRequest{App: app, Action: action, Caller: callerOf(sess)}
	switch action {
	case "scale":
		min, err1 := strconv.Atoi(r.PostFormValue("min"))
		max, err2 := strconv.Atoi(r.PostFormValue("max"))
		if err1 != nil || err2 != nil {
			f.failPage(w, http.StatusBadRequest, "min and max must be whole numbers", &sess)
			return
		}
		req.Min, req.Max = int32(min), int32(max)
		w = Slow(w, r)
	case "restart", "stop":
		if r.PostFormValue("confirm") != app {
			f.failPage(w, http.StatusBadRequest, "Tick the box to confirm "+action+" of "+app+".", &sess)
			return
		}
		w = Slow(w, r)
	case "start":
		w = Slow(w, r)
	case "destroy":
		if r.PostFormValue("confirm") != app {
			f.failPage(w, http.StatusBadRequest, "Type "+app+" to confirm its deletion: nothing deleted.", &sess)
			return
		}
		req.Confirm = app
		if f.DestroyWait > 0 {
			_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(f.DestroyWait))
		}
	default:
		f.failPage(w, http.StatusNotFound, "No such action.", &sess)
		return
	}
	res, err := f.Backend.Act(r.Context(), req)
	if err != nil {
		code, msg := grpcHTTP(err)
		f.failPage(w, code, msg, &sess)
		return
	}
	if action == "destroy" {
		to := "/?done=destroy&app=" + app
		switch res.GetOutcome() {
		case RepositoryKept:
			to += "&kept=repository"
		case RepositoryShared:
			to += "&kept=shared"
		}
		http.Redirect(w, r, to, http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/apps/"+app+"?done="+action, http.StatusSeeOther)
}

func (f *Front) fragment(w http.ResponseWriter, page, name string, data any, collected int64) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if collected != 0 {
		w.Header().Set("X-Collected", fromMs(collected).Format("15:04:05"))
	}
	if err := pages[page].ExecuteTemplate(w, name, data); err != nil {
		f.log().Error("dashboard.render", "page", page, "part", name, "error", err.Error())
	}
}

func cookieValue(c *http.Cookie, err error) string {
	if err != nil || c == nil {
		return ""
	}
	return c.Value
}

func backTo(raw string) string {
	if raw == "" || !strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "//") || strings.Contains(raw, "\\") {
		return "/"
	}
	return raw
}

type refreshReply struct {
	CollectID uint64 `json:"collect_id"`
	Started   bool   `json:"started"`
}

func (f *Front) startRefresh(ctx context.Context, sess Session) (refreshReply, bool, error) {
	v, err, shared := f.refreshing.Do("refresh", func() (any, error) {
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		rep, err := f.Backend.Refresh(rctx, &dashpb.RefreshRequest{Reason: "dashboard", Caller: callerOf(sess)})
		if err != nil {
			return refreshReply{}, err
		}
		return refreshReply{CollectID: rep.GetCollectId(), Started: rep.GetStarted()}, nil
	})
	if err != nil {
		return refreshReply{}, shared, err
	}
	return v.(refreshReply), shared, nil
}
