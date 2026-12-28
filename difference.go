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
	s := Step{Source: loc.source, Action: "difference", Refs: make(map[string]string)}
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
	return c.addStep(s, loc)
}

func (s Step) operands(captures map[string]string) *Difference {
	want := s.Limit
	if name, ok := s.Refs["equals"]; ok {
		want = captures[name]
	}
	return &Difference{From: captures[s.Refs["from"]], To: captures[s.Refs["to"]], Expected: want}
}

func (s Step) checkDifference(values *Difference) error {
	var from, to, want big.Rat
	for _, op := range []struct {
		key  string
		text string
		dst  *big.Rat
	}{{"from", values.From, &from}, {"to", values.To, &to}, {"equals", values.Expected, &want}} {
		text := op.text
		label := op.key
		if name, ok := s.Refs[op.key]; ok {
			label = fmt.Sprintf("capture %q", name)
		}
		if !decimal(text) {
			return fmt.Errorf("%s is not a bounded decimal: %q", label, text)
		}
		op.dst.SetString(text)
	}
	got := new(big.Rat).Sub(&to, &from)
	if got.Cmp(&want) != 0 {
		return fmt.Errorf("got %s - %s = %s, want %s", values.To, values.From, got.RatString(), values.Expected)
	}
	return nil
}
