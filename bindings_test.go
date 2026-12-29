package scenariotest

import (
	"context"
	"errors"
	"maps"
	"strings"
	"testing"
	"time"
)

func TestScopedCapturesAndForwardedArguments(t *testing.T) {
	const lib = `functions:
  inner:
    params: [source, label]
    steps:
      - read: $source
        tag: $label
        capture: item
    outputs: {result: $item}
  outer:
    params: [source, label]
    steps:
      - call: inner
        with: {source: $source, label: {arg: label}}
        id: child
    outputs: {result: $child.result, label: $label}`
	const doc = `steps:
  - read: initial
    capture: item
  - outer: {source: $item, label: $$escaped}
    id: first
  - outer: {source: $first.result, label: "prefix $item"}
    id: second
  - report: {a: $first.result, b: $second.result, c: $item, d: $first.label}`
	v := Vocabulary{
		"read":   {Observe: true, Fields: map[string]Field{"tag": {}}},
		"report": {Named: true, Fields: map[string]Field{"a": {}, "b": {}, "c": {}, "d": {}}},
	}
	d := &runtimeDriver{try: func(_ context.Context, s Step) (bool, string, error) {
		return true, map[string]string{"initial": "$unknown", "$unknown": "$$data", "$$data": "{use: item}"}[s.Target], nil
	}}
	if _, err := Run(t.Context(), d, v, []byte(doc), []byte(lib)); err != nil {
		t.Fatal(err)
	}
	if len(d.tries) != 4 {
		t.Fatalf("unexpected dispatches: %+v", d.tries)
	}
	for i, want := range []map[string]string{
		{"source": "$unknown", "label": "$escaped"},
		{"source": "$$data", "label": "prefix $item"},
	} {
		s := d.tries[i+1]
		if s.Target != want["source"] || s.Fields["tag"] != want["label"] ||
			len(s.Calls) != 2 || !maps.Equal(s.Calls[0].Args, want) || !maps.Equal(s.Calls[1].Args, want) {
			t.Fatalf("call %d: %+v", i, s)
		}
	}
	want := map[string]string{"a": "$$data", "b": "{use: item}", "c": "$unknown", "d": "$escaped"}
	if got := d.tries[3]; got.Target != "" || !maps.Equal(got.Fields, want) {
		t.Fatalf("report: %+v", got)
	}
}

func TestLegacyCaptureBoundary(t *testing.T) {
	const lib = `functions:
  load:
    params: [id]
    steps: [{read: {arg: id}, capture: saved}]
  wrapper:
    params: []
    steps: [{load: {id: old}}, {send: {use: saved}}]
  private:
    params: [key]
    steps: [{read: $key, capture: saved}, {send: $saved}]`
	v := Vocabulary{"read": {Observe: true}, "send": {}}
	const doc = `steps:
  - wrapper: {}
  - private: {key: one}
  - private: {key: two}
  - send: {use: saved}`
	d := &runtimeDriver{try: func(_ context.Context, s Step) (bool, string, error) { return true, s.Target, nil }}
	if _, err := Run(t.Context(), d, v, []byte(doc), []byte(lib)); err != nil {
		t.Fatal(err)
	}
	if len(d.tries) != 7 || d.tries[1].Target != "old" || d.tries[3].Target != "one" ||
		d.tries[5].Target != "two" || d.tries[6].Target != "old" {
		t.Fatalf("unexpected dispatches: %+v", d.tries)
	}
}

func TestBindingPreflight(t *testing.T) {
	const lib = `functions:
  lookup:
    params: []
    steps: [{fetch: key, id: inner, capture: hidden}]
    outputs: {public: $inner.value}`
	v := Vocabulary{
		"send":   {},
		"fetch":  {Observe: true, Outputs: []string{"value"}},
		"report": {Named: true, Fields: map[string]Field{"field": {Required: true}}},
	}
	for _, bad := range []string{
		`{send: $missing}`, `{send: $later.value}, {fetch: x, id: later}`,
		`{fetch: $self.value, id: self}`, `{fetch: x, id: a.b}`,
		`{lookup: {}, id: a}, {fetch: x, id: a}`, `{fetch: x, id: a}, {lookup: {}, id: a}`,
		`{lookup: {}, id: a}, {send: $a.inner.value}`, `{lookup: {}, id: a}, {send: $inner.value}`,
		`{lookup: {}, id: a}, {send: $a.hidden}`, `{lookup: {}, id: a}, {send: $hidden}`,
		`{lookup: {}, id: a}, {send: {use: hidden}}`, `{lookup: {}, id: a}, {send: $a.public+1}`,
		`{fetch: x, id: a}, {send: $a.other}`, `{send: $}`, `{report: target}`,
		`{report: {}}`, `{report: {}, field: x}`, `{report: {field: x, other: y}}`,
	} {
		t.Run(bad, func(t *testing.T) {
			d := &bindingDriver{}
			_, err := Run(t.Context(), d, v, []byte(`steps: [{send: first}, `+bad+`]`), []byte(lib))
			failureOf(t, err, InvalidDocument)
			if len(d.tries) != 0 || d.dumps != 0 || d.attempts != 0 {
				t.Fatalf("driver reached for %s", bad)
			}
		})
	}
	for _, body := range []string{
		`steps: [{fetch: x, id: a}], outputs: {out: $a.missing}`,
		`steps: [{lookup: {}, id: a}], outputs: {out: $a.inner}`,
		`steps: [{lookup: {}, id: a}, {lookup: {}, id: a}]`,
		`steps: [{send: $later}, {fetch: x, capture: later}]`,
		`steps: [{send: $caller}]`,
		`steps: [{send: x}], outputs: {a.b: x}`,
	} {
		unused := `unused: {params: [], ` + body + `}`
		if _, err := Compile(v, []byte(`send: x`), []byte(lib), []byte(unused)); err == nil {
			t.Errorf("invalid unused definition accepted: %s", body)
		}
	}
	for _, names := range [][]string{{""}, {"x", "x"}, {"a.b"}} {
		if _, err := Compile(Vocabulary{"fetch": {Outputs: names}}, []byte(`fetch: x`)); err == nil {
			t.Errorf("invalid output declaration accepted: %q", names)
		}
	}
}

