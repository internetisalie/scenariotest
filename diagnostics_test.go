package scenariotest

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

type annotated struct{ *virtualRuntimeDriver }

var traceVocabulary = Vocabulary{"click": {}, "read": {Observe: true, Fields: map[string]Field{"tag": {}}}}

func (annotated) FailureNote(Step) string { return "fixture:note" }

func failureOf(t *testing.T, err error, kind Kind) *Failure {
	t.Helper()
	var f *Failure
	if !errors.As(err, &f) || f.Kind != kind {
		t.Fatalf("want %q failure, got %v", kind, err)
	}
	return f
}

func TestTraceObservation(t *testing.T) {
	lib := []byte(`functions:
  fixture.fn:
    params: []
    steps:
      - read: fixture:target
        tag: fixture:tag
        within: 20ms
        ge: 350
`)
	var events []Event
	r := Runner{Trace: OnFinish(func(e Event) { events = append(events, e) })}
	d := annotated{&virtualRuntimeDriver{runtimeDriver: &runtimeDriver{tree: "fixture:tree"}}}
	d.try = func(_ context.Context, s Step) (bool, string, error) {
		if s.Action == "click" {
			return true, "", nil
		}
		if len(d.tries) == 2 {
			return true, "200", nil
		}
		return false, "", nil
	}
	_, err := r.Run(t.Context(), d, traceVocabulary, []byte(`steps: [{click: fixture:label}, {fixture.fn: {}}]`), lib)
	f := failureOf(t, err, Timeout)
	if !errors.Is(err, context.DeadlineExceeded) || f.Step.Source != (Source{Library: 1, Line: 5}) ||
		f.Step.Origin != "step 2 call fixture.fn body 1" || f.Note != "fixture:note" || f.State != "fixture:tree" ||
		f.Last == nil || f.Last.Value != "200" || f.Last.At.Before(f.Started) || f.Last.At.After(f.Ended) || f.Last.At.Location() != time.UTC {
		t.Fatalf("local details: %#v", f)
	}
	if len(events) != 3 || events[0].Number != 1 || events[0].Kind != "" || events[0].Attempts != 1 ||
		events[1] != f.Event || f.Number != 2 || f.Action != "read" || f.Attempts != 3 || f.Advanced != 20*time.Millisecond ||
		events[2].Number != 0 || events[2].Kind != Timeout || events[2].Attempts != 4 || events[2].Advanced != 20*time.Millisecond {
		t.Fatalf("events: %+v", events)
	}
	for _, e := range events {
		if e.Started.IsZero() || e.Ended.Before(e.Started) || e.Elapsed < 0 ||
			e.Started.Location() != time.UTC || e.Ended.Location() != time.UTC {
			t.Fatalf("interval: %+v", e)
		}
	}
	raw, err := json.Marshal(events)
	if err != nil || strings.Contains(string(raw), "fixture") || strings.Contains(string(raw), `"200"`) {
		t.Fatalf("unexpected trace: %s %v", raw, err)
	}
}

func TestTraceCompileAndResolve(t *testing.T) {
	var events []Event
	r := Runner{Trace: OnFinish(func(e Event) { events = append(events, e) })}
	d := &runtimeDriver{}
	v := traceVocabulary
	lib := []byte("functions:\n  unused:\n    params: []\n    steps: [{bad: fixture}]")
	_, err := r.Run(t.Context(), d, v, []byte("click: x"), lib)
	f := failureOf(t, err, InvalidDocument)
	if len(events) != 1 || events[0] != f.Event || f.Number != 0 || f.Step.Source != (Source{1, 4}) ||
		!strings.Contains(err.Error(), `function "unused"`) || len(d.tries) != 0 || d.dumps != 0 {
		t.Fatalf("compile: %#v, %v", f, events)
	}
	events = nil
	_, err = r.Run(t.Context(), d, v, []byte("steps:\n  - {read: item, capture: id}\n  - click: {use: id}"))
	f = failureOf(t, err, InvalidStep)
	if f.Step.Source != (Source{0, 3}) || f.Attempts != 0 || len(d.tries) != 1 || len(events) != 3 || events[2].Kind != InvalidStep {
		t.Fatalf("resolve: %#v, %v", f, events)
	}
}

func TestTraceFailureKinds(t *testing.T) {
	boom := errors.New("driver refusal")
	for _, tc := range []struct {
		name   string
		ready  bool
		value  string
		tryErr error
		kind   Kind
		sample bool
	}{
		{"no observation", false, "", nil, WaitError, false},
		{"pending sample", false, "busy", nil, WaitError, true},
		{"empty observation", true, "", nil, InvalidValue, true},
		{"refused", false, "", boom, DriverError, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := &waitRuntimeDriver{runtimeDriver: &runtimeDriver{try: func(context.Context, Step) (bool, string, error) {
				return tc.ready, tc.value, tc.tryErr
			}}, wait: func(context.Context) error { return boom }}
			_, err := Run(t.Context(), d, traceVocabulary, []byte("read: target\nge: 10"))
			f := failureOf(t, err, tc.kind)
			if (f.Last != nil) != tc.sample || (f.Last != nil && f.Last.Value != tc.value) ||
				f.Attempts != 1 || errors.Is(err, boom) != (tc.kind != InvalidValue) {
				t.Fatalf("failure: %#v", f)
			}
		})
	}
}

func TestTraceCancellation(t *testing.T) {
	for _, kind := range []Kind{Canceled, Deadline} {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if kind == Deadline {
			ctx, cancel = context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
			cancel()
		}
		var events []Event
		r := Runner{Trace: OnFinish(func(e Event) { events = append(events, e) })}
		d := &runtimeDriver{}
		_, err := r.Run(ctx, d, traceVocabulary, []byte("read: count"))
		f := failureOf(t, err, kind)
		if !errors.Is(err, ctx.Err()) || len(events) != 2 || events[0] != f.Event || events[1].Kind != kind ||
			len(d.tries) != 0 || d.dumps != 0 {
			t.Fatalf("%s: %#v, %v", kind, f, events)
		}
	}
}

func TestTraceBuiltins(t *testing.T) {
	var events []Event
	r := Runner{Trace: OnFinish(func(e Event) { events = append(events, e) })}
	d := &runtimeDriver{tree: "screen", try: func(_ context.Context, s Step) (bool, string, error) {
		return true, s.Target, nil
	}}
	doc := []byte(`steps:
  - inspect: true
  - {read: "0.10", capture: before}
  - {read: "0.29", capture: after}
  - {read: "0.20", capture: paid}
  - difference: {from: before, to: after, equals: {use: paid}}`)
	_, err := r.Run(t.Context(), d, traceVocabulary, doc)
	f := failureOf(t, err, DifferenceError)
	if f.Difference == nil || *f.Difference != (Difference{"0.10", "0.29", "0.20"}) ||
		f.Step.Source.Line != 6 || len(events) != 6 || events[0].Action != "inspect" ||
		events[0].Attempts != 0 || events[4].Attempts != 0 || events[5].Attempts != 3 {
		t.Fatalf("%#v, %+v", f, events)
	}
}
