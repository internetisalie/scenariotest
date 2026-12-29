package scenariotest

import (
	"fmt"
	"math/big"

	"gopkg.in/yaml.v3"
)

// Bare endpoints and legacy {arg: ...} name captures. Dollar references
// supply the operand itself, including a literal passed as a parameter.
func (c *compiler) difference(node *yaml.Node, loc stepLocation, current *scope) error {
	where := loc.String() + ": difference"
	fields, err := mappingFields(node, where)
	if err != nil {
		return err
	}
	s := Step{Source: loc.source, Action: "difference"}
	if len(loc.frames) > 0 {
		s.Origin = loc.String()
	}
	for _, f := range fields {
		label := where + " " + f.key
		var b binding
		switch f.key {
		case "from", "to":
			if isReference(f.value) {
				b, err = current.number(f.value, label, false)
			} else {
				b, err = current.value(f.value, label, false)
				if err == nil && b.dynamic() && c.template == nil {
					return fmt.Errorf("%s: capture name must be static; use $name for a numeric operand", label)
				}
				if err == nil && !b.dynamic() {
					b, err = current.capture(b.text, label)
				}
			}
		case "equals":
			b, err = current.number(f.value, label, true)
		default:
			return fmt.Errorf("%s: unknown field %q", where, f.key)
		}
		if err != nil {
			return err
		}
		if b.dynamic() {
			s.bind(f.key, b)
		} else if f.key == "equals" {
			s.Limit = b.text
		} else {
			if s.Fields == nil {
				s.Fields = make(map[string]string)
			}
			s.Fields[f.key] = b.text
		}
	}
	for _, key := range []string{"from", "to", "equals"} {
		if !containsField(fields, key) {
			return fmt.Errorf("%s: missing %q", where, key)
		}
	}
	return c.addStep(s, loc)
}

func (s Step) operands(values map[slot]string) *Difference {
	operand := func(key, literal string) string {
		if _, ok := s.Refs[key]; ok {
			return values[s.source(key)]
		}
		return literal
	}
	return &Difference{
		From: operand("from", s.Fields["from"]), To: operand("to", s.Fields["to"]),
		Expected: operand("equals", s.Limit),
	}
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
