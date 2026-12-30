package front

import (
	"net/http"
	"slices"

	"github.com/orbelle/shipelle/internal/dashpb"
	"github.com/orbelle/shipelle/internal/secretname"
)

const globalScope = "global"

type accessRow struct {
	Name         string
	Marked       bool
	ByDefault    bool
	OperatorOnly bool
	Inherited    string
}

func inheritedLabel(def string) string {
	if def == "operator" {
		return "Inherited (operator only)"
	}
	return "Inherited (all)"
}

type accessView struct {
	CSRF      string
	Scope     string
	Action    string
	Default   string
	Rows      []accessRow
	UpdatedBy string
	Updated   string
	Error     string
	ReadOnly  bool
	Agent     bool
}

type settingsPage struct {
	CSRF   string
	Agent  bool
	S      *dashpb.Settings
	Error  string
	Global *accessView
}

func toAccessView(csrf, action string, a *dashpb.SecretAccess) *accessView {
	v := &accessView{CSRF: csrf, Scope: a.GetScope(), Action: action, Default: a.GetAccessDefault(), UpdatedBy: a.GetUpdatedBy(), Updated: a.GetUpdated()}
	if v.Default == "" {
		v.Default = "all"
	}
	for _, n := range a.GetNames() {
		marked := slices.Contains(a.GetOperatorOnly(), n)
		byDefault := v.Default == "operator"
		v.Rows = append(v.Rows, accessRow{Name: n, Marked: marked, ByDefault: byDefault, OperatorOnly: marked || byDefault, Inherited: inheritedLabel(v.Default)})
	}
	return v
}

func (f *Front) accessOf(r *http.Request, sess Session, scope, action string) *accessView {
	a, err := f.Backend.GetSecretAccess(r.Context(), &dashpb.GetSecretAccessRequest{Caller: callerOf(sess), Scope: scope})
	if err != nil {
		_, msg := grpcHTTP(err)
		return &accessView{CSRF: sess.CSRF, Scope: scope, Action: action, Error: "Could not read the secret access: " + msg}
	}
	v := toAccessView(sess.CSRF, action, a)
	v.Agent = sess.Agent
	v.ReadOnly = sess.Agent || scope == globalScope && f.limitOf(sess) != nil
	return v
}

func (f *Front) formOK(w http.ResponseWriter, r *http.Request, sess Session, what string) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if !csrfOK(r, sess) {
		f.log().Warn("dashboard.csrf refused", "caller", sess.Email, "action", what)
		f.failPage(w, http.StatusForbidden, "The form expired. Reload the page and try again.", &sess)
		return false
	}
	if sess.Agent {
		f.failPage(w, http.StatusForbidden, "The agent key is read-only: it loads pages and takes no action.", &sess)
		return false
	}
	return true
}

func (f *Front) changeAccess(w http.ResponseWriter, r *http.Request, sess Session, scope, back string) {
	if !f.formOK(w, r, sess, "secrets-access") {
		return
	}
	req := &dashpb.SetSecretAccessRequest{Caller: callerOf(sess), Scope: scope}
	switch def := r.PostFormValue("default"); def {
	case "":
	case "all", "operator":
		req.AccessDefault = def
	default:
		f.failPage(w, http.StatusBadRequest, "The default is all or operator.", &sess)
		return
	}
	if name := r.PostFormValue("name"); name != "" {
		if err := secretname.CheckSecret(name); err != nil {
			f.failPage(w, http.StatusBadRequest, err.Error(), &sess)
			return
		}
		switch r.PostFormValue("mark") {
		case "operator":
			req.OperatorOnly = []string{name}
		case "all":
			req.All = []string{name}
		default:
			f.failPage(w, http.StatusBadRequest, "Mark the secret operator or all.", &sess)
			return
		}
	}
	if req.AccessDefault == "" && len(req.OperatorOnly) == 0 && len(req.All) == 0 {
		f.failPage(w, http.StatusBadRequest, "Nothing to change.", &sess)
		return
	}
	if _, err := f.Backend.SetSecretAccess(r.Context(), req); err != nil {
		code, msg := grpcHTTP(err)
		f.failPage(w, code, msg, &sess)
		return
	}
	f.log().Info("secrets.access", "caller", sess.Email, "oid", sess.UserID, "env", f.Env, "app", scope, "via", "dashboard")
	http.Redirect(w, r, back+"?done=access", http.StatusSeeOther)
}

func (f *Front) appSecretsAccess(w http.ResponseWriter, r *http.Request, sess Session) {
	app := r.PathValue("app")
	if err := secretname.CheckApp(app); err != nil {
		f.failPage(w, http.StatusBadRequest, err.Error(), &sess)
		return
	}
	f.changeAccess(w, r, sess, app, "/apps/"+app)
}

func (f *Front) globalSecretsAccess(w http.ResponseWriter, r *http.Request, sess Session) {
	f.changeAccess(w, r, sess, globalScope, "/settings")
}

func (f *Front) settingsView(w http.ResponseWriter, r *http.Request, sess Session) {
	data := settingsPage{CSRF: sess.CSRF, Agent: sess.Agent}
	s, err := f.Backend.GetSettings(r.Context(), &dashpb.GetSettingsRequest{Caller: callerOf(sess)})
	if err != nil {
		_, data.Error = grpcHTTP(err)
	} else {
		data.S = s
	}
	data.Global = f.accessOf(r, sess, globalScope, "/settings/global-access")
	f.log().Info("settings.view", "caller", sess.Email, "oid", sess.UserID, "env", f.Env, "via", "dashboard")
	f.render(w, http.StatusOK, "settings.html", page{Title: "Settings", Me: sess.Email, CSRF: sess.CSRF, Notice: notices[r.URL.Query().Get("done")], Data: data})
}

func (f *Front) userSetting(w http.ResponseWriter, r *http.Request, sess Session) {
	if !f.formOK(w, r, sess, "settings.user") {
		return
	}
	agents := r.PostFormValue("agents")
	if agents != "allow" && agents != "deny" && agents != "default" {
		f.failPage(w, http.StatusBadRequest, "Choose allow, deny or the company default.", &sess)
		return
	}
	if _, err := f.Backend.SetUserSetting(r.Context(), &dashpb.SetUserSettingRequest{Caller: callerOf(sess), Agents: agents}); err != nil {
		code, msg := grpcHTTP(err)
		f.failPage(w, code, msg, &sess)
		return
	}
	http.Redirect(w, r, "/settings?done=user", http.StatusSeeOther)
}

func (f *Front) companySetting(w http.ResponseWriter, r *http.Request, sess Session) {
	if !f.formOK(w, r, sess, "settings.company") {
		return
	}
	def := r.PostFormValue("company_default")
	if def != "allow" && def != "deny" {
		f.failPage(w, http.StatusBadRequest, "The company default is allow or deny.", &sess)
		return
	}
	req := &dashpb.SetCompanySettingRequest{Caller: callerOf(sess), CompanyDefault: def, DenyAll: r.PostFormValue("deny_all") == "yes"}
	if _, err := f.Backend.SetCompanySetting(r.Context(), req); err != nil {
		code, msg := grpcHTTP(err)
		f.failPage(w, code, msg, &sess)
		return
	}
	http.Redirect(w, r, "/settings?done=company", http.StatusSeeOther)
}
