package cli

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"
	"golang.org/x/term"

	"github.com/orbelle/shipelle/internal/client"
	"github.com/orbelle/shipelle/internal/secretname"
)

const (
	proxyForward = 0
	proxyInfo    = 1
	proxyError   = 2
	streamStdout = 1
	streamStderr = 2
)

var (
	stdinPrefix  = []byte{0, 0}
	resizePrefix = []byte{0, 4}
	safeArg      = regexp.MustCompile(`^[A-Za-z0-9_./=:@%+,-]+$`)
	errUnended   = errors.New("the session ended while the command ran (the replica stopped or restarted); its exit code is unknown")
	errNoStart   = errors.New("the replica closed the exec session before the command started (it may be restarting after a deploy)")
)

const (
	execTries      = 3
	throttledTries = 6
	maxExecWait    = 30 * time.Second
	noStartWait    = 5 * time.Second
	noStartRetry   = 1
	exitNotStarted = -1
	exitSandbox    = -2
	defaultShell   = "/bin/sh"
)

const (
	defaultCols = 80
	defaultRows = 24
	commandCols = 200
	commandRows = 50
)

func resize(ctx context.Context, conn *websocket.Conn, cols, rows int) error {
	return send(ctx, conn, resizePrefix, fmt.Appendf(nil, `{"Width": %d, "Height": %d}`, cols, rows))
}

const execUsage = "shipelle: usage: shipelle exec <app> [--replica r] [--container c] [--shell /bin/sh] [--env NAME] [--json] [-- command args...]"

func rawStdin() (func(), int, int, error) {
	fd := int(os.Stdin.Fd())
	old, err := term.MakeRaw(fd)
	if err != nil {
		return nil, 0, 0, err
	}
	w, h, _ := term.GetSize(int(os.Stdout.Fd()))
	return func() { _ = term.Restore(fd, old) }, w, h, nil
}

