package scenariotest_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"code.internetisalie.net/scenariotest"
)

// The host supplies both the vocabulary and the library. A dotted verb and
// a dotted function are deliberately used together.
var jobs = scenariotest.Vocabulary{
	"job.submit": {},
	"job.latest": {Observe: true},
	"job.progress": {Observe: true, Fields: map[string]scenariotest.Field{
		"unit": {Required: true, Check: func(s string) error {
			if s != "bytes" {
				return fmt.Errorf("invalid unit %q", s)
			}
			return nil
		}},
	}},
	"job.close": {},
}

const library = `functions:
  batch.start:
    params: [name]
    steps:
      - job.submit: {arg: name}
      - job.latest: {arg: name}
        capture: id
`

const workflow = `functions:
  batch.process:
    params: [source]
    steps:
      - batch.start: {name: {arg: source}}
      - job.progress: {use: id}
        unit: bytes
        ge: 9007199254740993
      - job.close: {use: id}
steps:
  - batch.process: {source: "one: #2"}
  - inspect: true
`

type queue struct {
	updates                 chan string
	progress, closed        string
	submitted, calls, waits int
}

func (q *queue) Dump() string { return "closed: " + q.closed }

func (q *queue) Try(_ context.Context, s scenariotest.Step) (bool, string, error) {
	q.calls++
	switch s.Action {
	case "job.submit":
		q.submitted++
		return true, "", nil
	case "job.latest":
		return s.Target == "one: #2", "job: 73", nil
	case "job.progress":
		if s.Fields["unit"] == "bytes" && s.Target == "job: 73" {
			return q.progress != "", q.progress, nil
		}
	case "job.close":
		q.closed = s.Target
		return true, "", nil
	}
	return false, "", fmt.Errorf("unexpected step %+v", s)
}

func (q *queue) Wait(ctx context.Context) error {
	q.waits++
	select {
	case <-ctx.Done():
		return ctx.Err()
	case q.progress = <-q.updates:
		return nil
	}
}

func TestWorkflow(t *testing.T) {
	q := &queue{updates: make(chan string, 2)}
	q.updates <- "9007199254740992"
	q.updates <- "9007199254740993"
	out, err := scenariotest.Run(context.Background(), q, jobs, []byte(workflow), []byte(library))
	if err != nil || out != "closed: job: 73" || q.submitted != 1 || q.waits != 2 || q.calls != 6 {
		t.Fatalf("%v, output %q, driver %+v", err, out, q)
	}
}

func TestWorkflowPreflight(t *testing.T) {
	for _, suffix := range []string{
		"job.progress: id, unit: words",
		"job.submit: {use: missing}",
		"job.close: id, capture: other",
		"job.progress: id, unit: bytes, ge: .inf",
		"batch.start: {typo: name}",
		"job.latest: id, capture: id",
		"job.latest: id, capture: x, gt: 1, le: 3",
	} {
		t.Run(suffix, func(t *testing.T) {
			q := new(queue)
			doc := workflow + "  - {" + suffix + "}\n"
			_, err := scenariotest.Run(context.Background(), q, jobs, []byte(doc), []byte(library))
			if err == nil || q.calls != 0 {
				t.Fatalf("expected preflight refusal, got %v and %d calls", err, q.calls)
			}
		})
	}
}

func TestWorkflowDeadline(t *testing.T) {
	q := new(queue) // a silent subscription
	doc := strings.Replace(workflow, "unit: bytes", "unit: bytes\n        within: 20ms", 1)
	_, err := scenariotest.Run(context.Background(), q, jobs, []byte(doc), []byte(library))
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "job.progress") ||
		!strings.Contains(err.Error(), "batch.process") || q.closed != "" || q.submitted != 1 {
		t.Fatalf("deadline lost context or replayed a command: %v, driver %+v", err, q)
	}
}
