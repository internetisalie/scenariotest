package scenariotest

import (
	"context"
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
	steps, err := l.Compile(v, document, libraries...)
	if err != nil {
		return "", err
	}
	return execute(ctx, d, v, steps)
}