type bindingDriver struct {
	runtimeDriver
	attempts int
	reply    func(int) (bool, string, map[string]string, error)
}

func (d *bindingDriver) Advance(time.Duration) {}

func (d *bindingDriver) TryOutputs(context.Context, Step) (bool, string, map[string]string, error) {
	d.attempts++
	if d.reply == nil {
		return false, "", nil, errors.New("unexpected TryOutputs")
	}
	return d.reply(d.attempts)
}

func TestFinalOutputsAndDynamicOperands(t *testing.T) {
	const doc = `functions:
  check:
    params: [start, end, delta, budget]
    steps:
      - difference: {from: $start, to: $end, equals: $delta}
      - read: $end
        ge: $delta
        within: $budget
steps:
  - fetch: total
    capture: total
    ge: 2
    id: result
  - check: {start: "0.01", end: $total, delta: $result.delta, budget: $result.wait}`
	v := Vocabulary{
		"fetch": {Observe: true, Outputs: []string{"delta", "wait"}},
		"read":  {Observe: true},
	}
	d := &bindingDriver{reply: func(n int) (bool, string, map[string]string, error) {
		switch n {
		case 1:
			return false, "10", map[string]string{"delta": "wrong"}, nil
		case 2:
			return true, "1", map[string]string{"delta": "wrong", "wait": "0s"}, nil
		}
		return true, "2.01", map[string]string{"delta": "2.00", "wait": "6s"}, nil
	}}
	d.try = func(context.Context, Step) (bool, string, error) { return true, "2", nil }
	limits := Limits{MaxWithin: 6 * time.Second}
	if _, err := limits.Run(t.Context(), d, v, []byte(doc)); err != nil {
		t.Fatal(err)
	}
	if d.attempts != 3 || len(d.tries) != 1 || d.tries[0].Target != "2.01" ||
		d.tries[0].Within != limits.MaxWithin || d.tries[0].Limit != "2.00" {
		t.Fatalf("output attempts: %d, ordinary attempts: %+v", d.attempts, d.tries)
	}
}

func TestDynamicValidationBeforeDispatch(t *testing.T) {
	for _, tc := range []struct{ value, step string }{
		{"0s", "observe: y, within: $x"}, {"101ms", "observe: y, within: $x"},
		{"soon", "observe: y, within: $x"}, {"1e3", "observe: y, gt: $x"},
		{strings.Repeat("9", 129), "observe: y, lt: $x"},
		{"bad", "click: y, role: $x"}, {"", "click: $x"},
	} {
		doc := `functions: {check: {params: [x], steps: [{` + tc.step + `}]}}
steps: [{observe: first, capture: input}, {check: {x: $input}}]`
		d := &runtimeDriver{try: func(context.Context, Step) (bool, string, error) { return true, tc.value, nil }}
		_, err := (Limits{MaxWithin: 100 * time.Millisecond}).Run(t.Context(), d, compileVocabulary(), []byte(doc))
		f := failureOf(t, err, InvalidStep)
		if f.Number != 2 || f.Attempts != 0 || len(d.tries) != 1 || len(f.Step.Calls) != 1 ||
			!maps.Equal(f.Step.Calls[0].Args, map[string]string{"x": tc.value}) {
			t.Fatalf("%+v: %+v, attempts %+v", tc, f, d.tries)
		}
	}
}

func TestOutputContractNoReplay(t *testing.T) {
	v := Vocabulary{"send": {}, "submit": {Outputs: []string{"id"}}}
	plain := &runtimeDriver{}
	_, err := Run(t.Context(), plain, v, []byte(`steps: [{send: x}, {submit: y}]`))
	failureOf(t, err, InvalidDocument)
	if len(plain.tries) != 0 || plain.dumps != 0 {
		t.Fatal("missing OutputDriver detected after dispatch")
	}
	for _, refusal := range []error{nil, errors.New("refused")} {
		d := &bindingDriver{reply: func(int) (bool, string, map[string]string, error) {
			return true, "", map[string]string{"other": "unexpected"}, refusal
		}}
		_, err := Run(t.Context(), d, v, []byte(`steps: [{submit: x, id: job}, {send: $job.id}]`))
		f := failureOf(t, err, DriverError)
		if f.Attempts != 1 || d.attempts != 1 || len(d.tries) != 0 ||
			(refusal == nil && !strings.Contains(err.Error(), `"id"`)) || (refusal != nil && !errors.Is(err, refusal)) {
			t.Fatalf("calls: %d, %+v, failure: %+v", d.attempts, d.tries, f)
		}
	}
}
