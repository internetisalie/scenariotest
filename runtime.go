package scenariotest

import (
	"context"
	"fmt"
	"maps"
	"math/big"
	"slices"
	"strings"
	"time"
)

const (
	virtualAdvance = 16 * time.Millisecond
	realRetryDelay = time.Millisecond
)

// execute runs already compiled steps. It resolves references to earlier
// captures, validates the resolved step, and runs it against d.
func execute(ctx context.Context, d Driver, v Vocabulary, steps []Step) (string, error) {
	var output []string
	captures := make(map[string]string)
	for i := range steps {
		step := steps[i]
		number := i + 1
		if err := ctx.Err(); err != nil {
			return "", fmt.Errorf("step %d (%s): %w", number, describeStep(step), err)
		}
		if step.Action == "inspect" {
			output = append(output, d.Dump())
			continue
		}
		if step.Action == "difference" {
			if err := step.checkDifference(captures); err != nil {
				return "", stepFailure(d, number, step, err)
			}
			continue
		}
		resolved, err := prepareStep(number, step, v, captures)
		if err != nil {
			return "", err
		}
		value, err := runStep(ctx, d, number, resolved)
		if err != nil {
			return "", err
		}
		if resolved.Capture != "" {
			captures[resolved.Capture] = value
		}
	}
	return strings.Join(output, "\n"), nil
}

func prepareStep(number int, step Step, v Vocabulary, captures map[string]string) (Step, error) {
	resolved := step
	resolved.Fields = maps.Clone(step.Fields)
	resolved.Refs = maps.Clone(step.Refs)
	action, ok := v[step.Action]
	if !ok {
		return Step{}, fmt.Errorf("step %d (%s): unknown action %q", number, describeStep(step), step.Action)
	}
	if len(step.Refs) > 0 {
		for _, key := range slices.Sorted(maps.Keys(step.Refs)) {
			name := step.Refs[key]
			value, found := captures[name]
			if !found {
				return Step{}, fmt.Errorf("step %d (%s): capture %q is not available", number, describeStep(step), name)
			}
			if key == step.Action {
				resolved.Target = value
				continue
			}
			if resolved.Fields == nil {
				resolved.Fields = make(map[string]string)
			}
			resolved.Fields[key] = value
		}
	}
	if strings.TrimSpace(resolved.Target) == "" {
		return Step{}, fmt.Errorf("step %d (%s): target must be a nonempty string", number, describeStep(resolved))
	}
	for key, value := range resolved.Fields {
		field, ok := action.Fields[key]
		if !ok {
			return Step{}, fmt.Errorf("step %d (%s): unknown field %q", number, describeStep(resolved), key)
		}
		if err := field.Validate(value); err != nil {
			return Step{}, fmt.Errorf("step %d (%s): field %q: %w", number, describeStep(resolved), key, err)
		}
	}
	var missing []string
	for key, field := range action.Fields {
		if !field.Required {
			continue
		}
		if _, present := resolved.Fields[key]; !present {
			missing = append(missing, key)
		}
	}
	if len(missing) > 0 {
		slices.Sort(missing)
		return Step{}, fmt.Errorf("step %d (%s): missing required field %q", number, describeStep(resolved), missing[0])
	}
	if resolved.Capture != "" && !action.Observe {
		return Step{}, fmt.Errorf("step %d (%s): capture requires an observation action", number, describeStep(resolved))
	}
	if resolved.Compare != "" {
		if !action.Observe {
			return Step{}, fmt.Errorf("step %d (%s): comparison requires an observation action", number, describeStep(resolved))
		}
		switch resolved.Compare {
		case "gt", "ge", "lt", "le":
		default:
			return Step{}, fmt.Errorf("step %d (%s): unknown comparison %q", number, describeStep(resolved), resolved.Compare)
		}
		if !decimal(resolved.Limit) {
			return Step{}, fmt.Errorf("step %d (%s): limit %q is not a bounded decimal", number, describeStep(resolved), resolved.Limit)
		}
	}
	return resolved, nil
}

