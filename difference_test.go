package scenariotest

import (
	"context"
	"strings"
	"testing"
)

func TestDifference(t *testing.T) {
	const doc = `functions:
  verify:
    params: [start]
    steps:
      - difference: {from: {arg: start}, to: after, equals: {use: receipt}}
steps:
  - read: opening
    capture: before
  - read: credit
    capture: receipt
  - read: closing
    capture: after
  - verify: {start: before}
  - difference: {from: after, to: before, equals: -0.01}
`
	v := Vocabulary{"read": {Observe: true}}
	for _, tc := range []struct{ credit, failure string }{
		{"0.010", ""}, {"0.02", "want"}, {"1e-2", "bounded decimal"}, {"", "bounded decimal"},
	} {
		values := map[string]string{"opening": "9007199254740992.99", "closing": "9007199254740993", "credit": tc.credit}
		d := &runtimeDriver{try: func(_ context.Context, step Step) (bool, string, error) {
			return true, values[step.Target], nil
		}}
		_, err := Run(t.Context(), d, v, []byte(doc))
		if len(d.tries) != 3 {
			t.Fatalf("expected exactly three observations: %v", d.tries)
		}
		if tc.failure == "" {
			if err != nil {
				t.Fatal(err)
			}
		} else if err == nil || !strings.Contains(err.Error(), tc.failure) || !strings.Contains(err.Error(), "step 4 call verify body 1") {
			t.Fatalf("credit %q: %v", tc.credit, err)
		}
	}
}

func TestDifferencePreflight(t *testing.T) {
	v := Vocabulary{"read": {Observe: true}}
	for _, bad := range []string{
		"{from: x, to: future, equals: 0}",
		"{from: x, to: x, equals: {use: future}}",
		"{from: x, to: x, equals: .inf}",
		"{from: x, to: x, equals: 1, equals: 2}",
		"{from: x, to: x, equals: 0, typo: x}",
		"{from: x, to: x}",
		"{from: x, to: x, equals: 0}, within: 5s",
	} {
		d := &runtimeDriver{}
		doc := `steps: [{read: initial, capture: x}, {difference: ` + bad + `}, {read: last, capture: future}]`
		if _, err := Run(t.Context(), d, v, []byte(doc)); err == nil || len(d.tries) != 0 {
			t.Fatalf("invalid assertion reached driver: %s, %v", bad, err)
		}
	}
}
