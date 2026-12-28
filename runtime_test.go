package scenariotest

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

// Exercise already compiled steps, including malformed inputs.
func execute(ctx context.Context, d Driver, v Vocabulary, steps []Step) (string, error) {
	ctx, run := Trace(nil).start(ctx, 0, "")
	return Runner{}.execute(ctx, d, v, steps, run)
}

type runtimeDriver struct {
	tries    []Step
	contexts []context.Context
	dumps    int
	tree     string
	try      func(context.Context, Step) (bool, string, error)
}

func (d *runtimeDriver) Try(ctx context.Context, step Step) (bool, string, error) {
	d.tries = append(d.tries, step)
	d.contexts = append(d.contexts, ctx)
	if d.try != nil {
		return d.try(ctx, step)
	}
	return true, "", nil
}

func (d *runtimeDriver) Dump() string {
	d.dumps++
	return d.tree
}

type virtualRuntimeDriver struct {
	*runtimeDriver
	advances []time.Duration
}

func (d *virtualRuntimeDriver) Advance(delta time.Duration) {
	d.advances = append(d.advances, delta)
}

type waitRuntimeDriver struct {
	*runtimeDriver
	waits int
	wait  func(context.Context) error
}

func (d *waitRuntimeDriver) Wait(ctx context.Context) error {
	d.waits++
	if d.wait != nil {
		return d.wait(ctx)
	}
	<-ctx.Done()
	return ctx.Err()
}

func runtimeVocabulary() Vocabulary {
	return Vocabulary{
		"click":   {Fields: map[string]Field{"role": {}}},
		"type":    {Fields: map[string]Field{"role": {}, "text": {}}},
		"read":    {Observe: true, Fields: map[string]Field{"tag": {}}},
		"use":     {Fields: map[string]Field{"tag": {AllowEmpty: true}}},
		"measure": {Observe: true},
	}
}

func TestExecuteVirtualDeadlineIncrementsAndRetryAtDeadline(t *testing.T) {
	base := &runtimeDriver{tree: "screen\n  button \"Apply\""}
	base.try = func(context.Context, Step) (bool, string, error) { return false, "", nil }
	d := &virtualRuntimeDriver{runtimeDriver: base}
	steps := []Step{{Action: "click", Target: "Apply", Within: 20 * time.Millisecond}}
	output, err := execute(context.Background(), d, runtimeVocabulary(), steps)
	if output != "" {
		t.Fatalf("output = %q", output)
	}
	if err == nil {
		t.Fatal("execute succeeded, want timeout")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error does not wrap deadline: %v", err)
	}
	for _, want := range []string{"step 1", `click "Apply"`, "timed out", "screen"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error %q lacks %q", err, want)
		}
	}
	if want := []time.Duration{16 * time.Millisecond, 4 * time.Millisecond}; !reflect.DeepEqual(d.advances, want) {
		t.Fatalf("advances = %v, want %v", d.advances, want)
	}
	if len(base.tries) != 3 {
		t.Fatalf("tried %d times, want 3", len(base.tries))
	}
}

func TestExecuteVirtualStopsOnSuccess(t *testing.T) {
	base := &runtimeDriver{tree: "tree"}
	calls := 0
	base.try = func(context.Context, Step) (bool, string, error) {
		calls++
		if calls == 1 {
			return false, "", nil
		}
		return true, "7", nil
	}
	d := &virtualRuntimeDriver{runtimeDriver: base}
	steps := []Step{{Action: "measure", Target: "Count", Within: 100 * time.Millisecond}}
	if _, err := execute(context.Background(), d, runtimeVocabulary(), steps); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if calls != 2 || !reflect.DeepEqual(d.advances, []time.Duration{16 * time.Millisecond}) {
		t.Fatalf("calls = %d, advances = %v", calls, d.advances)
	}
}

