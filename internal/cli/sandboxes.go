package cli

import (
	"context"
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/orbelle/shipelle/internal/age"
	"github.com/orbelle/shipelle/internal/appconfig"
	"github.com/orbelle/shipelle/internal/client"
)

func appsJSON(list client.AppList) []any {
	out := []any{}
	for _, a := range list.Apps {
		out = append(out, struct {
			client.App
			Type string `json:"type"`
		}{a, appconfig.TypeContainer})
	}
	for _, b := range list.Sandboxes {
		typ := ""
		if b.Name != "" {
			typ = appconfig.TypeSandbox
		}
		out = append(out, struct {
			Kind string `json:"kind"`
			Type string `json:"type,omitempty"`
			client.ListedSandbox
		}{"sandbox", typ, b})
	}
	for _, u := range list.UnreadSandboxGroups {
		out = append(out, struct {
			Kind string `json:"kind"`
			client.UnreadSandboxGroup
		}{"unreadSandboxGroup", u})
	}
	return out
}

func labelCell(labels map[string]string) string {
	var out []string
	for k, v := range labels {
		out = append(out, k+"="+v)
	}
	sort.Strings(out)
	return strings.Join(out, ",")
}

func printSandboxes(d deps, list client.AppList, stdout, stderr io.Writer) {
	now := time.Now
	if d.now != nil {
		now = d.now
	}
	others := slices.DeleteFunc(slices.Clone(list.Sandboxes), func(b client.ListedSandbox) bool { return b.Name != "" })
	if len(others) > 0 {
		fmt.Fprintln(stdout, "\nSandboxes that shipelle did not deploy:")
		tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "SANDBOX\tGROUP\tLABELS\tCPU\tMEMORY\tDISK\tSTATE\tAGE")
		for _, b := range others {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", orDash(b.ID), b.Group, orDash(labelCell(b.Labels)), orDash(b.CPU), orDash(b.Memory), orDash(b.Disk), orDash(b.State), orDash(age.Of(b.Created, now())))
		}
		_ = tw.Flush()
	}
	for _, u := range list.UnreadSandboxGroups {
		fmt.Fprintf(stderr, "shipelle: sandbox group %s could not be read: %s\n", u.Group, u.Error)
	}
}

func printSandboxStatus(d deps, st client.Status, asJSON bool, stdout io.Writer) {
	b := st.Sandbox
	if asJSON {
		printJSON(stdout, struct {
			Name     string          `json:"name"`
			Type     string          `json:"type"`
			Image    string          `json:"image"`
			Tag      string          `json:"tag,omitempty"`
			Digest   string          `json:"digest,omitempty"`
			Revision string          `json:"revision"`
			Sandbox  *client.Sandbox `json:"sandbox"`
		}{st.Name, st.Type, st.Image, st.Tag, st.Digest, st.Revision, b})
		return
	}
	now := time.Now
	if d.now != nil {
		now = d.now
	}
	fmt.Fprintf(stdout, "app          %s\ntype         %s\nstate        %s\nimage        %s\n", st.Name, st.Type, orDash(b.State), orDash(st.Image))
	fmt.Fprintf(stdout, "size         cpu %s, memory %s, disk %s\nage          %s\n", orDash(b.CPU), orDash(b.Memory), orDash(b.Disk), orDash(age.Of(b.Created, now())))
	fmt.Fprintf(stdout, "group        %s\nsandbox      %s\nrevision     %s\n", b.Group, b.ID, orDash(st.Revision))
}

func runInSandbox(ctx context.Context, c client.Client, label, app string, command []string, asJSON bool, stdout, stderr io.Writer) int {
	ran, err := c.RunInSandbox(ctx, app, command)
	if err != nil {
		return appFail(stderr, app, label, err)
	}
	if asJSON {
		printJSON(stdout, map[string]any{
			"env": label, "app": app, "sandbox": ran.Sandbox, "revision": ran.Revision,
			"command": command, "exit_code": ran.ExitCode, "output": ran.Stdout, "stderr": ran.Stderr,
		})
		return ran.ExitCode
	}
	fmt.Fprint(stdout, ran.Stdout)
	fmt.Fprint(stderr, ran.Stderr)
	return ran.ExitCode
}
