package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
)

const connectUsage = "shipelle: usage: shipelle db connect <db> [--env NAME] [-- psql arguments...]"

var errNoPsql = errors.New("psql is not installed: install the PostgreSQL client (psql), then run shipelle db connect again")

type psqlRunner func(ctx context.Context, args, env []string, stdin io.Reader, stdout, stderr io.Writer) (int, error)

func psqlEnv() []string {
	out := []string{}
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(name, "PG") {
			continue
		}
		out = append(out, kv)
	}
	return out
}

func runPsql(ctx context.Context, args, env []string, stdin io.Reader, stdout, stderr io.Writer) (int, error) {
	path, err := exec.LookPath("psql")
	if err != nil {
		return 1, errNoPsql
	}
	interrupts := make(chan os.Signal, 1)
	signal.Notify(interrupts, os.Interrupt)
	defer signal.Stop(interrupts)
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Env = append(psqlEnv(), env...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, stdout, stderr
	err = cmd.Run()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode(), nil
	}
	if err != nil {
		return 1, err
	}
	return 0, nil
}

func dbConnect(d deps, args []string, stdout, stderr io.Writer) int {
	var extra []string
	for i, a := range args {
		if a == "--" {
			extra, args = args[i+1:], args[:i]
			break
		}
	}
	fs, envName, _, err := readFlags("db connect", args, nil)
	if err != nil || fs.NArg() != 1 {
		fmt.Fprintln(stderr, connectUsage)
		fmt.Fprintln(stderr, "shipelle: it opens psql on <db> as you, after an Entra sign-in in your browser; arguments after -- go to psql (-- -c 'select 1' runs one command)")
		return 2
	}
	name := fs.Arg(0)
	if err := checkDatabase(name); err != nil {
		fmt.Fprintf(stderr, "shipelle: %v\n", err)
		return 2
	}
	psql := d.psql
	if psql == nil {
		if _, err := exec.LookPath("psql"); err != nil {
			fmt.Fprintf(stderr, "shipelle: %v\n", errNoPsql)
			return 1
		}
		psql = runPsql
	}
	c, label, code := operateClient(d, *envName, stderr)
	if code != 0 {
		return code
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sess, err := c.DBConnect(ctx, name, func(msg string) {
		fmt.Fprintf(stderr, "shipelle: sign in to Entra as yourself to open %s: %s\n", name, msg)
	})
	if err != nil {
		return dbFail(stderr, "connect", name, label, err)
	}
	defer sess.Conn.CloseNow()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		fmt.Fprintf(stderr, "shipelle: %v\n", err)
		return 1
	}
	defer ln.Close()
	relayed := make(chan struct{})
	go func() {
		defer close(relayed)
		conn, err := ln.Accept()
		_ = ln.Close()
		if err != nil {
			return
		}
		sess.Relay(ctx, conn)
	}()
	fmt.Fprintf(stderr, "shipelle: connected to database %s in env %s as %s (%s)\n", sess.Database, label, sess.User, sess.Role)
	port := strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)
	pargs := append([]string{"-h", "127.0.0.1", "-p", port, "-U", sess.User, "-d", sess.Database}, extra...)
	code, err = psql(ctx, pargs, []string{"PGSSLMODE=disable", "PGGSSENCMODE=disable"}, d.stdin, stdout, stderr)
	_ = ln.Close()
	cancel()
	<-relayed
	if err != nil {
		fmt.Fprintf(stderr, "shipelle: %v\n", err)
		if code == 0 {
			code = 1
		}
	}
	return code
}