func runStep(ctx context.Context, d Driver, number int, step Step) (string, error) {
	within := step.Within
	if within <= 0 {
		within = time.Second
	}
	sim, virtual := d.(Simulated)
	stepCtx := ctx
	if !virtual {
		var cancel context.CancelFunc
		stepCtx, cancel = context.WithTimeout(ctx, within)
		defer cancel()
	}
	var elapsed time.Duration
	var lastGot string
	for {
		if err := ctx.Err(); err != nil {
			return "", stepFailure(d, number, step, err)
		}
		if expired(stepCtx, virtual) {
			return "", timeoutFailure(d, number, step, within, lastGot)
		}
		ready, value, err := d.Try(stepCtx, step)
		if err := ctx.Err(); err != nil {
			return "", stepFailure(d, number, step, err)
		}
		if expired(stepCtx, virtual) {
			return "", timeoutFailure(d, number, step, within, lastGot)
		}
		if err != nil {
			return "", stepFailure(d, number, step, err)
		}
		if ready {
			lastGot = value
			if step.Compare == "" {
				return value, nil
			}
			ok, err := compareObservation(step.Compare, step.Limit, value)
			if err != nil {
				return "", observationFailure(d, number, step, value, err)
			}
			if ok {
				return value, nil
			}
		}
		if virtual {
			if elapsed >= within {
				return "", timeoutFailure(d, number, step, within, lastGot)
			}
			advance := min(virtualAdvance, within-elapsed)
			sim.Advance(advance)
			elapsed += advance
		} else if waiter, ok := d.(Waiter); ok {
			if err := waiter.Wait(stepCtx); err != nil {
				if parentErr := ctx.Err(); parentErr != nil {
					return "", stepFailure(d, number, step, parentErr)
				}
				if stepCtx.Err() != nil {
					return "", timeoutFailure(d, number, step, within, lastGot)
				}
				return "", stepFailure(d, number, step, err)
			}
		} else {
			select {
			case <-stepCtx.Done():
			case <-time.After(realRetryDelay):
			}
		}
	}
}

func expired(ctx context.Context, virtual bool) bool {
	if virtual {
		return false
	}
	deadline, ok := ctx.Deadline()
	return ctx.Err() != nil || (ok && !time.Now().Before(deadline))
}

func compareObservation(op, limit, got string) (bool, error) {
	if !decimal(limit) {
		return false, fmt.Errorf("limit %q is not a bounded decimal", limit)
	}
	if !decimal(got) {
		return false, fmt.Errorf("observed value %q is not a bounded decimal", got)
	}
	observed, ok := new(big.Rat).SetString(got)
	if !ok {
		return false, fmt.Errorf("observed value %q is not a decimal", got)
	}
	target, ok := new(big.Rat).SetString(limit)
	if !ok {
		return false, fmt.Errorf("limit %q is not a decimal", limit)
	}
	switch op {
	case "gt":
		return observed.Cmp(target) > 0, nil
	case "ge":
		return observed.Cmp(target) >= 0, nil
	case "lt":
		return observed.Cmp(target) < 0, nil
	case "le":
		return observed.Cmp(target) <= 0, nil
	default:
		return false, fmt.Errorf("unknown comparison %q", op)
	}
}

func describeStep(step Step) string {
	description := fmt.Sprintf("%s %q", step.Action, step.Target)
	if step.Action == "difference" {
		description = fmt.Sprintf("difference %q - %q", step.Refs["to"], step.Refs["from"])
	}
	if step.Origin != "" {
		description = step.Origin + ": " + description
	}
	for _, key := range slices.Sorted(maps.Keys(step.Fields)) {
		description += fmt.Sprintf(" %s %q", key, step.Fields[key])
	}
	return description
}

func excerpt(d Driver) string {
	const maxBytes = 4096
	tree := d.Dump()
	for i := range tree {
		if i >= maxBytes {
			return tree[:i] + "\n… use inspect for the full dump"
		}
	}
	return tree
}

func stepFailure(d Driver, number int, step Step, err error) error {
	return fmt.Errorf("step %d (%s): %w\ntree:\n%s", number, describeStep(step), err, excerpt(d))
}

func observationFailure(d Driver, number int, step Step, got string, err error) error {
	return fmt.Errorf("step %d (%s): got %q, want %s %q: %w\ntree:\n%s",
		number, describeStep(step), got, step.Compare, step.Limit, err, excerpt(d))
}

func timeoutFailure(d Driver, number int, step Step, within time.Duration, got string) error {
	if step.Compare != "" {
		return fmt.Errorf("step %d (%s): timed out after %s: got %q, want %s %q: %w\ntree:\n%s",
			number, describeStep(step), within, got, step.Compare, step.Limit, context.DeadlineExceeded, excerpt(d))
	}
	return fmt.Errorf("step %d (%s): timed out after %s: %w\ntree:\n%s",
		number, describeStep(step), within, context.DeadlineExceeded, excerpt(d))
}