func TestExecuteRealWaiterSubscription(t *testing.T) {
	updated := make(chan struct{})
	base := &runtimeDriver{tree: "tree"}
	calls := 0
	base.try = func(context.Context, Step) (bool, string, error) {
		calls++
		if calls == 1 {
			return false, "", nil
		}
		return true, "ok", nil
	}
	d := &waitRuntimeDriver{runtimeDriver: base}
	d.wait = func(ctx context.Context) error {
		select {
		case <-updated:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	go func() {
		time.Sleep(5 * time.Millisecond)
		close(updated)
	}()
	steps := []Step{{Action: "read", Target: "status", Fields: map[string]string{"tag": "current"}, Within: 300 * time.Millisecond}}
	if _, err := execute(context.Background(), d, runtimeVocabulary(), steps); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if calls != 2 || d.waits != 1 {
		t.Fatalf("calls = %d, waits = %d", calls, d.waits)
	}
}

func TestExecuteRealWaiterDeadlineContextAndNoRetry(t *testing.T) {
	base := &runtimeDriver{tree: "tree"}
	base.try = func(ctx context.Context, step Step) (bool, string, error) {
		if _, ok := ctx.Deadline(); !ok {
			t.Error("Try context has no deadline")
		}
		return false, "", nil
	}
	d := &waitRuntimeDriver{runtimeDriver: base}
	steps := []Step{{
		Action: "click",
		Target: "Foo",
		Fields: map[string]string{"role": "button"},
		Origin: "step 2 call openSession body 1",
		Within: 25 * time.Millisecond,
	}}
	_, err := execute(context.Background(), d, runtimeVocabulary(), steps)
	if err == nil {
		t.Fatal("execute succeeded, want timeout")
	}
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("error = %v", err)
	}
	for _, want := range []string{"step 1", "step 2 call openSession body 1", `click "Foo"`, `role "button"`, "tree"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error %q lacks %q", err, want)
		}
	}
	if len(base.tries) != 1 || d.waits != 1 {
		t.Fatalf("tries = %d, waits = %d", len(base.tries), d.waits)
	}
}

func TestExecuteRealTimerFallbackRetries(t *testing.T) {
	base := &runtimeDriver{tree: "tree"}
	calls := 0
	base.try = func(context.Context, Step) (bool, string, error) {
		calls++
		if calls == 1 {
			return false, "", nil
		}
		return true, "", nil
	}
	steps := []Step{{Action: "click", Target: "Apply", Within: 200 * time.Millisecond}}
	if _, err := execute(context.Background(), base, runtimeVocabulary(), steps); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if calls != 2 {
		t.Fatalf("calls = %d, want 2", calls)
	}
}

func TestExecuteRealTimerFallbackDeadline(t *testing.T) {
	base := &runtimeDriver{tree: "tree"}
	base.try = func(ctx context.Context, step Step) (bool, string, error) {
		if _, ok := ctx.Deadline(); !ok {
			t.Error("Try context has no deadline")
		}
		return false, "", nil
	}
	steps := []Step{{Action: "click", Target: "Apply", Within: 15 * time.Millisecond}}
	start := time.Now()
	_, err := execute(context.Background(), base, runtimeVocabulary(), steps)
	if err == nil || !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("error = %v", err)
	}
	if elapsed := time.Since(start); elapsed < 5*time.Millisecond {
		t.Fatalf("timed out too early: %s", elapsed)
	}
}