func execApp(d deps, args []string, stdout, stderr io.Writer) int {
	var command []string
	for i, a := range args {
		if a == "--" {
			command, args = args[i+1:], args[:i]
			break
		}
	}
	var replica, container, shell *string
	fs, envName, asJSON, err := readFlags("exec", args, func(fs *flag.FlagSet) {
		replica = fs.String("replica", "", "replica name (default: the first of the latest ready revision)")
		container = fs.String("container", "", "container name (default: the replica's first)")
		shell = fs.String("shell", defaultShell, "the shell to start in the replica")
	})
	if err != nil || fs.NArg() != 1 || (command != nil && len(command) == 0) || (*asJSON && command == nil) {
		fmt.Fprintln(stderr, execUsage)
		fmt.Fprintln(stderr, "shipelle: without -- it opens an interactive shell; with -- it runs one command and returns its exit code (--json needs a command)")
		return 2
	}
	app := fs.Arg(0)
	if err := secretname.CheckApp(app); err != nil {
		fmt.Fprintf(stderr, "shipelle: %v\n", err)
		return 2
	}
	c, label, code := operateClient(d, *envName, stderr)
	if code != 0 {
		return code
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	opts := client.ExecOptions{Replica: *replica, Container: *container}
	if *shell != defaultShell {
		opts.Shell = *shell
	}
	for restarts := 0; ; restarts++ {
		sess, code := openExec(ctx, d, c, label, app, opts, command != nil, stderr)
		if code == exitSandbox {
			if command == nil {
				return 1
			}
			if *replica != "" || *container != "" || *shell != defaultShell {
				fmt.Fprintf(stderr, "shipelle: %s runs as a sandbox, which has no replicas or containers and runs the command without a shell: leave out --replica, --container and --shell\n", app)
				return 2
			}
			return runInSandbox(ctx, c, label, app, command, *asJSON, stdout, stderr)
		}
		if sess == nil {
			return code
		}
		if command == nil {
			code = interactive(ctx, d, sess, stdout, stderr)
			sess.Conn.CloseNow()
			return code
		}
		code = runCommand(ctx, sess, label, app, command, *asJSON, stdout, stderr)
		sess.Conn.CloseNow()
		if code != exitNotStarted {
			return code
		}
		if restarts >= noStartRetry {
			fmt.Fprintf(stderr, "shipelle: %v: try again in a few seconds\n", errNoStart)
			return 1
		}
		fmt.Fprintf(stderr, "shipelle: %v; retrying in %ds\n", errNoStart, int(noStartWait.Seconds()))
		if !execWait(ctx, d, noStartWait) {
			return 1
		}
	}
}

func execWait(ctx context.Context, d deps, wait time.Duration) bool {
	if d.wait == nil {
		return sleep(ctx, wait)
	}
	return d.wait(ctx, wait)
}

func openExec(ctx context.Context, d deps, c client.Client, label, app string, opts client.ExecOptions, hasCommand bool, stderr io.Writer) (*client.ExecSession, int) {
	for try := 1; ; try++ {
		sess, err := c.Exec(ctx, app, opts)
		if err == nil {
			return sess, 0
		}
		if errors.Is(err, client.ErrNotFound) {
			fmt.Fprintf(stderr, "shipelle: app %s not found in env %s\n", app, label)
			return nil, 1
		}
		var box *client.SandboxError
		if errors.As(err, &box) {
			if !hasCommand {
				fmt.Fprintf(stderr, "shipelle: %v\n", err)
			}
			return nil, exitSandbox
		}
		var re *client.RetryError
		tries := execTries
		if errors.As(err, &re) && re.Throttled() {
			tries = throttledTries
		}
		if re == nil || try >= tries {
			fmt.Fprintf(stderr, "shipelle: %v\n", err)
			return nil, 1
		}
		wait := re.RetryAfter
		if wait > maxExecWait {
			wait = maxExecWait
		}
		what := "replica not ready"
		switch {
		case re.Throttled():
			what = "exec throttled by Azure"
		case re.Code == client.ExecTokenCode:
			what = "Azure could not issue an exec token"
		}
		fmt.Fprintf(stderr, "shipelle: %s, retrying in %ds (try %d/%d)\n", what, int(wait.Seconds()), try+1, tries)
		if !execWait(ctx, d, wait) {
			return nil, 1
		}
	}
}

func send(ctx context.Context, conn *websocket.Conn, prefix, b []byte) error {
	return conn.Write(ctx, websocket.MessageBinary, append(append([]byte{}, prefix...), b...))
}

func interactive(ctx context.Context, d deps, sess *client.ExecSession, stdout, stderr io.Writer) int {
	tty := d.promptable()
	cols, rows := defaultCols, defaultRows
	if tty {
		raw := d.rawTerminal
		if raw == nil {
			raw = rawStdin
		}
		restore, w, h, err := raw()
		if err != nil {
			fmt.Fprintf(stderr, "shipelle: terminal: %v\n", err)
			return 1
		}
		defer restore()
		if w > 0 && h > 0 {
			cols, rows = w, h
		}
	}
	if err := resize(ctx, sess.Conn, cols, rows); err != nil {
		fmt.Fprintf(stderr, "shipelle: %v\n", err)
		return 1
	}
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := d.stdin.Read(buf)
			if n > 0 {
				if send(ctx, sess.Conn, stdinPrefix, buf[:n]) != nil {
					return
				}
			}
			if err != nil {
				if !tty {
					_ = send(ctx, sess.Conn, stdinPrefix, []byte("\nexit\n"))
				}
				return
			}
		}
	}()
	code := 0
	for {
		_, b, err := sess.Conn.Read(ctx)
		if err != nil {
			return code
		}
		switch frameKind(b) {
		case "stdout":
			_, _ = stdout.Write(b[2:])
		case "stderr":
			_, _ = stderr.Write(b[2:])
		case "info":
			fmt.Fprintf(stderr, "shipelle: %s\r\n", b[1:])
		case "error":
			fmt.Fprintf(stderr, "shipelle: replica error: %s\r\n", b[1:])
			code = 1
		}
	}
}

func frameKind(b []byte) string {
	if len(b) == 0 {
		return ""
	}
	switch b[0] {
	case proxyInfo:
		return "info"
	case proxyError:
		return "error"
	case proxyForward:
		if len(b) >= 2 && b[1] == streamStdout {
			return "stdout"
		}
		if len(b) >= 2 && b[1] == streamStderr {
			return "stderr"
		}
	}
	return ""
}

