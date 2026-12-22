package main

import (
	"context"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"

	"github.com/coder/websocket"
)

func execShell(w http.ResponseWriter, r *http.Request) {
	app := r.PathValue("app")
	if r.Header.Get("Authorization") != "Bearer aca-exec-"+app {
		writeJSON(w, 401, map[string]string{"error": "bad exec token"})
		return
	}
	command := r.URL.Query().Get("command")
	if !strings.HasPrefix(command, "/") || strings.ContainsAny(command, " \t") {
		writeJSON(w, 400, map[string]string{"error": "bad command"})
		return
	}
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer c.CloseNow()
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	cmd := exec.CommandContext(ctx, command)
	stdin, _ := cmd.StdinPipe()
	output, tty, err := os.Pipe()
	if err != nil {
		return
	}
	defer output.Close()
	cmd.Stdout, cmd.Stderr = tty, tty
	err = cmd.Start()
	tty.Close()
	if err != nil {
		_ = c.Write(ctx, websocket.MessageBinary, append([]byte{2}, ("cannot start "+command)...))
		_ = c.Close(websocket.StatusNormalClosure, "")
		return
	}
	var wmu sync.Mutex
	send := func(b []byte) {
		wmu.Lock()
		defer wmu.Unlock()
		_ = c.Write(ctx, websocket.MessageBinary, b)
	}
	send(append([]byte{1}, "Successfully connected to container: '"+r.PathValue("container")+"' [Revision: '"+r.PathValue("rev")+"', Replica: '"+r.PathValue("replica")+"']"...))
	var pipes sync.WaitGroup
	pump := func(stream byte, rd io.Reader) {
		defer pipes.Done()
		buf := make([]byte, 4096)
		for {
			n, err := rd.Read(buf)
			if n > 0 {
				send(append([]byte{0, stream}, buf[:n]...))
			}
			if err != nil {
				return
			}
		}
	}
	pipes.Add(1)
	go pump(1, output)
	go func() {
		sized := false
		var held [][]byte
		for {
			_, b, err := c.Read(ctx)
			if err != nil {
				cancel()
				return
			}
			switch {
			case len(b) >= 2 && b[0] == 0 && b[1] == 4:
				sized = true
				for _, h := range held {
					_, _ = stdin.Write(h)
				}
				held = nil
			case len(b) >= 2 && b[0] == 0 && b[1] == 0 && !sized:
				held = append(held, append([]byte{}, b[2:]...))
			case len(b) >= 2 && b[0] == 0 && b[1] == 0:
				_, _ = stdin.Write(b[2:])
			}
		}
	}()
	pipes.Wait()
	_ = cmd.Wait()
	wmu.Lock()
	_ = c.Close(websocket.StatusNormalClosure, "")
	wmu.Unlock()
}