func TestExecuteCancellationStopsWithoutRetry(t *testing.T) {
	t.Run("before start", func(t *testing.T) {
		base := &runtimeDriver{tree: "tree"}
		d := &virtualRuntimeDriver{runtimeDriver: base}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := execute(ctx, d, runtimeVocabulary(), []Step{{Action: "click", Target: "Apply", Within: time.Second}})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("error = %v", err)
		}
		if len(base.tries) != 0 || len(d.advances) != 0 {
			t.Fatalf("tries = %d, advances = %v", len(base.tries), d.advances)
		}
	})
	t.Run("during virtual try", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		base := &runtimeDriver{tree: "tree"}
		base.try = func(context.Context, Step) (bool, string, error) {
			cancel()
			return false, "", nil
		}
		d := &virtualRuntimeDriver{runtimeDriver: base}
		_, err := execute(ctx, d, runtimeVocabulary(), []Step{{Action: "click", Target: "Apply", Within: time.Second}})
		if !errors.Is(err, context.Canceled) || strings.Contains(err.Error(), "timed out") {
			t.Fatalf("error = %v", err)
		}
		if len(base.tries) != 1 || len(d.advances) != 0 {
			t.Fatalf("tries = %d, advances = %v", len(base.tries), d.advances)
		}
	})
	t.Run("during real wait", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		base := &runtimeDriver{tree: "tree"}
		base.try = func(context.Context, Step) (bool, string, error) { return false, "", nil }
		d := &waitRuntimeDriver{runtimeDriver: base}
		go func() {
			time.Sleep(5 * time.Millisecond)
			cancel()
		}()
		_, err := execute(ctx, d, runtimeVocabulary(), []Step{{Action: "click", Target: "Apply", Within: time.Second}})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("error = %v", err)
		}
		if len(base.tries) != 1 || d.waits != 1 {
			t.Fatalf("tries = %d, waits = %d", len(base.tries), d.waits)
		}
	})
}

func TestExecuteRefusalWrapsErrorAndDoesNotRetry(t *testing.T) {
	boom := errors.New("ambiguous label")
	base := &runtimeDriver{tree: "TREE"}
	base.try = func(context.Context, Step) (bool, string, error) { return false, "", boom }
	steps := []Step{{
		Action: "click",
		Target: "Broken",
		Fields: map[string]string{"role": "button"},
		Origin: "step 2 call openSession body 1",
		Within: time.Second,
	}}
	_, err := execute(context.Background(), base, runtimeVocabulary(), steps)
	if !errors.Is(err, boom) {
		t.Fatalf("error does not wrap refusal: %v", err)
	}
	for _, want := range []string{"step 1", "step 2 call openSession body 1", `click "Broken"`, `role "button"`, "TREE"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error %q lacks %q", err, want)
		}
	}
	if len(base.tries) != 1 {
		t.Fatalf("tries = %d, want 1", len(base.tries))
	}
}

func TestExecuteSuccessfulActionRunsOnce(t *testing.T) {
	base := &runtimeDriver{tree: "tree"}
	steps := []Step{{Action: "click", Target: "Apply", Within: time.Second}}
	if _, err := execute(context.Background(), base, runtimeVocabulary(), steps); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if len(base.tries) != 1 {
		t.Fatalf("tries = %d, want 1", len(base.tries))
	}
}

func TestFailureExcerptAndFullInspect(t *testing.T) {
	base := &runtimeDriver{tree: strings.Repeat("line\n", 2000) + "last line"}
	excerpt := excerpt(base)
	if len(excerpt) > 4200 || !strings.Contains(excerpt, "inspect") {
		t.Fatal("expected a bounded error with a hint for retrieving the full dump")
	}
	out, err := execute(context.Background(), base, nil, []Step{{Action: "inspect"}})
	if err != nil || out != base.tree {
		t.Fatalf("inspect lost output: %v", err)
	}
}

func TestExecuteInspectOutputJoinedWithNewlines(t *testing.T) {
	base := &runtimeDriver{tree: "root\n  child"}
	steps := []Step{
		{Action: "inspect"},
		{Action: "click", Target: "Apply", Within: time.Second},
		{Action: "inspect"},
	}
	output, err := execute(context.Background(), base, runtimeVocabulary(), steps)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if output != "root\n  child\nroot\n  child" {
		t.Fatalf("output = %q", output)
	}
	if len(base.tries) != 1 || base.tries[0].Action != "click" {
		t.Fatalf("tries = %#v", base.tries)
	}
}

