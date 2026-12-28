package scenariotest

import (
	"context"
	"time"
)

// Kind classifies a failure without exposing its message.
type Kind string

const (
	InvalidDocument Kind = "compile"
	InvalidStep     Kind = "resolve"
	DriverError     Kind = "driver"
	WaitError       Kind = "wait"
	InvalidValue    Kind = "observation"
	DifferenceError Kind = "difference"
	Timeout         Kind = "timeout"  // the step's own budget
	Canceled        Kind = "canceled" // caller cancellation
	Deadline        Kind = "deadline" // caller deadline
)

// Start identifies a run (Number zero) or an expanded step (one-based).
// Action is a host vocabulary key or a built-in verb, never a target.
type Start struct {
	Number  int
	Action  string
	Started time.Time
}

// Event is a completed interval. Times are UTC; Elapsed uses the monotonic
// clock. Advanced counts only simulated time. Attempts counts Try calls,
// including retries, summed over all steps for the run event.
type Event struct {
	Start
	Ended             time.Time
	Elapsed, Advanced time.Duration
	Attempts          int
	Kind              Kind // empty on success
}

// Trace starts a run or step and returns its child context and hooks.
// Hooks run synchronously and must preserve the parent
// deadline and cancellation. A shared hook must be safe for concurrent runs.
type Trace func(context.Context, Start) (context.Context, Hooks)

// Hooks receive each Try and one completion. Either function can be nil.
// Treat all values as read-only. Attempts are streamed, never buffered.
type Hooks struct {
	Attempt func(Attempt)
	Finish  func(Result)
}

// Attempt is one driver response. Ready reports driver readiness before
// the runner applies any comparison.
type Attempt struct {
	Number      int
	At          time.Time
	Advanced    time.Duration
	Ready       bool
	Observation *Observation
	Err         error
}

// OnFinish adapts a sink that only needs completed intervals.
func OnFinish(record func(Event)) Trace {
	return func(ctx context.Context, _ Start) (context.Context, Hooks) {
		return ctx, Hooks{Finish: func(r Result) { record(r.Event) }}
	}
}

type interval struct {
	Event
	begin time.Time
	hooks Hooks
}

func (tr Trace) start(ctx context.Context, number int, action string) (context.Context, *interval) {
	i := &interval{begin: time.Now()}
	i.Start = Start{Number: number, Action: action, Started: i.begin.UTC()}
	if tr != nil {
		ctx, i.hooks = tr(ctx, i.Start)
	}
	return ctx, i
}

func (i *interval) finish(kind Kind, result Result) Result {
	now := time.Now()
	i.Ended, i.Elapsed, i.Kind = now.UTC(), now.Sub(i.begin), kind
	result.Event = i.Event
	if i.hooks.Finish != nil {
		i.hooks.Finish(result)
	}
	return result
}

// Source locates a step mapping. Library zero is the scenario; libraries
// and lines are one-based. Line zero means no mapping was identified.
type Source struct {
	Library, Line int
}

// Observation records a sample, including an explicitly empty value.
type Observation struct {
	Value string
	At    time.Time
}

// Difference holds the original decimal strings used in To - From = Expected.
type Difference struct {
	From, To, Expected string
}

// Result contains full diagnostics. A run result carries its overall error;
// a step result also identifies the operation and its observed data.
type Result struct {
	Event
	Step        Step
	Last        *Observation
	Difference  *Difference
	Note, State string
	Output      string // inspect result
	Err         error
}

// Failure is a failed compilation or step. Unwrap preserves the cause.
type Failure Result

func (f *Failure) Error() string { return f.Err.Error() }
func (f *Failure) Unwrap() error { return f.Err }

// Annotator optionally supplies a short local diagnostic after a failed
// driver operation or assertion. It must return promptly even on cancellation.
type Annotator interface {
	FailureNote(Step) string
}
