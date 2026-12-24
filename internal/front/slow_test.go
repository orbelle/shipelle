package front

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestSlowAnswerEndsWhenTheClientStopsReading(t *testing.T) {
	wrote := make(chan error, 1)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w = Slow(w, r)
		time.Sleep(400 * time.Millisecond)
		_, err := w.Write(make([]byte, 64<<20))
		wrote <- err
	}))
	srv.Config.WriteTimeout = 200 * time.Millisecond
	srv.Start()
	t.Cleanup(srv.Close)
	conn, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	fmt.Fprint(conn, "GET / HTTP/1.1\r\nHost: shipelle\r\n\r\n")
	select {
	case err := <-wrote:
		if err == nil {
			t.Fatal("the whole answer was written to a client that does not read")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the server holds a connection whose client stopped reading")
	}
}
