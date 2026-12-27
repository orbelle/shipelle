package front

import (
	"sort"
	"strings"
	"time"

	"github.com/orbelle/shipelle/internal/age"
	"github.com/orbelle/shipelle/internal/dashpb"
)

type sandboxRow struct {
	ID      string
	Group   string
	Labels  []string
	Size    string
	State   string
	Age     string
	Created time.Time
}

type unreadGroup struct {
	Group string
	Error string
}

type sandboxList struct {
	Rows    []sandboxRow
	Unread  []unreadGroup
	Pending bool
}

func sandboxesOf(s *dashpb.Sandboxes, now time.Time) *sandboxList {
	if s == nil {
		return nil
	}
	out := &sandboxList{Pending: s.GetPending()}
	for _, u := range s.GetUnread() {
		out.Unread = append(out.Unread, unreadGroup{Group: u.GetGroup(), Error: u.GetError()})
	}
	for _, b := range s.GetList() {
		created := fromMs(b.GetCreatedUnixMs())
		r := sandboxRow{ID: b.GetId(), Group: b.GetGroup(), State: b.GetState(), Created: created, Age: age.Of(created, now)}
		for k, v := range b.GetLabels() {
			r.Labels = append(r.Labels, k+":"+v)
		}
		sort.Strings(r.Labels)
		var size []string
		for _, p := range [][2]string{{"cpu", b.GetCpu()}, {"memory", b.GetMemory()}, {"disk", b.GetDisk()}} {
			if p[1] != "" {
				size = append(size, p[0]+" "+p[1])
			}
		}
		r.Size = strings.Join(size, ", ")
		out.Rows = append(out.Rows, r)
	}
	return out
}
