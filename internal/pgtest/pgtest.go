package pgtest

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"net"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	Image       = "postgres:17"
	Password    = "super-test-only"
	MinPort     = 20000
	MaxPort     = 32767
	MaxAttempts = 5
	runLabel    = "shipelle.pgtest.run"
)

var removePause = 250 * time.Millisecond

type Container struct {
	ID   string
	Addr string
}

func (c Container) Finish(code int) int {
	if c.ID == "" {
		return code
	}
	if err := dockerRemove(c.ID); err != nil {
		fmt.Fprintf(os.Stderr, "the clean-up failed: %v\n", err)
		return max(code, 1)
	}
	return code
}

func DockerAvailable() bool {
	_, err := exec.LookPath("docker")
	return err == nil
}

func Start(image string) (Container, error) {
	if err := removeEnded(); err != nil {
		return Container{}, fmt.Errorf("removing the containers of runs that ended: %w", err)
	}
	return starter{run: dockerRun, remove: dockerRemove, pick: PickFreePort, pause: func() { time.Sleep(2 * time.Second) }}.start(image)
}

type starter struct {
	run    func(args []string) (string, error)
	remove func(name string) error
	pick   func(tried []int) (int, error)
	pause  func()
}

func (s starter) start(image string) (Container, error) {
	var tried []int
	var failures []string
	for attempt := 0; attempt < MaxAttempts; attempt++ {
		port, err := s.pick(tried)
		if err != nil {
			failures = append(failures, err.Error())
			break
		}
		tried = append(tried, port)
		name := fmt.Sprintf("shipelle-pgtest-%d-%d", os.Getpid(), port)
		out, err := s.run(RunArgs(name, port, image))
		if err == nil {
			fields := strings.Fields(out)
			if len(fields) == 0 {
				return Container{}, errors.Join(errors.New("docker run printed no container id"), s.remove(name))
			}
			return Container{ID: fields[len(fields)-1], Addr: net.JoinHostPort("127.0.0.1", strconv.Itoa(port))}, nil
		}
		failures = append(failures, fmt.Sprintf("port %d: %v", port, err))
		if err := s.remove(name); err != nil {
			failures = append(failures, err.Error())
			break
		}
		if !portAllocated(err) {
			s.pause()
		}
	}
	return Container{}, fmt.Errorf("starting %s failed on ports %s: %s", image, joinPorts(tried), strings.Join(failures, "; "))
}

func RunArgs(name string, port int, image string) []string {
	return []string{"run", "-d", "--rm", "--name", name, "--label", runLabel + "=" + runOf(os.Getpid()), "-e", "POSTGRES_PASSWORD=" + Password, "-p", fmt.Sprintf("127.0.0.1:%d:5432", port), image}
}

func PickFreePort(tried []int) (int, error) {
	for range 200 {
		port := MinPort + rand.IntN(MaxPort-MinPort+1)
		if slices.Contains(tried, port) {
			continue
		}
		l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		if err != nil {
			continue
		}
		l.Close()
		return port, nil
	}
	return 0, fmt.Errorf("no free port from %d to %d", MinPort, MaxPort)
}

func portAllocated(err error) bool {
	msg := err.Error()
	return strings.Contains(msg, "already allocated") || strings.Contains(msg, "address already in use")
}

func joinPorts(ports []int) string {
	parts := make([]string, len(ports))
	for i, p := range ports {
		parts[i] = strconv.Itoa(p)
	}
	return strings.Join(parts, ", ")
}

func dockerRun(args []string) (string, error) {
	var stderr strings.Builder
	cmd := exec.Command("docker", args...)
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return string(out), fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return string(out), nil
}

func dockerRemove(ref string) error {
	var err error
	for range 40 {
		_, err = dockerRun([]string{"rm", "-f", "-v", ref})
		_, gone := dockerRun([]string{"container", "inspect", ref})
		if gone != nil && strings.Contains(strings.ToLower(gone.Error()), "no such container") {
			return nil
		}
		time.Sleep(removePause)
	}
	if err == nil {
		err = errors.New("docker still lists it")
	}
	return fmt.Errorf("container %s is left: %w", ref, err)
}
