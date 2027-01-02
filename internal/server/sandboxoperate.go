package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/orbelle/shipelle/internal/appconfig"
	"github.com/orbelle/shipelle/internal/apps"
	"github.com/orbelle/shipelle/internal/arm"
	"github.com/orbelle/shipelle/internal/sandboxes"
)

const maxSandboxCommand = 256 * 1024

type sandboxStatus struct {
	Name     string            `json:"name"`
	Type     string            `json:"type"`
	Image    string            `json:"image"`
	Tag      string            `json:"tag,omitempty"`
	Digest   string            `json:"digest,omitempty"`
	Revision string            `json:"revision"`
	Sandbox  sandboxes.Sandbox `json:"sandbox"`
}

func (s *Server) runsAsSandbox(app string) bool {
	if s.Sandboxes == nil {
		return false
	}
	boxes, _ := s.Sandboxes.Known(app)
	return len(boxes) > 0
}

func (s *Server) sandboxRefused(ctx context.Context, verb, app string) error {
	if s.Sandboxes == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, sandboxCheckLimit)
	defer cancel()
	s.listSandboxes(s.withValues(ctx, app, nil))
	boxes, _ := s.Sandboxes.Known(app)
	if len(boxes) == 0 {
		return nil
	}
	return &protectedError{boxes: boxes, msg: "refusing to " + verb + " " + app + ": it runs as a sandbox, which has no replicas, revisions, volumes or identity of its own; shipelle deploy replaces it with a new one, which gets the secrets as they are then"}
}

func (s *Server) orSandbox(ctx context.Context, verb, app string, err error) error {
	if errors.Is(err, arm.ErrNotFound) {
		if refused := s.sandboxRefused(ctx, verb, app); refused != nil {
			return refused
		}
	}
	return err
}

func (s *Server) orUnread(app string, err error) error {
	if s.Sandboxes == nil || !errors.Is(err, arm.ErrNotFound) {
		return err
	}
	if _, read := s.Sandboxes.Known(app); read {
		return err
	}
	return fmt.Errorf("env %s has no container app %s, and sandbox group %s could not be read, so shipelle cannot say whether it runs as a sandbox", s.Env, app, s.Sandboxes.Home().Name)
}

func asSandbox(err error) ([]sandboxes.Sandbox, error) {
	var p *protectedError
	if errors.As(err, &p) && len(p.boxes) > 0 {
		return p.boxes, nil
	}
	return nil, err
}

func currentSandbox(boxes []sandboxes.Sandbox) sandboxes.Sandbox {
	var out sandboxes.Sandbox
	for _, b := range boxes {
		runs, best := strings.EqualFold(b.State, "Running"), strings.EqualFold(out.State, "Running")
		if out.ID == "" || runs && !best || runs == best && b.Labels[sandboxes.RevisionLabel] > out.Labels[sandboxes.RevisionLabel] {
			out = b
		}
	}
	return out
}

func (s *Server) sandboxStatus(ctx context.Context, app string, missing error) (*sandboxStatus, error) {
	if s.Sandboxes == nil || !strings.Contains(missing.Error(), "not found in env") {
		return nil, nil
	}
	ctx = s.withValues(ctx, app, nil)
	boxes, err := s.sandboxesOf(ctx, app)
	if err != nil {
		return nil, fmt.Errorf("env %s has no container app %s, and sandbox group %s could not be read: %w", s.Env, app, s.Sandboxes.Home().Name, err)
	}
	if len(boxes) == 0 {
		return nil, nil
	}
	box := currentSandbox(boxes)
	images, err := s.Sandboxes.ImagesOf(ctx, app)
	if err != nil {
		return nil, fmt.Errorf("the image of %s could not be read: %w", app, shown(ctx, err))
	}
	out := &sandboxStatus{Name: app, Type: appconfig.TypeSandbox, Revision: box.Labels[sandboxes.RevisionLabel], Sandbox: box}
	for _, d := range images {
		if d.Labels[sandboxes.RevisionLabel] == out.Revision {
			out.Image = d.Image.Base
		}
	}
	out.Tag, out.Digest = apps.TagAndDigest(out.Image)
	return out, nil
}

func (s *Server) noSandboxLogs(ctx context.Context, app string) string {
	if s.Sandboxes == nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, sandboxCheckLimit)
	defer cancel()
	if boxes, err := s.Sandboxes.Of(ctx, app); err != nil || len(boxes) == 0 {
		return ""
	}
	return app + " runs as a sandbox, and shipelle cannot show what its main process printed: Azure gives that only over a connection whose messages it does not document. Let the program write to a file as well, and read it with shipelle exec " + app + " -- cat <file>"
}

