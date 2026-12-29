// Package scenariotest runs bounded YAML scenarios against application-owned drivers.
package scenariotest

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// Vocabulary specifies the available verbs and their arguments.
type Vocabulary map[string]Action

// Action describes a driver verb. The zero value accepts a target alone.
type Action struct {
	Fields map[string]Field
	// Observe permits capture and numeric comparisons. Only observations
	// can be repeated after a successful Try.
	Observe bool
	// Named takes Fields as a mapping under the verb instead of taking
	// a target and sibling fields.
	Named bool
	// Outputs names the strings returned by OutputDriver on success.
	Outputs []string
}

// Field describes a string option on an action. Check must be safe to call
// repeatedly during compilation and execution and must have no side effects.
type Field struct {
	Required, AllowEmpty bool
	Check                func(string) error
}

// Validate checks a supplied value. Required controls presence separately.
func (f Field) Validate(value string) error {
	if !f.AllowEmpty && strings.TrimSpace(value) == "" {
		return fmt.Errorf("expected a nonempty string")
	}
	if f.Check != nil {
		return f.Check(value)
	}
	return nil
}

// Call identifies a function invocation. Args contains static arguments at
// compile time and all resolved arguments during execution.
type Call struct {
	Name   string
	Args   map[string]string
	Source Source
}

// Step is one expanded command. Refs maps dynamic operands (the verb for
// a target) to captures or named outputs, resolved before driver dispatch.
// For difference, literal endpoints are in Fields and literal equals in Limit.
type Step struct {
	Calls          []Call // outermost first; treat calls and argument maps as read-only
	Source         Source
	Action, Target string
	Fields         map[string]string
	Within         time.Duration
	Origin         string // e.g. "step 2 call openSession body 1", empty on plain steps
	Capture        string
	Refs           map[string]string
	Compare, Limit string // "gt", "ge", "lt", "le", or "" and decimal operand
	sources        map[string]slot
	callRefs       []map[string]slot
	localCapture   bool
	maxWithin      time.Duration
}

// Driver methods run serially. Try may return ready=false ONLY when it has
// sent no input and can safely be retried. A refusal is a terminal error.
// A ready observation supplies its value, which may be the empty string.
// A pending observation may supply a nonempty sample for diagnostics.
type Driver interface {
	Try(context.Context, Step) (ready bool, value string, err error)
	Dump() string
}

// OutputDriver is required for actions declaring Outputs. TryOutputs replaces
// Try for those actions, with the same retry rules. The successful attempt
// must supply every declared key, including keys with empty string values.
type OutputDriver interface {
	TryOutputs(context.Context, Step) (ready bool, value string, outputs map[string]string, err error)
}

// Simulated drivers advance virtual time instead of using real deadlines.
type Simulated interface {
	Advance(time.Duration)
}

// Waiter is optional for real-time drivers. Wait should wake on a change
// or return ctx.Err() at the deadline without missing a pending update.
type Waiter interface {
	Wait(context.Context) error
}

// Execute processes one complete document for Serve.
type Execute func([]byte) (string, error)

var decimalPattern = regexp.MustCompile(`^-?[0-9]+(\.[0-9]+)?$`)

func decimal(s string) bool {
	return len(s) <= 128 && decimalPattern.MatchString(s)
}
