package pgtest

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func publishedPort(t *testing.T, args []string) int {
	t.Helper()
	i := slices.Index(args, "-p")
	if i < 0 || i+1 >= len(args) {
		t.Fatalf("no -p in %v", args)
	}
	spec := args[i+1]
	parts := strings.Split(spec, ":")
	if len(parts) != 3 || parts[0] != "127.0.0.1" || parts[2] != "5432" || parts[1] == "" {
		t.Fatalf("published %q, want 127.0.0.1:PORT:5432", spec)
	}
	port, err := strconv.Atoi(parts[1])
	if err != nil {
		t.Fatalf("published %q: %v", spec, err)
	}
	return port
}

func TestPublishesFixedPortBelowEphemeralRange(t *testing.T) {
	var calls [][]string
	s := starter{
		run:    func(args []string) (string, error) { calls = append(calls, args); return "abc123\n", nil },
		remove: func(string) error { return nil },
		pick:   PickFreePort,
		pause:  func() {},
	}
	c, err := s.start(Image)
	if err != nil {
		t.Fatal(err)
	}
	if len(calls) != 1 {
		t.Fatalf("docker run called %d times, want 1", len(calls))
	}
	port := publishedPort(t, calls[0])
	if port < MinPort || port > MaxPort {
		t.Fatalf("port %d outside %d-%d", port, MinPort, MaxPort)
	}
	if c.ID != "abc123" || c.Addr != "127.0.0.1:"+strconv.Itoa(port) {
		t.Fatalf("container %+v, want id abc123 at port %d", c, port)
	}
}

func TestPickFreePortStaysInRangeAndAvoidsTried(t *testing.T) {
	var tried []int
	for range 50 {
		port, err := PickFreePort(tried)
		if err != nil {
			t.Fatal(err)
		}
		if port < MinPort || port > MaxPort {
			t.Fatalf("port %d outside %d-%d", port, MinPort, MaxPort)
		}
		if slices.Contains(tried, port) {
			t.Fatalf("port %d picked twice", port)
		}
		tried = append(tried, port)
	}
}

func TestRetriesAllocatedPortWithAnother(t *testing.T) {
	var ports []int
	var removed []string
	s := starter{
		run: func(args []string) (string, error) {
			ports = append(ports, publishedPort(t, args))
			if len(ports) < 3 {
				return "", errors.New("exit status 125: Bind for 127.0.0.1 failed: port is already allocated")
			}
			return "def456\n", nil
		},
		remove: func(name string) error { removed = append(removed, name); return nil },
		pick:   PickFreePort,
		pause:  func() { t.Fatal("paused on an allocated port") },
	}
	c, err := s.start(Image)
	if err != nil {
		t.Fatal(err)
	}
	if len(ports) != 3 || ports[0] == ports[1] || ports[1] == ports[2] || ports[0] == ports[2] {
		t.Fatalf("ports tried %v, want three different ports", ports)
	}
	if c.Addr != "127.0.0.1:"+strconv.Itoa(ports[2]) {
		t.Fatalf("addr %s, want the third port %d", c.Addr, ports[2])
	}
	if len(removed) != 2 {
		t.Fatalf("removed %v, want the two failed containers", removed)
	}
}

func TestFailsAfterFiveAttemptsNamingEachPort(t *testing.T) {
	var ports []int
	s := starter{
		run: func(args []string) (string, error) {
			ports = append(ports, publishedPort(t, args))
			return "", errors.New("port is already allocated")
		},
		remove: func(string) error { return nil },
		pick:   PickFreePort,
		pause:  func() {},
	}
	_, err := s.start(Image)
	if err == nil {
		t.Fatal("start succeeded, want an error")
	}
	if len(ports) != MaxAttempts || MaxAttempts != 5 {
		t.Fatalf("tried %d ports, want 5", len(ports))
	}
	for _, p := range ports {
		if !strings.Contains(err.Error(), strconv.Itoa(p)) {
			t.Fatalf("error %q does not name port %d", err, p)
		}
	}
}

func TestPackagesShareTheHelper(t *testing.T) {
	for _, pkg := range []string{"dashback", "pgadmin", "server"} {
		files, err := filepath.Glob(filepath.Join("..", pkg, "*_test.go"))
		if err != nil || len(files) == 0 {
			t.Fatalf("%s: no test files: %v", pkg, err)
		}
		uses := false
		for _, f := range files {
			src, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			text := string(src)
			if strings.Contains(text, `"docker", "run"`) || strings.Contains(text, "::5432") {
				t.Fatalf("%s starts its own container", f)
			}
			if strings.Contains(text, "pgtest.Start(") {
				uses = true
			}
		}
		if !uses {
			t.Fatalf("%s does not call pgtest.Start", pkg)
		}
	}
}

func TestStartedPostgresAcceptsConnections(t *testing.T) {
	if !DockerAvailable() {
		t.Skip("docker is not installed")
	}
	c, err := Start(Image)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if c.Finish(0) != 0 {
			t.Errorf("container %s is left", c.ID)
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	for {
		conn, err := pgx.Connect(ctx, "postgres://postgres:"+Password+"@"+c.Addr+"/postgres?sslmode=disable")
		if err == nil {
			err = conn.Ping(ctx)
			conn.Close(ctx)
			if err == nil {
				return
			}
		}
		if ctx.Err() != nil {
			t.Fatalf("Postgres at %s never accepted a connection: %v", c.Addr, err)
		}
		time.Sleep(500 * time.Millisecond)
	}
}