func noShell(app string) string {
	return app + " runs as a sandbox, and shipelle cannot open a shell in it: Azure does not document the messages of that connection. Run one command with shipelle exec " + app + " -- <command>"
}

func sandboxAttrs(b sandboxes.Sandbox) []any {
	return []any{"type", appconfig.TypeSandbox, "revision", b.Labels[sandboxes.RevisionLabel], "sandbox", b.ID, "group", b.Group}
}

func (s *Server) powerSandbox(ctx context.Context, caller Caller, app, action string, boxes []sandboxes.Sandbox) (int, error) {
	for _, b := range boxes {
		if strings.EqualFold(b.State, "Creating") {
			return 0, &protectedError{msg: "cannot " + action + " " + app + " while its sandbox " + b.ID + " is being created: try again when its deploy has ended"}
		}
	}
	ctx = s.withValues(ctx, app, nil)
	send, want := s.Sandboxes.Stop, "Stopped"
	if action == "start" {
		send, want = s.Sandboxes.Resume, "Running"
		boxes = []sandboxes.Sandbox{currentSandbox(boxes)}
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.waiting().sandboxPowerLimit)
	defer cancel()
	until, _ := ctx.Deadline()
	status := http.StatusOK
	for _, b := range boxes {
		if strings.EqualFold(b.State, want) {
			continue
		}
		if action == "start" || !strings.EqualFold(b.State, "Stopping") {
			err := send(ctx, b.ID)
			if err != nil && ctx.Err() == nil {
				return 0, hidden(ctx, err)
			}
			s.audit("app."+action, caller, app, sandboxAttrs(b)...)
		}
		err := waitUntil(until, s.waiting().sandboxEvery, func() (bool, string, error) {
			state, err := s.Sandboxes.State(ctx, b.ID)
			if err != nil {
				return false, hidden(ctx, err).Error(), nil
			}
			if action == "stop" && strings.EqualFold(state, "StopFailed") {
				return false, "", fmt.Errorf("Azure failed to stop sandbox %s of %s", b.ID, app)
			}
			return strings.EqualFold(state, want), state, nil
		})
		if errors.Is(err, errNotYet) {
			status = http.StatusAccepted
		} else if err != nil {
			return 0, err
		}
	}
	return status, nil
}

func (s *Server) execSandbox(w http.ResponseWriter, r *http.Request, caller Caller) {
	app := r.PathValue("app")
	boxes, err := asSandbox(s.refuseUnlessOurs(r.Context(), "run a command in", app))
	if err != nil {
		s.armFail(w, "exec.start", app, caller, err)
		return
	}
	if len(boxes) == 0 {
		s.armFail(w, "exec.start", app, caller, s.orUnread(app, fmt.Errorf("sandbox of %s %w", app, arm.ErrNotFound)))
		return
	}
	var body struct {
		Command []string `json:"command"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxSandboxCommand)
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Command) == 0 || body.Command[0] == "" {
		fail(w, http.StatusBadRequest, "body must be {\"command\": [\"program\", \"argument\", ...]} of at most 256 KB")
		return
	}
	box := currentSandbox(boxes)
	switch strings.ToLower(box.State) {
	case "stopped", "stopping", "creating":
		fail(w, http.StatusConflict, "the sandbox of "+app+" is not running (its state is "+box.State+"): shipelle start "+app+" starts a stopped one")
		return
	}
	_ = http.NewResponseController(w).SetReadDeadline(time.Time{})
	attrs := sandboxAttrs(box)
	s.audit("exec.start", caller, app, attrs...)
	start := time.Now()
	ctx, cancel := context.WithTimeout(r.Context(), s.waiting().sandboxExecLimit)
	defer cancel()
	ran, err := s.Sandboxes.Run(ctx, box.ID, body.Command)
	reason := "command"
	switch {
	case r.Context().Err() != nil:
		reason = "client"
	case ctx.Err() != nil:
		reason = "limit"
		err = fmt.Errorf("the command did not end within %s, the longest that shipelle waits for one in a sandbox, and it may still run", s.waiting().sandboxExecLimit)
	case err != nil:
		reason = "error"
		err = hidden(s.withValues(ctx, app, nil), err)
	}
	s.audit("exec.end", caller, app, append(attrs, "seconds", int(time.Since(start).Seconds()), "ended_by", reason)...)
	if err != nil {
		s.armFail(w, "exec.end", app, caller, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"env": s.Env, "app": app, "sandbox": box.ID, "revision": box.Labels[sandboxes.RevisionLabel], "exitCode": ran.ExitCode, "stdout": ran.Stdout, "stderr": ran.Stderr})
}
