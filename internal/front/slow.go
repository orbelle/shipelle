package front

import (
	"net/http"
	"time"
)

type slowWriter struct {
	http.ResponseWriter
	timeout time.Duration
	started bool
}

func Slow(w http.ResponseWriter, r *http.Request) http.ResponseWriter {
	srv, _ := r.Context().Value(http.ServerContextKey).(*http.Server)
	if srv == nil {
		return w
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
	return &slowWriter{ResponseWriter: w, timeout: srv.WriteTimeout}
}

func (w *slowWriter) start() {
	if !w.started && w.timeout > 0 {
		_ = http.NewResponseController(w.ResponseWriter).SetWriteDeadline(time.Now().Add(w.timeout))
	}
	w.started = true
}

func (w *slowWriter) WriteHeader(code int) {
	w.start()
	w.ResponseWriter.WriteHeader(code)
}

func (w *slowWriter) Write(b []byte) (int, error) {
	w.start()
	return w.ResponseWriter.Write(b)
}

func (w *slowWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
