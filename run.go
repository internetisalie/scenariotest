package scenariotest

import (
	"context"
	"fmt"
	"time"
)

// Limits controls per-step timeouts. A zero DefaultWithin means one second,
// capped at MaxWithin. A zero MaxWithin means five seconds. Neither setting
// extends the caller's context deadline.
type Limits struct {
	DefaultWithin time.Duration
	MaxWithin     time.Duration
}

// Run validates a whole document before issuing the first observation or
// action. Libraries are optional YAML documents provided by the host; the
// scenario cannot reach out to the filesystem. Each run has fresh captures.
func Run(ctx context.Context, d Driver, v Vocabulary, document []byte, libraries ...[]byte) (string, error) {
	return Limits{}.Run(ctx, d, v, document, libraries...)
}

// Run executes a document under these limits, including all library calls.
func (l Limits) Run(ctx context.Context, d Driver, v Vocabulary, document []byte, libraries ...[]byte) (string, error) {
	return Runner{Limits: l}.Run(ctx, d, v, document, libraries...)
}

// Runner configures a run. Its zero value behaves like the package Run.
type Runner struct {
	Limits Limits
	Trace  Trace
}

// Run traces compilation and execution as one interval containing child
// steps. A rejected document has no step intervals. Failures are *Failure.
func (r Runner) Run(ctx context.Context, d Driver, v Vocabulary, document []byte, libraries ...[]byte) (string, error) {
	ctx, run := r.Trace.start(ctx, 0, "")
	steps, err := r.Limits.Compile(v, document, libraries...)
	if _, ok := d.(OutputDriver); err == nil && !ok {
		for _, step := range steps {
			if len(v[step.Action].Outputs) != 0 {
				err = &Failure{Step: step, Err: fmt.Errorf("scenariotest: action %q requires an OutputDriver", step.Action)}
				break
			}
		}
	}
	if err != nil {
		f := err.(*Failure)
		f.Event = run.finish(InvalidDocument, Result(*f)).Event
		return "", err
	}
	return r.execute(ctx, d, v, steps, run)
}