func TestExecuteCapturesRefsAndDoesNotMutateSteps(t *testing.T) {
	v := Vocabulary{
		"read": {Observe: true, Fields: map[string]Field{"tag": {}}},
		"use":  {Fields: map[string]Field{"tag": {AllowEmpty: true}}},
	}
	steps := []Step{
		{Action: "read", Target: "row-empty", Fields: map[string]string{"tag": "a"}, Within: time.Second, Capture: "empty"},
		{Action: "read", Target: "row-name", Fields: map[string]string{"tag": "b"}, Within: time.Second, Capture: "name"},
		{
			Action: "use",
			Target: "before",
			Fields: map[string]string{"tag": "before"},
			Refs:   map[string]string{"use": "name", "tag": "empty"},
			Within: time.Second,
		},
	}
	original := []Step{
		{Action: "read", Target: "row-empty", Fields: map[string]string{"tag": "a"}, Within: time.Second, Capture: "empty"},
		{Action: "read", Target: "row-name", Fields: map[string]string{"tag": "b"}, Within: time.Second, Capture: "name"},
		{
			Action: "use",
			Target: "before",
			Fields: map[string]string{"tag": "before"},
			Refs:   map[string]string{"use": "name", "tag": "empty"},
			Within: time.Second,
		},
	}
	for run := 0; run < 2; run++ {
		base := &runtimeDriver{tree: "tree"}
		base.try = func(ctx context.Context, step Step) (bool, string, error) {
			switch step.Target {
			case "row-empty":
				return true, "", nil
			case "row-name":
				return true, "Foo", nil
			default:
				return true, "", nil
			}
		}
		if _, err := execute(context.Background(), base, v, steps); err != nil {
			t.Fatalf("run %d: execute: %v", run, err)
		}
		if len(base.tries) != 3 {
			t.Fatalf("run %d: tries = %d", run, len(base.tries))
		}
		used := base.tries[2]
		if used.Target != "Foo" || used.Fields["tag"] != "" {
			t.Fatalf("run %d: resolved step = %#v", run, used)
		}
	}
	if !reflect.DeepEqual(steps, original) {
		t.Fatalf("steps mutated: %#v", steps)
	}
}

func TestExecuteCaptureIgnoresNotReadyValue(t *testing.T) {
	v := Vocabulary{
		"read": {Observe: true},
		"use":  {Fields: map[string]Field{"tag": {AllowEmpty: true}}},
	}
	base := &runtimeDriver{tree: "tree"}
	calls := 0
	base.try = func(ctx context.Context, step Step) (bool, string, error) {
		if step.Action == "use" {
			return true, "", nil
		}
		calls++
		if calls == 1 {
			return false, "wrong", nil
		}
		return true, "good", nil
	}
	steps := []Step{
		{Action: "read", Target: "row", Within: 10 * time.Millisecond, Capture: "value"},
		{Action: "use", Target: "target", Refs: map[string]string{"tag": "value"}, Within: time.Second},
	}
	if _, err := execute(context.Background(), base, v, steps); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if len(base.tries) != 3 || base.tries[2].Fields["tag"] != "good" {
		t.Fatalf("tries = %#v", base.tries)
	}
}

