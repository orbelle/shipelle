package server

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgproto3"

	"github.com/orbelle/shipelle/internal/pgadmin"
)

const dbConnectReadLimit = int64(1 << 20)

var errCancelRequest = errors.New("cancel requests are not relayed")

type DBConnect struct {
	SignIn DeviceSignIn
	Dial   func(ctx context.Context, host, db, user, password string, params map[string]string) (*pgconn.HijackedConn, error)
}

func DialPostgres(ctx context.Context, host, db, user, password string, params map[string]string) (*pgconn.HijackedConn, error) {
	cfg, err := pgconn.ParseConfig("")
	if err != nil {
		return nil, err
	}
	cfg.Host, cfg.Port, cfg.Database, cfg.User, cfg.Password = host, pgadmin.Port, db, user, password
	cfg.TLSConfig = &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}
	cfg.Fallbacks = nil
	cfg.MaxProtocolVersion = "3.0"
	cfg.RuntimeParams = map[string]string{}
	for k, v := range params {
		cfg.RuntimeParams[k] = v
	}
	conn, err := pgconn.ConnectConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	h, err := conn.Hijack()
	if err != nil {
		conn.Close(ctx)
		return nil, err
	}
	return h, nil
}

type dbControl struct {
	Type     string `json:"type"`
	Message  string `json:"message,omitempty"`
	User     string `json:"user,omitempty"`
	Database string `json:"database,omitempty"`
	Role     string `json:"role,omitempty"`
}

func sendControl(ctx context.Context, c *websocket.Conn, m dbControl) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return c.Write(ctx, websocket.MessageText, b)
}

func pgMessage(err error) string {
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		return pe.Severity + ": " + pe.Message
	}
	var ce *pgconn.ConnectError
	if errors.As(err, &ce) {
		if inner := errors.Unwrap(ce); inner != nil {
			return pgMessage(inner)
		}
	}
	return err.Error()
}

func (s *Server) connectDatabase(w http.ResponseWriter, r *http.Request, caller Caller) {
	db := r.PathValue("db")
	if err := pgadmin.CheckDatabase(db); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	if s.DBConnect.SignIn.ClientID == "" || s.DBConnect.SignIn.TenantID == "" || s.DBConnect.Dial == nil {
		fail(w, http.StatusServiceUnavailable, "this shipelle server is not set up for shipelle db connect: SHIPELLE_SERVER_DB_CONNECT_CLIENT_ID names its Entra public client (the operator)")
		return
	}
	srv, admin, err := s.postgres(r.Context())
	if err == nil {
		err = s.databaseWithinLimit(r.Context(), caller, srv.name, db)
	}
	if err != nil {
		s.pgFail(w, "db.connect", db, "", caller, err)
		return
	}
	members, err := admin.Members(r.Context(), db)
	if err != nil {
		s.pgFail(w, "db.connect", db, "", caller, err)
		return
	}
	who := strings.ToLower(caller.Name)
	role := memberRole(members, who)
	if role == "" {
		s.Log.Warn("db.connect refused", "caller", caller.Name, "oid", caller.OID, "env", s.Env, "database", db, "reason", "no role")
		fail(w, http.StatusForbidden, "you ("+who+") have no role on database "+db+" in env "+s.Env+": its account holder adds you with shipelle db users add "+db+" "+who+" --role reader|writer|schema_admin")
		return
	}
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Time{})
	_ = rc.SetWriteDeadline(time.Time{})
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		s.Log.Error("db.connect", "caller", caller.Name, "database", db, "error", err.Error())
		return
	}
	defer conn.CloseNow()
	conn.SetReadLimit(dbConnectReadLimit)
	ctx := r.Context()
	attrs := []any{"database", db, "server", srv.name, "role", role}
	refuse := func(step, msg string) {
		s.Log.Warn("db.connect refused", append([]any{"caller", caller.Name, "oid", caller.OID, "env", s.Env, "step", step, "reason", msg}, attrs...)...)
		_ = sendControl(ctx, conn, dbControl{Type: "error", Message: msg})
		_ = conn.Close(websocket.StatusPolicyViolation, step)
	}
	token, err := s.DBConnect.SignIn.Token(ctx, PostgresUserScope, func(msg string) error {
		return sendControl(ctx, conn, dbControl{Type: "signin", Message: msg})
	})
	if err != nil {
		refuse("signin", "the Entra sign-in did not complete: "+err.Error())
		return
	}
	params := map[string]string{}
	if role == pgadmin.SchemaAdmin {
		params["options"] = "-c role=" + pgadmin.Group(db, role)
	}
	h, err := s.DBConnect.Dial(ctx, srv.host, db, who, token, params)
	token = ""
	if err != nil {
		refuse("postgres", "Postgres refused "+who+" on "+db+": "+pgMessage(err)+" (sign in to Entra as "+who+", the person signed in to shipelle)")
		return
	}
	defer h.Conn.Close()
	if err := sendControl(ctx, conn, dbControl{Type: "ready", User: who, Database: db, Role: role}); err != nil {
		return
	}
	nc := websocket.NetConn(ctx, conn, websocket.MessageBinary)
	if err := answerStartup(nc, h); err != nil {
		s.Log.Warn("db.connect refused", append([]any{"caller", caller.Name, "oid", caller.OID, "env", s.Env, "step", "startup", "reason", err.Error()}, attrs...)...)
		return
	}
	s.audit("db.connect.start", caller, "", attrs...)
	start := time.Now()
	reason := pipePostgres(ctx, conn, nc, h.Conn)
	s.audit("db.connect.end", caller, "", append(attrs, "seconds", int(time.Since(start).Seconds()), "ended_by", reason)...)
}