func shellQuote(a string) string {
	if safeArg.MatchString(a) {
		return a
	}
	return "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
}

func commandLine(nonce string, command []string) string {
	quoted := make([]string, len(command))
	for i, a := range command {
		quoted[i] = shellQuote(a)
	}
	return "stty -echo 2>/dev/null; printf '%s%s\\n' __SHIPELLE_BEGIN_ " + nonce + "; (" + strings.Join(quoted, " ") +
		"); printf '%s%s %d\\n' __SHIPELLE_END_ " + nonce + " $?; exit\n"
}

type markerFilter struct {
	begin, end []byte
	started    bool
	done       bool
	code       int
	buf        []byte
	out        io.Writer
}

func newMarkerFilter(nonce string, out io.Writer) *markerFilter {
	return &markerFilter{begin: []byte("__SHIPELLE_BEGIN_" + nonce), end: []byte("__SHIPELLE_END_" + nonce + " "), out: out}
}

func (f *markerFilter) write(b []byte) {
	if f.done {
		return
	}
	f.buf = append(f.buf, b...)
	if !f.started {
		i := bytes.Index(f.buf, f.begin)
		if i < 0 {
			if keep := len(f.begin); len(f.buf) > keep {
				f.buf = append([]byte{}, f.buf[len(f.buf)-keep:]...)
			}
			return
		}
		rest := f.buf[i+len(f.begin):]
		nl := bytes.IndexByte(rest, '\n')
		if nl < 0 {
			return
		}
		f.started = true
		f.buf = append([]byte{}, rest[nl+1:]...)
	}
	if i := bytes.Index(f.buf, f.end); i >= 0 {
		tail := f.buf[i+len(f.end):]
		nl := bytes.IndexByte(tail, '\n')
		if nl < 0 {
			return
		}
		code, err := strconv.Atoi(strings.TrimSpace(string(tail[:nl])))
		if err != nil {
			code = 1
		}
		f.emit(f.buf[:i])
		f.done, f.code, f.buf = true, code, nil
		return
	}
	keep := len(f.end) + 1
	if len(f.buf) > keep {
		cut := len(f.buf) - keep
		f.emit(f.buf[:cut])
		f.buf = append([]byte{}, f.buf[cut:]...)
	}
}

func (f *markerFilter) emit(b []byte) {
	if len(b) > 0 {
		_, _ = f.out.Write(bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n")))
	}
}

func runCommand(ctx context.Context, sess *client.ExecSession, label, app string, command []string, asJSON bool, stdout, stderr io.Writer) int {
	nb := make([]byte, 8)
	_, _ = rand.Read(nb)
	nonce := hex.EncodeToString(nb)
	var captured bytes.Buffer
	out := stdout
	if asJSON {
		out = &captured
	}
	f := newMarkerFilter(nonce, out)
	if err := resize(ctx, sess.Conn, commandCols, commandRows); err != nil {
		fmt.Fprintf(stderr, "shipelle: %v\n", err)
		return 1
	}
	if err := send(ctx, sess.Conn, stdinPrefix, []byte(commandLine(nonce, command))); err != nil {
		fmt.Fprintf(stderr, "shipelle: %v\n", err)
		return 1
	}
	said := ""
	for !f.done {
		_, b, err := sess.Conn.Read(ctx)
		if err != nil {
			break
		}
		switch frameKind(b) {
		case "stdout", "stderr":
			f.write(b[2:])
		case "info":
		case "error":
			said = strings.TrimSpace(string(b[1:]))
			fmt.Fprintf(stderr, "shipelle: replica error: %s\n", said)
		}
	}
	if !f.started {
		return exitNotStarted
	}
	if !f.done {
		if said != "" {
			fmt.Fprintf(stderr, "shipelle: %v (the replica said: %s)\n", errUnended, said)
			return 1
		}
		fmt.Fprintf(stderr, "shipelle: %v\n", errUnended)
		return 1
	}
	_ = sess.Conn.Close(websocket.StatusNormalClosure, "done")
	if asJSON {
		printJSON(stdout, map[string]any{
			"env": label, "app": app, "revision": sess.Revision, "replica": sess.Replica, "container": sess.Container,
			"command": command, "exit_code": f.code, "output": captured.String(),
		})
	}
	return f.code
}
