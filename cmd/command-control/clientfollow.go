package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/samkirsch10/command-control/pkg/client"
)

// Exit codes of client commands that wait for an execution (CLI-2).
const (
	exitNotSucceeded = 2   // it finished failed, canceled, timed out or lost
	exitInterrupted  = 130 // Ctrl-C: stopped following; the execution goes on
)

// logPrinter writes output chunks like the web UI's log: lines of command
// and script steps carry their node's name; Ansible names hosts itself.
type logPrinter struct {
	w           io.Writer
	selfLabeled map[int]bool // Ansible steps
	partial     map[string]bool
}

func newLogPrinter(w io.Writer, spec client.JobSpec) *logPrinter {
	p := &logPrinter{w: w, selfLabeled: map[int]bool{}, partial: map[string]bool{}}
	for i, st := range spec.Steps {
		if st.Ansible != nil {
			p.selfLabeled[i] = true
		}
	}
	return p
}

func (p *logPrinter) print(c client.OutputChunk) {
	prefix := ""
	switch {
	case c.Stream == client.OutputChunkStreamSystem:
		prefix = "[command-control] "
	case deref(c.Node) != "" && !p.selfLabeled[c.Step]:
		prefix = deref(c.Node) + " | "
	}
	key := strconv.Itoa(c.Step) + "/" + deref(c.Node) + "/" + string(c.Stream)
	for _, line := range strings.SplitAfter(c.Data, "\n") {
		if line == "" {
			continue
		}
		// A line continued from the previous chunk has its prefix already.
		if !p.partial[key] {
			fmt.Fprint(p.w, prefix)
		}
		fmt.Fprint(p.w, line)
		p.partial[key] = !strings.HasSuffix(line, "\n")
	}
}

// printOutput prints an execution's stored output.
func (s *session) printOutput(cmd *cobra.Command, project, id string) error {
	d, err := s.api.GetExecutionWithResponse(cmd.Context(), project, id)
	if err := check(d, bodyOf(d), err); err != nil {
		return err
	}
	lp := newLogPrinter(cmd.OutOrStdout(), d.JSON200.Spec)
	after, limit := int64(0), 5000
	for {
		r, err := s.api.GetExecutionOutputWithResponse(cmd.Context(), project, id, &client.GetExecutionOutputParams{After: &after, Limit: &limit})
		if err := check(r, bodyOf(r), err); err != nil {
			return err
		}
		for _, c := range r.JSON200.Items {
			lp.print(c)
			after = c.Seq
		}
		if !r.JSON200.More || len(r.JSON200.Items) == 0 {
			return nil
		}
	}
}

// followToEnd streams an execution's output until it finishes, and fails
// with exitNotSucceeded unless it succeeded.
func (s *session) followToEnd(cmd *cobra.Command, project, id string) error {
	d, err := s.api.GetExecutionWithResponse(cmd.Context(), project, id)
	if err := check(d, bodyOf(d), err); err != nil {
		return err
	}
	logOut := cmd.OutOrStdout()
	if s.output == "json" || s.output == "yaml" {
		logOut = cmd.ErrOrStderr()
	}
	lp := newLogPrinter(logOut, d.JSON200.Spec)
	status, err := s.stream(cmd.Context(), project, id, lp)
	if errors.Is(err, context.Canceled) {
		return &exitError{code: exitInterrupted, msg: fmt.Sprintf("stopped following; execution %s goes on (cancel it with `command-control exec cancel %s`)", id, id)}
	}
	if err != nil {
		return err
	}
	if status != string(client.ExecutionStatusSucceeded) {
		return &exitError{code: exitNotSucceeded, msg: fmt.Sprintf("execution %s %s", id, status)}
	}
	fmt.Fprintf(cmd.ErrOrStderr(), "execution %s succeeded\n", id)
	return nil
}

var streamRetryBase = time.Second

// stream reads the output stream (API-7) until its final status event,
// reconnecting with Last-Event-ID if the connection drops.
func (s *session) stream(ctx context.Context, project, id string, lp *logPrinter) (string, error) {
	last := ""
	var tr http.RoundTripper
	if s.http != nil {
		tr = s.http.Transport
	}
	hc := &http.Client{Transport: tr} // no timeout: the stream lasts as long as the run
	failures := 0
	for {
		status, connected, err := s.streamOnce(ctx, hc, project, id, &last, lp)
		if status != "" || ctx.Err() != nil {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			return status, nil
		}
		var apiErr *streamHTTPError
		if errors.As(err, &apiErr) {
			return "", err // not found, forbidden, …: retrying won't help
		}
		if connected {
			failures = 0
		}
		failures++
		if failures > 10 {
			return "", fmt.Errorf("lost the output stream: %w", err)
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(time.Duration(failures) * streamRetryBase):
		}
	}
}

type streamHTTPError struct{ err error }

func (e *streamHTTPError) Error() string { return e.err.Error() }

func (s *session) streamOnce(ctx context.Context, hc *http.Client, project, id string, last *string, lp *logPrinter) (string, bool, error) {
	u := s.server + "/api/v1/projects/" + url.PathEscape(project) + "/executions/" + url.PathEscape(id) + "/output/stream"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", false, err
	}
	req.Header.Set("Authorization", "Bearer "+s.token)
	req.Header.Set("Accept", "text/event-stream")
	if *last != "" {
		req.Header.Set("Last-Event-ID", *last)
	}
	resp, err := hc.Do(req)
	if err != nil {
		return "", false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		return "", false, &streamHTTPError{apiError(resp.StatusCode, b)}
	}
	connected := true
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	var event, eventID string
	var data []string
	for sc.Scan() {
		line := sc.Text()
		switch {
		case line == "":
			payload := strings.Join(data, "\n")
			switch event {
			case "output":
				var c client.OutputChunk
				if json.Unmarshal([]byte(payload), &c) == nil {
					lp.print(c)
				}
				if eventID != "" {
					*last = eventID
				}
			case "status":
				// Intermediate statuses (queued, running) come too.
				if st := strings.TrimSpace(payload); finished(st) {
					return st, connected, nil
				}
			}
			event, eventID, data = "", "", nil
		case strings.HasPrefix(line, "event:"):
			event = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		case strings.HasPrefix(line, "id:"):
			eventID = strings.TrimSpace(strings.TrimPrefix(line, "id:"))
		case strings.HasPrefix(line, "data:"):
			data = append(data, strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
		}
	}
	if err := sc.Err(); err != nil {
		return "", connected, err
	}
	return "", connected, io.ErrUnexpectedEOF
}

func finished(status string) bool {
	switch client.ExecutionStatus(status) {
	case client.ExecutionStatusSucceeded, client.ExecutionStatusFailed, client.ExecutionStatusCanceled,
		client.ExecutionStatusTimedOut, client.ExecutionStatusLost:
		return true
	}
	return false
}
