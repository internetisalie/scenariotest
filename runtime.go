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

func (r Runner) execute(ctx context.Context, d Driver, v Vocabulary, steps []Step, run *interval) (string, error) {
	var output []string
	values := make(map[slot]string)
	for i, step := range steps {
		stepCtx, span := r.Trace.start(ctx, i+1, step.Action)
		s := execution{interval: span, step: step}
		value, kind, err := s.perform(stepCtx, d, v, values)
		run.Attempts += span.Attempts
		run.Advanced += span.Advanced
		if err != nil {
			result := span.finish(kind, s.failure(d, kind, err))
			f := (*Failure)(&result)
			run.finish(kind, Result{Err: f})
			return "", f
		}
		result := Result{Step: s.step, Last: s.last, Difference: s.difference}
		if step.Action == "inspect" {
			result.Output = value
			output = append(output, value)
		}
		span.finish("", result)
		if step.Capture != "" {
			values[step.captureSlot(i+1)] = value
		}
	}
	run.finish("", Result{})
	return strings.Join(output, "\n"), nil
}

type execution struct {
	*interval
	step       Step
	last       *Observation
	difference *Difference
}

func interrupted(err error) (string, Kind, error) {
	if err == context.DeadlineExceeded {
		return "", Deadline, err
	}
	return "", Canceled, err
}

func (s *execution) perform(ctx context.Context, d Driver, v Vocabulary, values map[slot]string) (string, Kind, error) {
	if len(s.step.callRefs) > 0 {
		s.step.Calls = slices.Clone(s.step.Calls)
		for i, refs := range s.step.callRefs {
			args := maps.Clone(s.step.Calls[i].Args)
			for key, src := range refs {
				args[key] = values[src]
			}
			s.step.Calls[i].Args = args
		}
	}
	if err := ctx.Err(); err != nil {
		return interrupted(err)
	}
	switch s.Action {
	case "inspect":
		value := d.Dump()
		if err := ctx.Err(); err != nil {
			return interrupted(err)
		}
		return value, "", nil
	case "difference":
		s.difference = s.step.operands(values)
		if err := s.step.checkDifference(s.difference); err != nil {
			return "", DifferenceError, err
		}
		return "", "", nil
	}
	resolved, err := prepareStep(s.Number, s.step, v, values)
	if err != nil {
		return "", InvalidStep, err
	}
	s.step = resolved
	return s.runStep(ctx, d, v[s.Action], values)
}

func prepareStep(number int, step Step, v Vocabulary, values map[slot]string) (Step, error) {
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
			value, found := values[step.source(key)]
			if !found {
				return Step{}, fmt.Errorf("step %d (%s): capture %q is not available", number, describeStep(step), name)
			}
			switch key {
			case step.Action:
				resolved.Target = value
				continue
			case "within":
				where := fmt.Sprintf("step %d (%s)", number, describeStep(resolved))
				duration, err := (Limits{MaxWithin: step.maxWithin}).parseWithinDuration(value, where)
				if err != nil {
					return Step{}, err
				}
				resolved.Within = duration
				continue
			case step.Compare:
				resolved.Limit = value
				continue
			}
			if resolved.Fields == nil {
				resolved.Fields = make(map[string]string)
			}
			resolved.Fields[key] = value
		}
	}
	if !action.Named && strings.TrimSpace(resolved.Target) == "" {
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

func (s *execution) runStep(ctx context.Context, d Driver, action Action, values map[slot]string) (string, Kind, error) {
	step := s.step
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
	for {
		if err := ctx.Err(); err != nil {
			return interrupted(err)
		}
		if expired(stepCtx, virtual) {
			return "", Timeout, context.DeadlineExceeded
		}
		s.Attempts++
		var ready bool
		var value string
		var outputs map[string]string
		var err error
		if len(action.Outputs) != 0 {
			ready, value, outputs, err = d.(OutputDriver).TryOutputs(stepCtx, step)
		} else {
			ready, value, err = d.Try(stepCtx, step)
		}
		var sample *Observation
		now := time.Now().UTC()
		if action.Observe && err == nil && (ready || value != "") {
			sample = &Observation{Value: value, At: now}
			s.last = sample
		}
		if s.hooks.Attempt != nil {
			s.hooks.Attempt(Attempt{Number: s.Attempts, At: now, Advanced: s.Advanced, Ready: ready, Observation: sample, Err: err})
		}
		if err := ctx.Err(); err != nil {
			return interrupted(err)
		}
		if expired(stepCtx, virtual) {
			return "", Timeout, context.DeadlineExceeded
		}
		if err != nil {
			return "", DriverError, err
		}
		if ready && step.Compare != "" {
			ready, err = compareObservation(step.Compare, step.Limit, value)
			if err != nil {
				return "", InvalidValue, err
			}
		}
		if ready {
			for _, name := range action.Outputs {
				if _, ok := outputs[name]; !ok {
					return "", DriverError, fmt.Errorf("missing declared output %q", name)
				}
			}
			for _, name := range action.Outputs {
				values[slot{step: s.Number, name: name}] = outputs[name]
			}
			return value, "", nil
		}
		if virtual {
			if s.Advanced >= within {
				return "", Timeout, context.DeadlineExceeded
			}
			advance := min(virtualAdvance, within-s.Advanced)
			sim.Advance(advance)
			s.Advanced += advance
		} else if waiter, ok := d.(Waiter); ok {
			if err := waiter.Wait(stepCtx); err != nil {
				if parentErr := ctx.Err(); parentErr != nil {
					return interrupted(parentErr)
				}
				if stepCtx.Err() != nil {
					return "", Timeout, context.DeadlineExceeded
				}
				return "", WaitError, err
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
		endpoint := func(key string) string {
			if name, ok := step.Refs[key]; ok {
				return name
			}
			return step.Fields[key]
		}
		description = fmt.Sprintf("difference %q - %q", endpoint("to"), endpoint("from"))
		step.Fields = nil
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

func (s *execution) failure(d Driver, kind Kind, err error) Result {
	f := Result{Step: s.step, Last: s.last, Difference: s.difference, Err: err}
	if kind == InvalidStep {
		return f // prepareStep already included the location; no dispatch
	}
	var detail string
	if kind == Timeout {
		detail = fmt.Sprintf("timed out after %s: ", s.step.Within)
	}
	if s.step.Compare != "" && (kind == Timeout || kind == InvalidValue) {
		got := "no observation"
		if s.last != nil {
			got = fmt.Sprintf("got %q", s.last.Value)
		}
		detail += fmt.Sprintf("%s, want %s %q: ", got, s.step.Compare, s.step.Limit)
	}
	var extra string
	if s.Attempts > 0 || kind == DifferenceError || kind == Timeout {
		if a, ok := d.(Annotator); ok {
			f.Note = a.FailureNote(s.step)
			if f.Note != "" {
				extra = "\nnote: " + f.Note
			}
		}
		f.State = excerpt(d)
		extra += "\ntree:\n" + f.State
	}
	f.Err = fmt.Errorf("step %d (%s): %s%w%s", s.Number, describeStep(s.step), detail, err, extra)
	return f
}
