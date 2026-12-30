package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/orbelle/shipelle/internal/env"
	"github.com/orbelle/shipelle/internal/sandboxes"
)

type sandboxToken struct{}

func (sandboxToken) Token(context.Context) (string, error) {
	return "mi:mi-client:https://management.azuredevcompute.io", nil
}

func sandboxReader(t *testing.T) *sandboxes.Reader {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc(sandboxGroupPath, newSandboxFake().serve)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	groups, err := sandboxes.ParseGroups("westeurope/" + sandboxGroup)
	if err != nil {
		t.Fatal(err)
	}
	return &sandboxes.Reader{Groups: groups, URL: srv.URL + "/sandbox", Scope: env.Scope{Subscription: "e2e-sub", ResourceGroup: "dev-e2e-rg"}, Tokens: sandboxToken{}, HTTP: srv.Client()}
}

func TestTheSandboxGroupHoldsARunningAndAStoppedSandbox(t *testing.T) {
	list, unread := sandboxReader(t).List(context.Background())
	if len(unread) != 0 || len(list) != 2 {
		t.Fatalf("%+v, unread %+v", list, unread)
	}
	states := map[string]string{}
	for _, b := range list {
		states[b.ID] = b.State
	}
	if states[runningSandbox] != "Running" || states[stoppedSandbox] != "Stopped" {
		t.Fatalf("states %v", states)
	}
}

func TestASandboxKeepsItsCreatedAt(t *testing.T) {
	r := sandboxReader(t)
	first, _ := r.List(context.Background())
	time.Sleep(time.Millisecond)
	second, _ := r.List(context.Background())
	if len(first) != 2 || len(second) != 2 {
		t.Fatalf("first %+v, second %+v", first, second)
	}
	for i := range first {
		if first[i].Created.IsZero() || first[i].ID != second[i].ID || !first[i].Created.Equal(second[i].Created) {
			t.Errorf("first %+v, second %+v", first[i], second[i])
		}
	}
}

func TestTheEndToEndRunShowsBothSandboxes(t *testing.T) {
	for file, wants := range map[string][]string{
		"../compose.yaml": {"SHIPELLE_SERVER_SANDBOX_GROUPS: westeurope/" + sandboxGroup, "SHIPELLE_SERVER_SANDBOX_URL: http://fakeazure:8090/sandbox"},
		"../run.sh":       {"^" + runningSandbox + " .* Running ", "^" + stoppedSandbox + " .* Stopped "},
	} {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range wants {
			if !strings.Contains(string(b), want) {
				t.Errorf("%s lacks %q", file, want)
			}
		}
	}
}

func TestADeployedSandboxLivesUntilItIsRemoved(t *testing.T) {
	r, ctx := sandboxReader(t), context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	state := func(id string, want ...string) {
		t.Helper()
		for _, w := range want {
			got, err := r.State(ctx, id)
			if must(err); got != w {
				t.Fatalf("state %s, want %s", got, w)
			}
		}
	}
	image := "exampleregistry.azurecr.io/apps/e2e-box@" + imageDigest("apps/e2e-box", "v1")
	disk, err := r.BuildImage(ctx, image, pullIdentity, map[string]string{"a": "b"})
	must(err)
	if _, err := r.Create(ctx, sandboxes.New{DiskImage: disk.ID}); err == nil {
		t.Fatal("a sandbox runs from an image that is not built")
	}
	for _, want := range []string{"Building", "Ready"} {
		if d, err := r.Image(ctx, disk.ID); err != nil || d.Status.State != want || d.Image.Base != image {
			t.Fatalf("%+v %v, want %s", d, err, want)
		}
	}
	box, err := r.Create(ctx, sandboxes.New{DiskImage: disk.ID, CPU: "1000m", Memory: "2048Mi", Environment: map[string]string{"MODE": "e2e"}})
	must(err)
	state(box.ID, "Creating", "Running")
	ran, err := r.Run(ctx, box.ID, []string{"sh", "-c", "echo $MODE; echo oops >&2; exit 3"})
	if must(err); ran.ExitCode != 3 || ran.Stdout != "e2e\n" || ran.Stderr != "oops\n" {
		t.Fatalf("%+v", ran)
	}
	must(r.Stop(ctx, box.ID))
	state(box.ID, "Stopping", "Stopped")
	if _, err := r.Run(ctx, box.ID, []string{"true"}); err == nil {
		t.Fatal("a stopped sandbox runs a command")
	}
	must(r.Resume(ctx, box.ID))
	state(box.ID, "Creating", "Running")
	if r.DeleteImage(ctx, disk.ID) == nil {
		t.Fatal("an image in use is deleted")
	}
	snaps, err := r.SnapshotsOf(ctx, map[string]bool{box.ID: true})
	if must(err); len(snaps) != 1 {
		t.Fatalf("snapshots %v", snaps)
	}
	must(r.Delete(ctx, box.ID))
	if r.DeleteImage(ctx, disk.ID) == nil {
		t.Fatal("the image of a snapshot is deleted")
	}
	must(r.DeleteSnapshot(ctx, snaps[0]))
	must(r.DeleteImage(ctx, disk.ID))
}

func TestASuspendNeedsAMode(t *testing.T) {
	r, ctx := sandboxReader(t), context.Background()
	disk, err := r.BuildImage(ctx, "exampleregistry.azurecr.io/apps/e2e-box@"+imageDigest("apps/e2e-box", "v1"), pullIdentity, nil)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := r.Image(ctx, disk.ID); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.Create(ctx, sandboxes.New{DiskImage: disk.ID, SuspendAfter: 2 * time.Hour}); err != nil {
		t.Errorf("shipelle's own request: %v", err)
	}
	req := httptest.NewRequest("POST", sandboxGroupPath+"sandboxes?api-version="+sandboxDeployAPIVersion, strings.NewReader(`{"lifecycle":{"autoSuspendPolicy":{"enabled":true,"interval":300}}}`))
	req.Header.Set("Authorization", "Bearer mi:mi-client:https://management.azuredevcompute.io")
	w := httptest.NewRecorder()
	newSandboxFake().serve(w, req)
	if want := `{"errors":{"AutoSuspendPolicy.Mode":["Mode is required when auto-suspend is enabled."]}}`; w.Code != 400 || strings.TrimSpace(w.Body.String()) != want {
		t.Errorf("%d %s", w.Code, w.Body)
	}
}

func TestTheEndToEndRunCoversTheLifeOfASandbox(t *testing.T) {
	run, err := os.ReadFile("../run.sh")
	if err != nil || !strings.Contains(string(run), "\n. \"$here/sandbox.sh\"\n") {
		t.Fatalf("run.sh does not run sandbox.sh: %v", err)
	}
	b, err := os.ReadFile("../sandbox.sh")
	if err != nil {
		t.Fatal(err)
	}
	at := 0
	for _, want := range []string{"deploy --image e2e-box:v1", `status e2e-box`, "deploy --image e2e-box:v2", "exec e2e-box -- sh", "stop e2e-box", "start e2e-box", "destroy e2e-box --confirm e2e-box", `= "$boxes_before" ]`} {
		i := strings.Index(string(b)[at:], want)
		if i < 0 {
			t.Fatalf("sandbox.sh lacks %q after the steps before it", want)
		}
		at += i
	}
}