func answerStartup(rw io.ReadWriter, h *pgconn.HijackedConn) error {
	be := pgproto3.NewBackend(rw, rw)
	for {
		msg, err := be.ReceiveStartupMessage()
		if err != nil {
			return err
		}
		switch msg.(type) {
		case *pgproto3.SSLRequest, *pgproto3.GSSEncRequest:
			if _, err := rw.Write([]byte{'N'}); err != nil {
				return err
			}
		case *pgproto3.CancelRequest:
			return errCancelRequest
		case *pgproto3.StartupMessage:
			be.Send(&pgproto3.AuthenticationOk{})
			names := make([]string, 0, len(h.ParameterStatuses))
			for k := range h.ParameterStatuses {
				names = append(names, k)
			}
			sort.Strings(names)
			for _, k := range names {
				be.Send(&pgproto3.ParameterStatus{Name: k, Value: h.ParameterStatuses[k]})
			}
			be.Send(&pgproto3.BackendKeyData{ProcessID: h.PID, SecretKey: h.SecretKey})
			tx := h.TxStatus
			if tx == 0 {
				tx = 'I'
			}
			be.Send(&pgproto3.ReadyForQuery{TxStatus: tx})
			return be.Flush()
		default:
			return errors.New("unexpected startup message")
		}
	}
}

func pipePostgres(parent context.Context, ws *websocket.Conn, client, server net.Conn) string {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	ended := make(chan string, 3)
	go func() {
		_, _ = io.Copy(server, client)
		ended <- "client"
	}()
	go func() {
		_, _ = io.Copy(client, server)
		ended <- "postgres"
	}()
	go func() {
		tick := time.NewTicker(execPingEvery)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				pctx, pcancel := context.WithTimeout(ctx, execPingEvery)
				err := ws.Ping(pctx)
				pcancel()
				if err != nil && ctx.Err() == nil {
					ended <- "client"
					return
				}
			}
		}
	}()
	reason := <-ended
	_ = server.Close()
	_ = ws.Close(websocket.StatusNormalClosure, "session ended")
	return reason
}
