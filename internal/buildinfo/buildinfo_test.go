package buildinfo

import "testing"

func stamp(t *testing.T, version, build, commit string) {
	t.Helper()
	v, b, c := Version, BuildTime, Commit
	Version, BuildTime, Commit = version, build, commit
	t.Cleanup(func() { Version, BuildTime, Commit = v, b, c })
}

func TestStamped(t *testing.T) {
	stamp(t, "v0.1.40", "2026-11-24-06-10-05", "abc1234")
	if got := Display(); got != "2026-11-24 06:10" {
		t.Fatalf("Display: %q", got)
	}
	if got := Footer(); got != "shipelle v0.1.40 · 2026-11-24 06:10" {
		t.Fatalf("Footer: %q", got)
	}
	if got := String(); got != "v0.1.40 (2026-11-24-06-10-05, abc1234)" {
		t.Fatalf("String: %q", got)
	}
}

func TestUnstamped(t *testing.T) {
	stamp(t, "dev", "none", "none")
	if got := Display(); got != "none" {
		t.Fatalf("Display: %q", got)
	}
	if got := Footer(); got != "shipelle vdev · none" {
		t.Fatalf("Footer: %q", got)
	}
}
