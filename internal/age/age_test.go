package age

import (
	"testing"
	"time"
)

func TestOf(t *testing.T) {
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	for ago, want := range map[time.Duration]string{
		-time.Minute: "0s", 42 * time.Second: "42s", 5*time.Minute + 9*time.Second: "5m",
		2*time.Hour + 37*time.Minute: "2h37m", 75 * time.Hour: "3d3h",
	} {
		if got := Of(now.Add(-ago), now); got != want {
			t.Errorf("%s ago is %q, want %q", ago, got, want)
		}
	}
	if got := Of(time.Time{}, now); got != "" {
		t.Errorf("no creation time gives the age %q", got)
	}
}