func TestExecuteRefsValidation(t *testing.T) {
	t.Run("missing capture", func(t *testing.T) {
		v := Vocabulary{"use": {Fields: map[string]Field{"tag": {AllowEmpty: true}}}}
		base := &runtimeDriver{tree: "tree"}
		steps := []Step{{Action: "use", Target: "x", Refs: map[string]string{"tag": "missing"}, Within: time.Second}}
		_, err := execute(context.Background(), base, v, steps)
		if err == nil || !strings.Contains(err.Error(), "capture") {
			t.Fatalf("error = %v", err)
		}
		if len(base.tries) != 0 || base.dumps != 0 {
			t.Fatalf("driver touched: tries=%d dumps=%d", len(base.tries), base.dumps)
		}
	})
	t.Run("empty resolved field rejected", func(t *testing.T) {
		v := Vocabulary{
			"read":   {Observe: true},
			"strict": {Fields: map[string]Field{"tag": {}}},
		}
		base := &runtimeDriver{tree: "tree"}
		base.try = func(ctx context.Context, step Step) (bool, string, error) {
			if step.Action == "strict" {
				t.Fatal("strict action called with invalid resolved field")
			}
			return true, "", nil
		}
		steps := []Step{
			{Action: "read", Target: "row", Within: time.Second, Capture: "empty"},
			{Action: "strict", Target: "x", Fields: map[string]string{"tag": "x"}, Refs: map[string]string{"tag": "empty"}, Within: time.Second},
		}
		_, err := execute(context.Background(), base, v, steps)
		if err == nil || !strings.Contains(err.Error(), "nonempty") {
			t.Fatalf("error = %v", err)
		}
		if len(base.tries) != 1 {
			t.Fatalf("tries = %d, want 1", len(base.tries))
		}
	})
	t.Run("empty resolved target rejected", func(t *testing.T) {
		v := Vocabulary{
			"read":  {Observe: true},
			"click": {},
		}
		base := &runtimeDriver{tree: "tree"}
		base.try = func(ctx context.Context, step Step) (bool, string, error) {
			if step.Action == "click" {
				t.Fatal("click called with empty target")
			}
			return true, "", nil
		}
		steps := []Step{
			{Action: "read", Target: "row", Within: time.Second, Capture: "empty"},
			{Action: "click", Target: "Keep", Refs: map[string]string{"click": "empty"}, Within: time.Second},
		}
		_, err := execute(context.Background(), base, v, steps)
		if err == nil || !strings.Contains(err.Error(), "target") {
			t.Fatalf("error = %v", err)
		}
		if len(base.tries) != 1 {
			t.Fatalf("tries = %d, want 1", len(base.tries))
		}
	})
	t.Run("field check wraps error", func(t *testing.T) {
		boom := errors.New("bad value")
		v := Vocabulary{
			"read": {Observe: true},
			"use": {Fields: map[string]Field{"tag": {Check: func(value string) error {
				if value != "ok" {
					return boom
				}
				return nil
			}}}},
		}
		base := &runtimeDriver{tree: "tree"}
		base.try = func(ctx context.Context, step Step) (bool, string, error) {
			if step.Action == "use" {
				t.Fatal("use called with invalid field")
			}
			return true, "bad", nil
		}
		steps := []Step{
			{Action: "read", Target: "row", Within: time.Second, Capture: "value"},
			{Action: "use", Target: "x", Refs: map[string]string{"tag": "value"}, Within: time.Second},
		}
		_, err := execute(context.Background(), base, v, steps)
		if !errors.Is(err, boom) {
			t.Fatalf("error does not wrap field error: %v", err)
		}
		if len(base.tries) != 1 {
			t.Fatalf("tries = %d, want 1", len(base.tries))
		}
	})
	t.Run("whitespace target rejected before driver", func(t *testing.T) {
		base := &runtimeDriver{tree: "tree"}
		steps := []Step{{Action: "click", Target: "   ", Within: time.Second}}
		_, err := execute(context.Background(), base, runtimeVocabulary(), steps)
		if err == nil || !strings.Contains(err.Error(), "target") {
			t.Fatalf("error = %v", err)
		}
		if len(base.tries) != 0 || base.dumps != 0 {
			t.Fatalf("driver touched: tries=%d dumps=%d", len(base.tries), base.dumps)
		}
	})
	t.Run("unknown action", func(t *testing.T) {
		base := &runtimeDriver{tree: "tree"}
		steps := []Step{{Action: "bogus", Target: "x", Within: time.Second}}
		if _, err := execute(context.Background(), base, runtimeVocabulary(), steps); err == nil {
			t.Fatal("execute succeeded, want error")
		}
		if len(base.tries) != 0 || base.dumps != 0 {
			t.Fatalf("driver touched: tries=%d dumps=%d", len(base.tries), base.dumps)
		}
	})
	t.Run("unknown field", func(t *testing.T) {
		base := &runtimeDriver{tree: "tree"}
		steps := []Step{{Action: "click", Target: "x", Fields: map[string]string{"bogus": "y"}, Within: time.Second}}
		if _, err := execute(context.Background(), base, runtimeVocabulary(), steps); err == nil {
			t.Fatal("execute succeeded, want error")
		}
		if len(base.tries) != 0 || base.dumps != 0 {
			t.Fatalf("driver touched: tries=%d dumps=%d", len(base.tries), base.dumps)
		}
	})
	t.Run("missing required field", func(t *testing.T) {
		v := Vocabulary{"required": {Fields: map[string]Field{"tag": {Required: true, AllowEmpty: true}}}}
		base := &runtimeDriver{tree: "tree"}
		steps := []Step{{Action: "required", Target: "x", Within: time.Second}}
		if _, err := execute(context.Background(), base, v, steps); err == nil {
			t.Fatal("execute succeeded, want error")
		}
		if len(base.tries) != 0 || base.dumps != 0 {
			t.Fatalf("driver touched: tries=%d dumps=%d", len(base.tries), base.dumps)
		}
	})
	t.Run("capture and comparison require observation", func(t *testing.T) {
		cases := []Step{
			{Action: "click", Target: "x", Capture: "v", Within: time.Second},
			{Action: "click", Target: "x", Compare: "gt", Limit: "1", Within: time.Second},
		}
		for _, step := range cases {
			base := &runtimeDriver{tree: "tree"}
			if _, err := execute(context.Background(), base, runtimeVocabulary(), []Step{step}); err == nil {
				t.Fatalf("step %#v succeeded, want error", step)
			}
			if len(base.tries) != 0 || base.dumps != 0 {
				t.Fatalf("driver touched: tries=%d dumps=%d", len(base.tries), base.dumps)
			}
		}
	})
}

