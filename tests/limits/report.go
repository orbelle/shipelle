package main

import (
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"sync"
)

type verdict string

const (
	holds   verdict = "holds"
	broken  verdict = "does not hold"
	untried verdict = "could not be tried"
)

type row struct {
	section, cell string
	columns       int
}

var notTried = []string{"Decisions for the owner"}

func designRows(design string) []row {
	var out []row
	section, inTable := "", false
	for _, line := range strings.Split(design, "\n") {
		if heading, ok := strings.CutPrefix(line, "## "); ok {
			section = heading
		}
		if heading, ok := strings.CutPrefix(line, "### "); ok {
			section = heading
		}
		if !strings.HasPrefix(line, "| ") {
			inTable = strings.HasPrefix(line, "|--")
			continue
		}
		if inTable && !slices.Contains(notTried, section) {
			cells := strings.Split(strings.Trim(line, "| "), " | ")
			out = append(out, row{section, cells[0], len(cells)})
		}
	}
	return out
}

func (r row) is(key string) bool {
	section, cell, named := strings.Cut(key, ": ")
	if !named || strings.HasPrefix(key, "`") {
		return r.cell == key
	}
	return r.section == section && strings.HasPrefix(r.cell, cell)
}

type result struct {
	verdict verdict
	got     string
}

type report struct {
	mu     sync.Mutex
	rows   []row
	got    map[row][]result
	lost   []string
	hidden []string
}

func newReport(design string) (*report, error) {
	rows := designRows(design)
	if len(rows) == 0 {
		return nil, errors.New("the design has no tables")
	}
	return &report{rows: rows, got: map[row][]result{}}, nil
}

func (p *report) at(key string) row {
	var found []row
	for _, r := range p.rows {
		if r.is(key) {
			found = append(found, r)
		}
	}
	if len(found) != 1 {
		panic(fmt.Sprintf("%d rows of the design are %q", len(found), key))
	}
	return found[0]
}

func (p *report) say(key string, v verdict, got string) {
	at := p.at(key)
	p.mu.Lock()
	defer p.mu.Unlock()
	p.got[at] = append(p.got[at], result{v, got})
}

func (p *report) lose(why string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.lost = append(p.lost, why)
}

func (p *report) anyLost() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.lost) > 0
}

func (p *report) of(r row) result {
	got := p.got[r]
	if len(got) == 0 {
		return result{untried, p.whyNot(r)}
	}
	out := result{verdict: holds}
	var said []string
	for _, g := range got {
		if g.verdict == broken || g.verdict == untried && out.verdict == holds {
			out.verdict = g.verdict
		}
		text := g.got
		if g.verdict != holds {
			text = strings.ToUpper(string(g.verdict)) + ", " + text
		}
		if !slices.Contains(said, text) {
			said = append(said, text)
		}
	}
	out.got = strings.Join(said, "; ")
	return out
}

func (p *report) whyNot(r row) string {
	for _, n := range needsMore {
		if r.section == n.key || strings.Contains(n.key, ": ") && r.is(n.key) {
			return n.why
		}
	}
	if len(p.lost) > 0 {
		return "the script did not get this far: " + strings.Join(p.lost, "; ")
	}
	return "the script did not get this far"
}

func (p *report) write(w io.Writer) (failed int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	count := map[verdict]int{}
	section := ""
	for _, r := range p.rows {
		if r.section != section {
			section = r.section
			fmt.Fprintf(w, "\n%s\n", section)
		}
		res := p.of(r)
		count[res.verdict]++
		fmt.Fprintf(w, "  %-18s  %s\n%22s%s\n", res.verdict, r.cell, "", res.got)
	}
	fmt.Fprintf(w, "\n%d rows: %d hold, %d do not hold, %d could not be tried\n", len(p.rows), count[holds], count[broken], count[untried])
	return count[broken]
}

var secretShapes = []*regexp.Regexp{
	regexp.MustCompile(`eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]*`),
	regexp.MustCompile(`shipelle(?:agent|dt)_[A-Za-z0-9_-]+`),
	regexp.MustCompile(`(?i)bearer [^\s"]+`),
	regexp.MustCompile(`(?i)\b(?:sig|password|access_token|refresh_token)=[^&\s"]+`),
	regexp.MustCompile(`://[^/\s:@"]*:[^@\s"]+@`),
}

const hiddenText = "[hidden]"

func (p *report) hide(values ...string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, v := range values {
		if len(v) >= 6 {
			p.hidden = append(p.hidden, v)
		}
	}
}

func (p *report) clean(text string) string {
	for _, v := range p.hidden {
		text = strings.ReplaceAll(text, v, hiddenText)
	}
	for _, shape := range secretShapes {
		text = shape.ReplaceAllString(text, hiddenText)
	}
	return text
}

type cleanWriter struct {
	report *report
	mu     sync.Mutex
	to     io.Writer
}

func (w *cleanWriter) line(format string, args ...any) {
	w.report.mu.Lock()
	text := w.report.clean(fmt.Sprintf(format, args...))
	w.report.mu.Unlock()
	w.mu.Lock()
	defer w.mu.Unlock()
	fmt.Fprintln(w.to, text)
}
