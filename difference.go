package scenariotest

import (
	"fmt"
	"math/big"

	"gopkg.in/yaml.v3"
)

// The endpoints are capture names, just like the name in a capture field.
// Check availability after expansion so a library can refer to caller captures.
func (c *compiler) difference(node *yaml.Node, loc stepLocation, current *callContext) error {
	where := loc.String() + ": difference"
	fields, err := mappingFields(node, where)
	if err != nil {
		return err
	}
	s := Step{Action: "difference", Refs: make(map[string]string)}
	if len(loc.frames) > 0 {
		s.Origin = loc.String()
	}
	for _, f := range fields {
		label := where + " " + f.key
		switch f.key {
		case "from", "to":
			name, symbolic, err := resolveCapture(f.value, label, current)
			if err != nil {
				return err
			}
			if !symbolic {
				s.Refs[f.key] = name
			}
		case "equals":
			kind, name, _, err := wholeRef(f.value, label)
			if err != nil {
				return err
			}
			if kind == "use" {
				s.Refs[f.key] = name
			} else {
				s.Limit, _, err = resolveComparison(f.value, label, current)
				if err != nil {
					return err
				}
			}
		default:
			return fmt.Errorf("%s: unknown field %q", where, f.key)
		}
	}
	for _, key := range []string{"from", "to", "equals"} {
		if !containsField(fields, key) {
			return fmt.Errorf("%s: missing %q", where, key)
		}
		if name, ok := s.Refs[key]; ok && c.template == nil && !c.captures[name] {
			return fmt.Errorf("%s: capture %q is not available before use", where, name)
		}
	}
	return c.addStep(s)
}

func (s Step) checkDifference(captures map[string]string) error {
	var from, to, want big.Rat
	for _, op := range []struct {
		key string
		dst *big.Rat
	}{{"from", &from}, {"to", &to}, {"equals", &want}} {
		text := s.Limit
		label := op.key
		if name, ok := s.Refs[op.key]; ok {
			text = captures[name]
			label = fmt.Sprintf("capture %q", name)
		}
		if !decimal(text) {
			return fmt.Errorf("%s is not a bounded decimal: %q", label, text)
		}
		op.dst.SetString(text)
	}
	got := new(big.Rat).Sub(&to, &from)
	if got.Cmp(&want) != 0 {
		return fmt.Errorf("got %s - %s = %s, want %s", captures[s.Refs["to"]], captures[s.Refs["from"]], got.RatString(), want.RatString())
	}
	return nil
}
