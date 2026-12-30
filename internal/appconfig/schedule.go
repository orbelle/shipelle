package appconfig

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

type Schedule struct {
	Name     string   `json:"name"`
	Schedule string   `json:"schedule"`
	Command  []string `json:"command"`
}

type cronField struct {
	name     string
	min, max int
}

var cronFields = []cronField{
	{"minute", 0, 59},
	{"hour", 0, 23},
	{"day of the month", 1, 31},
	{"month", 1, 12},
	{"day of the week", 0, 6},
}

var cronNumber = regexp.MustCompile(`^[0-9]{1,2}$`)

func (f cronField) number(text string) (int, error) {
	if !cronNumber.MatchString(text) {
		return 0, fmt.Errorf("%s %q is not a number", f.name, text)
	}
	n, err := strconv.Atoi(text)
	if err != nil {
		return 0, err
	}
	if n < f.min || n > f.max {
		return 0, fmt.Errorf("%s %d is not between %d and %d", f.name, n, f.min, f.max)
	}
	return n, nil
}

func (f cronField) check(text string) error {
	for _, part := range strings.Split(text, ",") {
		span, step, stepped := strings.Cut(part, "/")
		first, last, ranged := strings.Cut(span, "-")
		if stepped {
			if n, err := strconv.Atoi(step); !cronNumber.MatchString(step) || err != nil || n < 1 || n > f.max {
				return fmt.Errorf("%s step %q is not a number between 1 and %d", f.name, step, f.max)
			}
			if span != "*" && !ranged {
				return fmt.Errorf("%s %q has a step, which follows only * or a range such as %d-%d", f.name, part, f.min, f.max)
			}
		}
		if span == "*" {
			continue
		}
		from, err := f.number(first)
		if err != nil {
			return err
		}
		if !ranged {
			continue
		}
		to, err := f.number(last)
		if err != nil {
			return err
		}
		if from > to {
			return fmt.Errorf("%s range %s ends before it starts", f.name, span)
		}
	}
	return nil
}

func checkCron(text string) error {
	fields := strings.Fields(text)
	if len(fields) != len(cronFields) {
		return fmt.Errorf("it has %d fields, and a schedule has five: minute, hour, day of the month, month and day of the week, such as \"0 2 * * *\"", len(fields))
	}
	for i, f := range cronFields {
		if err := f.check(fields[i]); err != nil {
			return err
		}
	}
	return nil
}

func checkSchedules(schedules []Schedule) Problems {
	var p Problems
	seen := map[string]bool{}
	for i, s := range schedules {
		if seen[s.Name] {
			p = append(p, fmt.Sprintf("schedules: %s is given twice", s.Name))
		}
		seen[s.Name] = true
		if err := checkCron(s.Schedule); err != nil {
			p = append(p, fmt.Sprintf("schedules: %s: schedule %q cannot be read: %v", s.Name, s.Schedule, err))
		}
		schedules[i].Schedule = strings.Join(strings.Fields(s.Schedule), " ")
	}
	return p
}
