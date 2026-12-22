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
)

type Container struct {
	ID   string
	Addr string
}

func (c Container) Stop() {
	if c.ID != "" {
		_ = exec.Command("docker", "rm", "-f", c.ID).Run()
	}
}

func DockerAvailable() bool {
	_, err := exec.LookPath("docker")
	return err == nil
}

func Start(image string) (Container, error) {
	return starter{run: dockerRun, remove: dockerRemove, pick: PickFreePort, pause: func() { time.Sleep(2 * time.Second) }}.start(image)
}

type starter struct {
	run    func(args []string) (string, error)
	remove func(name string)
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
				s.remove(name)
				return Container{}, errors.New("docker run printed no container id")
			}
			return Container{ID: fields[len(fields)-1], Addr: net.JoinHostPort("127.0.0.1", strconv.Itoa(port))}, nil
		}
		s.remove(name)
		failures = append(failures, fmt.Sprintf("port %d: %v", port, err))
		if !portAllocated(err) {
			s.pause()
		}
	}
	return Container{}, fmt.Errorf("starting %s failed on ports %s: %s", image, joinPorts(tried), strings.Join(failures, "; "))
}

func RunArgs(name string, port int, image string) []string {
	return []string{"run", "-d", "--rm", "--name", name, "-e", "POSTGRES_PASSWORD=" + Password, "-p", fmt.Sprintf("127.0.0.1:%d:5432", port), image}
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

func dockerRemove(name string) {
	_ = exec.Command("docker", "rm", "-f", name).Run()
}
