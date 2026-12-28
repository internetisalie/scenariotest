package scenariotest

import "context"

// Run validates a whole document before issuing the first observation or
// action. Libraries are optional YAML documents provided by the host; the
// scenario cannot reach out to the filesystem. Each run has fresh captures.
func Run(ctx context.Context, d Driver, v Vocabulary, document []byte, libraries ...[]byte) (string, error) {
	steps, err := Compile(v, document, libraries...)
	if err != nil {
		return "", err
	}
	return execute(ctx, d, v, steps)
}
