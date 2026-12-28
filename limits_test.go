package scenariotest

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestHostLimits(t *testing.T) {
	limits := Limits{DefaultWithin: 8 * time.Second, MaxWithin: 30 * time.Second}
	v := Vocabulary{"read": {Observe: true}}
	lib := []byte(`functions:
  wait:
    params: [budget]
    steps:
      - read: initial
      - read: final
        within: {arg: budget}
`)
	doc := []byte(`wait: {budget: 30s}`)
	d := &runtimeDriver{}
	if _, err := limits.Run(t.Context(), d, v, doc, lib); err != nil {
		t.Fatal(err)
	}
	if len(d.tries) != 2 || d.tries[0].Within != limits.DefaultWithin || d.tries[1].Within != limits.MaxWithin {
		t.Fatalf("driver received %+v", d.tries)
	}
	if _, err := Compile(v, doc, lib); err == nil {
		t.Fatal("host limits changed the package defaults")
	}
	for _, test := range []struct {
		limits Limits
		doc    string
	}{
		{limits, `steps: [{read: first}, {wait: {budget: 30.001s}}]`},
		{limits, `{functions: {unused: {params: [], steps: [{read: item, within: 31s}]}}, steps: [{read: first}]}`},
		{Limits{DefaultWithin: -1}, "read: item"},
		{Limits{MaxWithin: -1}, "read: item"},
		{Limits{DefaultWithin: time.Minute}, "read: item"},
	} {
		if _, err := test.limits.Run(t.Context(), d, v, []byte(test.doc), lib); err == nil || len(d.tries) != 2 {
			t.Fatalf("expected preflight failure for %+v: %v", test, err)
		}
	}
}

func TestHostLimitsBoundBothClocks(t *testing.T) {
	v := Vocabulary{"read": {Observe: true}}
	limits := Limits{MaxWithin: 30 * time.Second}
	d := &virtualRuntimeDriver{runtimeDriver: &runtimeDriver{try: func(context.Context, Step) (bool, string, error) {
		return false, "", nil
	}}}
	_, err := limits.Run(t.Context(), d, v, []byte("read: item\nwithin: 30s"))
	var elapsed time.Duration
	for _, dt := range d.advances {
		elapsed += dt
	}
	if !errors.Is(err, context.DeadlineExceeded) || elapsed != limits.MaxWithin {
		t.Fatalf("virtual time %s, error %v", elapsed, err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	want, _ := ctx.Deadline()
	r := &runtimeDriver{try: func(ctx context.Context, _ Step) (bool, string, error) {
		if deadline, ok := ctx.Deadline(); !ok || !deadline.Equal(want) {
			t.Fatalf("lost parent deadline: %s, want %s", deadline, want)
		}
		return true, "", nil
	}}
	if _, err := limits.Run(ctx, r, v, []byte("read: item\nwithin: 30s")); err != nil {
		t.Fatal(err)
	}
	tiny := Limits{MaxWithin: time.Millisecond}
	steps, err := tiny.Compile(v, []byte("read: item"))
	if err != nil || steps[0].Within != tiny.MaxWithin {
		t.Fatalf("default exceeded cap: %v, %v", steps, err)
	}
}
