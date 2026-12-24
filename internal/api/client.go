// Package api talks to the platform. All connections are opened from here.
package api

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

	"github.com/AzizJabri/uptimeguard-agent/internal/version"
)

const maxResponse = 10 << 20

// Client is the connection of one agent.
type Client struct {
	URL, Key string

	jobsTag string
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

// UnreachableError means that there was no answer at all.
type UnreachableError struct{ Err error }

func (e *UnreachableError) Error() string {
	return fmt.Sprintf("the server can't be reached: %v", e.Err)
}
func (e *UnreachableError) Unwrap() error { return e.Err }

// IsTemporary tells whether it makes sense to try again: the platform is away
// or has a problem of its own.
func IsTemporary(err error) bool {
	var unreachable *UnreachableError
	var status *StatusError
	return errors.As(err, &unreachable) || (errors.As(err, &status) && status.Code >= 500)
}

// HasStatus tells whether the platform answered with this status.
func HasStatus(err error, code int) bool {
	var status *StatusError
	return errors.As(err, &status) && status.Code == code
}

func (c *Client) call(ctx context.Context, method, path string, in, out any) error {
	_, err := c.request(ctx, method, path, in, out, nil)
	return err
}

func (c *Client) request(ctx context.Context, method, path string, in, out any, header http.Header) (*http.Response, error) {
	var body io.Reader
	if in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(data)
	}
	request, err := http.NewRequestWithContext(ctx, method, c.URL+path, body)
	if err != nil {
		return nil, err
	}
	for name, values := range header {
		request.Header[name] = values
	}
	request.Header.Set("User-Agent", version.UserAgent())
	request.Header.Set("Content-Type", "application/json")
	if c.Key != "" {
		request.Header.Set("Authorization", "Bearer "+c.Key)
	}
	response, err := platform.Do(request)
	if err != nil {
		return nil, &UnreachableError{err}
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, maxResponse))
	if err != nil {
		return nil, &UnreachableError{err}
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
