package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"
)

const maxResponse = 10 << 20

func userAgent() string { return "UptimeGuard-Agent/" + version }

// Server is the platform. All connections to it are opened from here.
type Server struct {
	url, key string
	jobsTag  string
}

var platform = &http.Client{
	Timeout: 30 * time.Second,
	// Never sends the key to another address
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// StatusError is an answer of the platform that is not a success.
type StatusError struct {
	Code   int
	Detail string
}

func (e *StatusError) Error() string {
	if e.Detail != "" {
		return e.Detail
	}
	return fmt.Sprintf("the server answered with status %d", e.Code)
}

func hasStatus(err error, code int) bool {
	var status *StatusError
	return errors.As(err, &status) && status.Code == code
}

func (s *Server) call(ctx context.Context, method, path string, in, out any) error {
	_, err := s.request(ctx, method, path, in, out, nil)
	return err
}

func (s *Server) request(ctx context.Context, method, path string, in, out any, header http.Header) (*http.Response, error) {
	var body io.Reader
	if in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(data)
	}
	request, err := http.NewRequestWithContext(ctx, method, s.url+path, body)
	if err != nil {
		return nil, err
	}
	for name, values := range header {
		request.Header[name] = values
	}
	request.Header.Set("User-Agent", userAgent())
	request.Header.Set("Content-Type", "application/json")
	if s.key != "" {
		request.Header.Set("Authorization", "Bearer "+s.key)
	}
	response, err := platform.Do(request)
	if err != nil {
		return nil, fmt.Errorf("the server can't be reached: %w", err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, maxResponse))
	if err != nil {
		return nil, fmt.Errorf("the server can't be reached: %w", err)
	}
	if response.StatusCode == http.StatusNotModified {
		return response, nil
	}
	if response.StatusCode < 200 || response.StatusCode > 299 {
		return nil, &StatusError{response.StatusCode, readDetail(data)}
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			return nil, fmt.Errorf("the server sent an unexpected answer: %w", err)
		}
	}
	return response, nil
}

// readDetail finds the message in an error of the API: {"detail": "…"} or
// {"field": ["…"]}.
func readDetail(data []byte) string {
	var fields map[string]any
	if json.Unmarshal(data, &fields) != nil {
		return ""
	}
	if detail, ok := fields["detail"].(string); ok {
		return detail
	}
	var messages []string
	for name, value := range fields {
		if list, ok := value.([]any); ok && len(list) > 0 {
			if len(fields) == 1 {
				return fmt.Sprint(list[0]) // says itself what it is about
			}
			messages = append(messages, fmt.Sprintf("%s: %v", name, list[0]))
		}
	}
	slices.Sort(messages)
	return strings.Join(messages, " ")
}

// ── Setup ───────────────────────────────────────────────────────────────────

// Machine is what the platform shows about this machine.
type Machine struct {
	Version  string  `json:"version"`
	Hostname string  `json:"hostname"`
	OS       string  `json:"os"`
	Arch     string  `json:"arch"`
	Health   *Health `json:"health,omitempty"`
}

type Enrolled struct {
	Key   string `json:"key"`
	Agent struct {
		Name string `json:"name"`
	} `json:"agent"`
}

// enroll exchanges a setup token, which works once, for the key of the agent.
func enroll(ctx context.Context, url, token string, machine Machine) (Enrolled, error) {
	var enrolled Enrolled
	err := (&Server{url: url}).call(ctx, http.MethodPost, "/agent-runner/enroll/", struct {
		Token string `json:"token"`
		Machine
	}{token, machine}, &enrolled)
	if err == nil && enrolled.Key == "" {
		err = errors.New("the server sent no key")
	}
	return enrolled, err
}

// ── Work ────────────────────────────────────────────────────────────────────

// jobs returns the monitors to check, and false if nothing changed.
func (s *Server) jobs(ctx context.Context) ([]Job, bool, error) {
	var jobs []Job
	header := http.Header{}
	if s.jobsTag != "" {
		header.Set("If-None-Match", s.jobsTag)
	}
	response, err := s.request(ctx, http.MethodGet, "/agent-runner/jobs/", nil, &jobs, header)
	if err != nil {
		return nil, false, err
	}
	if response.StatusCode == http.StatusNotModified {
		return nil, false, nil
	}
	s.jobsTag = response.Header.Get("ETag")
	return jobs, true, nil
}

func (s *Server) sendResults(ctx context.Context, results []Result) error {
	return s.call(ctx, http.MethodPost, "/agent-runner/results/", results, nil)
}

func (s *Server) sendStatus(ctx context.Context, machine Machine) error {
	return s.call(ctx, http.MethodPost, "/agent-runner/status/", machine, nil)
}

// ── Management from this machine ────────────────────────────────────────────

// Overview is the agent as the platform knows it.
type Overview struct {
	Name            string `json:"name"`
	Team            string `json:"team"`
	Monitors        int    `json:"monitors"`
	LocalManagement bool   `json:"local_management"`
	LatestVersion   string `json:"latest_version"`
}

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

func (m Monitor) state() string {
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
