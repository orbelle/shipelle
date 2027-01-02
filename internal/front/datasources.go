package front

import (
	"net/http"
	"slices"
	"strings"

	"github.com/orbelle/shipelle/internal/dashpb"
)

const sourcesPending = "The data sources have not been read since the server started."

type sourceKind struct {
	kind       dashpb.DataSourceKind
	name, many string
	ofApps     string
}

var sourceKinds = []sourceKind{
	{dashpb.DataSourceKind_DATA_SOURCE_KIND_POSTGRES, "Postgres database", "Postgres databases", " that your apps are attached to"},
	{dashpb.DataSourceKind_DATA_SOURCE_KIND_REDIS, "Redis", "Redis", ""},
	{dashpb.DataSourceKind_DATA_SOURCE_KIND_BUCKET, "bucket", "buckets", " of your apps"},
	{dashpb.DataSourceKind_DATA_SOURCE_KIND_DATA_SET, "data set", "data sets", ""},
}

var answerWords = map[dashpb.Answer]string{
	dashpb.Answer_ANSWER_YES:         "yes",
	dashpb.Answer_ANSWER_NO:          "no",
	dashpb.Answer_ANSWER_UNSPECIFIED: "not checked",
}

type sourceRow struct {
	Name    string
	Kind    string
	Host    string
	Answers string
	Apps    []string
}

type sourceGroup struct {
	Kind   string
	Rows   []sourceRow
	Note   string
	Absent string
}

type sourcesPage struct {
	Pending bool
	Kinds   []sourceGroup
}

type appSources struct {
	Rows    []sourceRow
	Pending bool
	Note    string
}

func unreadNote(many string) string {
	return "The " + many + " could not be read. The log of the shipelle server says why."
}

func sourcesPageOf(all *dashpb.DataSources, limited bool) sourcesPage {
	if all.GetPending() {
		return sourcesPage{Pending: true, Kinds: []sourceGroup{{Note: sourcesPending}}}
	}
	var out sourcesPage
	for _, k := range sourceKinds {
		g := sourceGroup{Kind: k.name}
		for _, d := range all.GetList() {
			if d.GetKind() == k.kind {
				g.Rows = append(g.Rows, sourceRow{Name: d.GetName(), Kind: k.name, Host: d.GetHost(), Answers: answerWords[d.GetAnswer()], Apps: d.GetApps()})
			}
		}
		switch {
		case slices.Contains(all.GetUnread(), k.kind):
			g.Note = unreadNote(k.many)
		case len(g.Rows) == 0 && limited:
			g.Absent = "No " + k.many + k.ofApps + " in this environment."
		case len(g.Rows) == 0:
			g.Absent = "No " + k.many + " in this environment."
		}
		out.Kinds = append(out.Kinds, g)
	}
	return out
}

func (f *Front) dataSources(w http.ResponseWriter, r *http.Request, sess Session) {
	all, err := f.Backend.ListDataSources(r.Context(), &dashpb.ListDataSourcesRequest{Caller: callerOf(sess)})
	if err != nil {
		code, msg := grpcHTTP(err)
		f.log().Error("datasources.list", "caller", sess.Email, "error", msg)
		f.failPage(w, code, "Could not list the data sources: "+msg, &sess)
		return
	}
	f.log().Info("datasources.list", "caller", sess.Email, "oid", sess.UserID, "env", f.Env, "via", "dashboard")
	data := sourcesPageOf(all, f.limitOf(sess) != nil)
	if r.URL.Query().Get("part") == "sources" {
		f.fragment(w, "data_sources.html", "sources", data, all.GetCollectedUnixMs())
		return
	}
	f.render(w, http.StatusOK, "data_sources.html", page{Title: "Data sources", Me: sess.Email, CSRF: sess.CSRF, Data: data, Collected: fromMs(all.GetCollectedUnixMs()), Stale: staleNote(all), Live: true, Version: all.GetVersion(), Back: r.URL.RequestURI()})
}

func (f *Front) sourcesOf(r *http.Request, sess Session, app string) appSources {
	all, err := f.Backend.ListDataSources(r.Context(), &dashpb.ListDataSourcesRequest{Caller: callerOf(sess)})
	if err != nil {
		f.log().Error("datasources.list", "caller", sess.Email, "app", app, "error", err.Error())
		return appSources{Note: unreadNote("data sources")}
	}
	out := appSources{Pending: all.GetPending()}
	var notes []string
	for _, g := range sourcesPageOf(all, false).Kinds {
		for _, row := range g.Rows {
			if slices.Contains(row.Apps, app) {
				out.Rows = append(out.Rows, row)
			}
		}
		if g.Note != "" {
			notes = append(notes, g.Note)
		}
	}
	out.Note = strings.Join(notes, " ")
	return out
}
