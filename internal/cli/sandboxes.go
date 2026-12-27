package cli

import (
	"fmt"
	"io"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/orbelle/shipelle/internal/age"
	"github.com/orbelle/shipelle/internal/client"
)

func appsJSON(list client.AppList) []any {
	out := []any{}
	for _, a := range list.Apps {
		out = append(out, a)
	}
	for _, b := range list.Sandboxes {
		out = append(out, struct {
			Kind string `json:"kind"`
			client.Sandbox
		}{"sandbox", b})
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
	if len(list.Sandboxes) > 0 {
		fmt.Fprintln(stdout)
		tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "SANDBOX\tGROUP\tLABELS\tCPU\tMEMORY\tDISK\tSTATE\tAGE")
		for _, b := range list.Sandboxes {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", orDash(b.ID), b.Group, orDash(labelCell(b.Labels)), orDash(b.CPU), orDash(b.Memory), orDash(b.Disk), orDash(b.State), orDash(age.Of(b.Created, now())))
		}
		_ = tw.Flush()
	}
	for _, u := range list.UnreadSandboxGroups {
		fmt.Fprintf(stderr, "shipelle: sandbox group %s could not be read: %s\n", u.Group, u.Error)
	}
}
