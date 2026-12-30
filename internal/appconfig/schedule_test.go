package appconfig

import (
	"strings"
	"testing"
)

const scheduleBase = "version = 1\nname = \"web\"\nimage = \"web\"\nport = 80\nhealth = \"/\"\n"

func schedule(name, when string) string {
	return "\n[[schedules]]\nname = \"" + name + "\"\nschedule = \"" + when + "\"\ncommand = [\"/app\", \"clean\"]\n"
}

func TestSchedulesAreRead(t *testing.T) {
	for _, when := range []string{"* * * * *", "0 2 * * *", "*/15 * * * *", "0 8 * * 1-5", "5,35 0-12/3 1 1,7 0", "  0  2 * *  6 "} {
		cfg, err := Parse(scheduleBase+schedule("nightly", when), "dev")
		if err != nil {
			t.Errorf("%q: %v", when, err)
			continue
		}
		s := cfg.Schedules[0]
		if s.Name != "nightly" || s.Schedule != strings.Join(strings.Fields(when), " ") || strings.Join(s.Command, " ") != "/app clean" {
			t.Errorf("%q: %+v", when, s)
		}
	}
	cfg, err := Parse(scheduleBase+schedule("nightly", "0 2 * * *")+"\n[env.dev]\nschedules = []\n", "dev")
	if err != nil || len(cfg.Schedules) != 0 {
		t.Fatalf("an environment without the schedule: %+v %v", cfg.Schedules, err)
	}
}

func TestSchedulesThatCannotBeReadAreRefusedWithTheReason(t *testing.T) {
	for when, reason := range map[string]string{
		"":                 "it has 0 fields",
		"daily":            "it has 1 fields",
		"0 2 * *":          "it has 4 fields",
		"0 0 2 * * *":      "it has 6 fields",
		"60 2 * * *":       "minute 60 is not between 0 and 59",
		"0 24 * * *":       "hour 24 is not between 0 and 23",
		"0 2 0 * *":        "day of the month 0 is not between 1 and 31",
		"0 2 * 13 *":       "month 13 is not between 1 and 12",
		"0 2 * * 7":        "day of the week 7 is not between 0 and 6",
		"0 2 * * MON":      `day of the week "MON" is not a number`,
		"0 -2 * * *":       `hour "" is not a number`,
		"0 2, * * *":       `hour "" is not a number`,
		"0 5-2 * * *":      "hour range 5-2 ends before it starts",
		"*/0 * * * *":      `minute step "0" is not a number between 1 and 59`,
		"*/x * * * *":      `minute step "x" is not a number between 1 and 59`,
		"5/10 * * * *":     `minute "5/10" has a step`,
		"0 1-2-3 * * *":    `hour "2-3" is not a number`,
		"0 2 * * 1-5,8":    "day of the week 8 is not between 0 and 6",
		"99999999 * * * *": `minute "99999999" is not a number`,
	} {
		_, err := Parse(scheduleBase+schedule("nightly", when), "dev")
		if err == nil || !strings.Contains(err.Error(), "schedules: nightly: schedule") || !strings.Contains(err.Error(), "cannot be read") || !strings.Contains(err.Error(), reason) {
			t.Errorf("%q: %v, want %q", when, err, reason)
		}
	}
}

func TestSchedulesRefuses(t *testing.T) {
	for name, c := range map[string][2]string{
		"twice":      {scheduleBase + schedule("nightly", "0 2 * * *") + schedule("nightly", "0 3 * * *"), "nightly is given twice"},
		"name":       {scheduleBase + schedule("night-ly", "0 2 * * *"), "/schedules/0/name"},
		"no command": {scheduleBase + "\n[[schedules]]\nname = \"nightly\"\nschedule = \"0 2 * * *\"\n", "/schedules/0"},
		"sandbox":    {"version = 1\nname = \"web\"\nimage = \"web\"\ntype = \"sandbox\"\n" + schedule("nightly", "0 2 * * *"), "schedules: only a container app has this setting"},
	} {
		if _, err := Parse(c[0], "dev"); err == nil || !strings.Contains(err.Error(), c[1]) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
