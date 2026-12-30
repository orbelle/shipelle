package client

import (
	"context"
	"strconv"
	"time"
)

type Schedule struct {
	Name     string `json:"name"`
	Schedule string `json:"schedule"`
}

type Run struct {
	Schedule string    `json:"schedule"`
	Run      string    `json:"run"`
	Result   string    `json:"result"`
	Started  time.Time `json:"started,omitzero"`
	Ended    time.Time `json:"ended,omitzero"`
	Output   []string  `json:"output"`
}

type Runs struct {
	Env       string     `json:"env"`
	App       string     `json:"app"`
	Schedules []Schedule `json:"schedules"`
	Runs      []Run      `json:"runs"`
}

func (c Client) Runs(ctx context.Context, app string, limit int) (Runs, error) {
	var out Runs
	p, err := appPath(app, "runs")
	if err != nil {
		return out, err
	}
	return out, c.read(ctx, p+"?limit="+strconv.Itoa(limit), &out)
}
