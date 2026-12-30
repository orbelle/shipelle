package front

import (
	"fmt"
	"net/http"

	"github.com/orbelle/shipelle/internal/dashpb"
	"github.com/orbelle/shipelle/internal/secretname"
)

type loadPage struct {
	Name    string
	Missing bool
	Facts   []loadFact
}

type loadFact struct {
	Name, Key, Value string
}

func countOf(m *dashpb.Metric) string {
	return fmt.Sprintf("%.0f", m.GetTotal())
}

func averageOf(m *dashpb.Metric, format string, unit float64) string {
	if m == nil || m.Average == nil {
		return "no data"
	}
	return fmt.Sprintf(format+" average, "+format+" highest", m.GetAverage()/unit, m.GetMaximum()/unit)
}

func loadFacts(l *dashpb.Load) []loadFact {
	replicas := "no data"
	if r := l.GetReplicas(); r != nil && r.Maximum != nil {
		replicas = fmt.Sprintf("%.0f at most in one revision", r.GetMaximum())
	}
	return []loadFact{
		{"Requests", "requests", countOf(l.GetRequests())},
		{"Errors", "errors", countOf(l.GetErrors()) + " (status 5xx)"},
		{"Response time", "response-time", averageOf(l.GetResponseMs(), "%.0f ms", 1)},
		{"CPU of a replica", "cpu", averageOf(l.GetNanoCores(), "%.3f cores", 1e9)},
		{"Memory of a replica", "memory", averageOf(l.GetMemoryBytes(), "%.0f MiB", 1<<20)},
		{"Replicas", "replicas", replicas},
	}
}

func (f *Front) appLoad(w http.ResponseWriter, r *http.Request, sess Session) {
	app := r.PathValue("app")
	if err := secretname.CheckApp(app); err != nil {
		f.failPage(w, http.StatusBadRequest, err.Error(), &sess)
		return
	}
	data := loadPage{Name: app}
	l, err := f.Backend.AppLoad(r.Context(), &dashpb.AppLoadRequest{Name: app, Caller: callerOf(sess)})
	if err != nil {
		if code, msg := grpcHTTP(err); code == http.StatusForbidden {
			f.failPage(w, code, msg, &sess)
			return
		}
		data.Missing = true
	} else {
		data.Facts = loadFacts(l)
	}
	if r.URL.Query().Get("part") == "1" {
		f.fragment(w, "load.html", "load", data, 0)
		return
	}
	f.render(w, http.StatusOK, "load.html", page{Title: app + " load", Me: sess.Email, CSRF: sess.CSRF, Data: data})
}
