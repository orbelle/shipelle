package arm

import (
	"encoding/json"
	"time"
)

const zoneless = "2006-01-02T15:04:05.999999999"

type Time struct{ time.Time }

func ParseTime(s string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t, nil
	}
	return time.ParseInLocation(zoneless, s, time.UTC)
}

func (t *Time) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil || s == "" {
		*t = Time{}
		return nil
	}
	v, err := ParseTime(s)
	if err != nil {
		*t = Time{}
		return nil
	}
	t.Time = v
	return nil
}