func TestExecuteExactDecimalComparisons(t *testing.T) {
	cases := []struct {
		name          string
		op, got, want string
	}{
		{"gt float boundary", "gt", "0.30000000000000001", "0.3"},
		{"gt long decimal", "gt", "1.0000000000000000000000000000001", "1"},
		{"ge trailing zeros", "ge", "1.000", "1"},
		{"lt negative", "lt", "-1.5", "-1.4"},
		{"le equal negative", "le", "-1.500", "-1.5"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			base := &runtimeDriver{tree: "tree"}
			base.try = func(context.Context, Step) (bool, string, error) { return true, tc.got, nil }
			steps := []Step{{
				Action:  "measure",
				Target:  "value",
				Compare: tc.op,
				Limit:   tc.want,
				Within:  time.Second,
			}}
			if _, err := execute(context.Background(), base, runtimeVocabulary(), steps); err != nil {
				t.Fatalf("execute: %v", err)
			}
			if len(base.tries) != 1 {
				t.Fatalf("tries = %d, want 1", len(base.tries))
			}
		})
	}
}

func TestExecuteCompareRetriesAndCapturesMatch(t *testing.T) {
	v := Vocabulary{
		"measure": {Observe: true},
		"use":     {Fields: map[string]Field{"tag": {AllowEmpty: true}}},
	}
	base := &runtimeDriver{tree: "tree"}
	values := []string{"9.99", "10", "10.0001"}
	index := 0
	base.try = func(ctx context.Context, step Step) (bool, string, error) {
		if step.Action == "use" {
			return true, "", nil
		}
		value := values[index]
		index++
		return true, value, nil
	}
	d := &virtualRuntimeDriver{runtimeDriver: base}
	steps := []Step{
		{Action: "measure", Target: "count", Compare: "gt", Limit: "10.0", Within: 32 * time.Millisecond, Capture: "value"},
		{Action: "use", Target: "target", Refs: map[string]string{"tag": "value"}, Within: time.Second},
	}
	if _, err := execute(context.Background(), d, v, steps); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if want := []time.Duration{16 * time.Millisecond, 16 * time.Millisecond}; !reflect.DeepEqual(d.advances, want) {
		t.Fatalf("advances = %v, want %v", d.advances, want)
	}
	if len(base.tries) != 4 || base.tries[3].Fields["tag"] != "10.0001" {
		t.Fatalf("tries = %#v", base.tries)
	}
}

