package api

import (
	"context"
	"fmt"
	"net/http"
)

// What somebody on this machine can see and change.

// Overview is the agent as the platform knows it.
type Overview struct {
	Name            string `json:"name"`
	Team            string `json:"team"`
	Monitors        int    `json:"monitors"`
	LocalManagement bool   `json:"local_management"`
	LatestVersion   string `json:"latest_version"`
}

// Monitor is what the platform knows about a monitor of this agent.
type Monitor struct {
	ID          int64   `json:"id"`
	Name        string  `json:"name"`
	URL         string  `json:"url"`
	Interval    int     `json:"check_interval"`
	Up          bool    `json:"status"`
	Uptime      float64 `json:"uptime"`
	Disabled    bool    `json:"disabled"`
	PlanPaused  bool    `json:"plan_paused"`
	LastChecked *string `json:"last_checked"`
}

// State is one word for the list.
func (m Monitor) State() string {
	switch {
	case m.Disabled:
		return "paused"
	case m.PlanPaused:
		return "plan limit"
	case m.LastChecked == nil:
		return "pending"
	case m.Up:
		return "up"
	}
	return "DOWN"
}

func (c *Client) Overview(ctx context.Context) (Overview, error) {
	var overview Overview
	err := c.call(ctx, http.MethodGet, "/agent-runner/status/", nil, &overview)
	return overview, err
}

func (c *Client) Monitors(ctx context.Context) ([]Monitor, error) {
	var monitors []Monitor
	err := c.call(ctx, http.MethodGet, "/agent-runner/monitors/", nil, &monitors)
	return monitors, err
}

// AddMonitor creates a monitor. The platform fills in what data leaves out.
func (c *Client) AddMonitor(ctx context.Context, data map[string]any) (Monitor, error) {
	var created Monitor
	err := c.call(ctx, http.MethodPost, "/agent-runner/monitors/", data, &created)
	return created, err
}

func (c *Client) SetPaused(ctx context.Context, id int64, paused bool) error {
	return c.call(ctx, http.MethodPatch, monitorPath(id), map[string]bool{"disabled": paused}, nil)
}

func (c *Client) DeleteMonitor(ctx context.Context, id int64) error {
	return c.call(ctx, http.MethodDelete, monitorPath(id), nil, nil)
}

func monitorPath(id int64) string { return fmt.Sprintf("/agent-runner/monitors/%d/", id) }
