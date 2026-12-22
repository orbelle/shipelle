package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"

	"github.com/coder/websocket"
)

type DBSession struct {
	Conn     *websocket.Conn
	User     string
	Database string
	Role     string
}

type dbControl struct {
	Type     string `json:"type"`
	Message  string `json:"message"`
	User     string `json:"user"`
	Database string `json:"database"`
	Role     string `json:"role"`
}

func (c Client) DBConnect(ctx context.Context, db string, signin func(message string)) (*DBSession, error) {
	tok, err := c.Tokens.Token(ctx)
	if err != nil {
		return nil, err
	}
	conn, resp, err := websocket.Dial(ctx, c.URL+dbPath(db, "connect"), &websocket.DialOptions{
		HTTPClient: c.HTTP,
		HTTPHeader: http.Header{"Authorization": []string{"Bearer " + tok}},
	})
	if err != nil {
		if resp != nil && resp.StatusCode != http.StatusSwitchingProtocols && resp.StatusCode != 0 {
			if resp.Body == nil {
				resp.Body = http.NoBody
			}
			if resp.StatusCode == http.StatusNotFound {
				var e struct {
					Error string `json:"error"`
				}
				if json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&e) == nil && e.Error != "" {
					return nil, fmt.Errorf("shipelle server: %s", e.Error)
				}
				return nil, ErrNotFound
			}
			return nil, c.serverError(resp)
		}
		return nil, fmt.Errorf("shipelle server: %w", err)
	}
	conn.SetReadLimit(1 << 20)
	for {
		typ, b, err := conn.Read(ctx)
		if err != nil {
			conn.CloseNow()
			return nil, fmt.Errorf("shipelle server closed the session before it was ready: %w", err)
		}
		if typ != websocket.MessageText {
			continue
		}
		var m dbControl
		if json.Unmarshal(b, &m) != nil {
			continue
		}
		switch m.Type {
		case "signin":
			signin(m.Message)
		case "error":
			conn.CloseNow()
			return nil, errors.New(m.Message)
		case "ready":
			return &DBSession{Conn: conn, User: m.User, Database: m.Database, Role: m.Role}, nil
		}
	}
}

func (s *DBSession) Relay(ctx context.Context, local net.Conn) {
	remote := websocket.NetConn(ctx, s.Conn, websocket.MessageBinary)
	done := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(remote, local)
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(local, remote)
		done <- struct{}{}
	}()
	<-done
	_ = local.Close()
	_ = s.Conn.Close(websocket.StatusNormalClosure, "done")
}