func TestExecuteCompareMismatchTimeoutDiagnostic(t *testing.T) {
	base := &runtimeDriver{tree: "TREE"}
	base.try = func(context.Context, Step) (bool, string, error) { return true, "2", nil }
	d := &virtualRuntimeDriver{runtimeDriver: base}
	steps := []Step{{Action: "measure", Target: "count", Compare: "ge", Limit: "5", Within: 16 * time.Millisecond}}
	_, err := execute(context.Background(), d, runtimeVocabulary(), steps)
	if err == nil {
		t.Fatal("execute succeeded, want timeout")
	}
	for _, want := range []string{"timed out", `got "2"`, "want ge \"5\"", "TREE"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error %q lacks %q", err, want)
		}
	}
	if len(base.tries) != 2 || !reflect.DeepEqual(d.advances, []time.Duration{16 * time.Millisecond}) {
		t.Fatalf("tries = %d, advances = %v", len(base.tries), d.advances)
	}
}

func TestExecuteCompareInvalidDecimal(t *testing.T) {
	t.Run("observed", func(t *testing.T) {
		base := &runtimeDriver{tree: "TREE"}
		base.try = func(context.Context, Step) (bool, string, error) { return true, "not-a-number", nil }
		steps := []Step{{Action: "measure", Target: "count", Compare: "gt", Limit: "1", Within: time.Second}}
		_, err := execute(context.Background(), base, runtimeVocabulary(), steps)
		if err == nil {
			t.Fatal("execute succeeded, want error")
		}
		for _, want := range []string{"bounded decimal", `got "not-a-number"`, "want gt \"1\"", "TREE"} {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("error %q lacks %q", err, want)
			}
		}
		if len(base.tries) != 1 {
			t.Fatalf("tries = %d, want 1", len(base.tries))
		}
	})
	t.Run("observed too long", func(t *testing.T) {
		base := &runtimeDriver{tree: "TREE"}
		base.try = func(context.Context, Step) (bool, string, error) {
			return true, strings.Repeat("9", 129), nil
		}
		steps := []Step{{Action: "measure", Target: "count", Compare: "gt", Limit: "1", Within: time.Second}}
		_, err := execute(context.Background(), base, runtimeVocabulary(), steps)
		if err == nil || !strings.Contains(err.Error(), "bounded decimal") {
			t.Fatalf("error = %v", err)
		}
		if len(base.tries) != 1 {
			t.Fatalf("tries = %d, want 1", len(base.tries))
		}
	})
	t.Run("limit and compare validated before driver", func(t *testing.T) {
		cases := []Step{
			{Action: "measure", Target: "count", Compare: "gt", Limit: "1e3", Within: time.Second},
			{Action: "measure", Target: "count", Compare: "eq", Limit: "1", Within: time.Second},
		}
		for _, step := range cases {
			base := &runtimeDriver{tree: "TREE"}
			if _, err := execute(context.Background(), base, runtimeVocabulary(), []Step{step}); err == nil {
				t.Fatalf("step %#v succeeded, want error", step)
			}
			if len(base.tries) != 0 || base.dumps != 0 {
				t.Fatalf("driver touched: tries=%d dumps=%d", len(base.tries), base.dumps)
			}
		}
	})
}
