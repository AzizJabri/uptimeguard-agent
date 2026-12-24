package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/AzizJabri/uptimeguard-agent/internal/check"
	"github.com/AzizJabri/uptimeguard-agent/internal/machine"
)

// What the running agent needs.

// Enrolled is the answer to a setup token.
type Enrolled struct {
	Key   string `json:"key"`
	Agent struct {
		Name string `json:"name"`
	} `json:"agent"`
}

// Enroll exchanges a setup token, which works once, for the key of the agent.
func Enroll(ctx context.Context, url, token string, info machine.Info) (Enrolled, error) {
	var enrolled Enrolled
	err := (&Client{URL: url}).call(ctx, http.MethodPost, "/agent-runner/enroll/", struct {
		Token string `json:"token"`
		machine.Info
	}{token, info}, &enrolled)
	if err == nil && enrolled.Key == "" {
		err = errors.New("the server sent no key")
	}
	return enrolled, err
}

// Jobs returns the monitors to check, and false if nothing changed.
func (c *Client) Jobs(ctx context.Context) ([]check.Job, bool, error) {
	var jobs []check.Job
	header := http.Header{}
	if c.jobsTag != "" {
		header.Set("If-None-Match", c.jobsTag)
	}
	response, err := c.request(ctx, http.MethodGet, "/agent-runner/jobs/", nil, &jobs, header)
	if err != nil {
		return nil, false, err
	}
	if response.StatusCode == http.StatusNotModified {
		return nil, false, nil
	}
	c.jobsTag = response.Header.Get("ETag")
	return jobs, true, nil
}

// SendResults reports what the checks have found, at most 500 at once.
func (c *Client) SendResults(ctx context.Context, results []check.Result) error {
	return c.call(ctx, http.MethodPost, "/agent-runner/results/", results, nil)
}

// SendStatus reports the version and the state of the machine.
func (c *Client) SendStatus(ctx context.Context, info machine.Info) error {
	return c.call(ctx, http.MethodPost, "/agent-runner/status/", info, nil)
}

// ForgetJobs makes the next Jobs return the list even if it is the same.
func (c *Client) ForgetJobs() { c.jobsTag = "" }
