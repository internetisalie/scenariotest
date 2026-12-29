package scenariotest

import (
	"fmt"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

// Expansion links each dynamic value to its producer. Step zero is the
// v0.4 shared capture namespace. A local capture uses an empty output name.
type slot struct {
	step int
	name string
}

type binding struct {
	text string // literal, or the reference name for diagnostics
	src  slot
}

func (b binding) dynamic() bool { return b.src != (slot{}) }

var symbolic = binding{src: slot{step: -1}} // unknown argument in an unused definition
var bindingName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]*$`)

type scope struct {
	args, captures map[string]binding
	ids            map[string]map[string]binding
	// Only old-style calls share captures via {use: ...} and bare
	// difference endpoints. Dollar references always use local names.
	legacy        map[string]binding
	allowExternal bool // legacy template may depend on its caller
}

func newScope(args, legacy map[string]binding) *scope {
	return &scope{
		args: args, captures: make(map[string]binding),
		ids: make(map[string]map[string]binding), legacy: legacy,
	}
}

func isReference(n *yaml.Node) bool {
	return n.Kind == yaml.ScalarNode && strings.HasPrefix(n.Value, "$") && !strings.HasPrefix(n.Value, "$$")
}

// Examine the arguments themselves, before a reference can resolve to a
// constant. Keys and names inside legacy {arg: ...} or {use: ...} are data.
func boundArguments(n *yaml.Node) bool {
	if n != nil && n.Kind == yaml.MappingNode {
		for i := 1; i < len(n.Content); i += 2 {
			if isReference(n.Content[i]) {
				return true
			}
		}
	}
	return false
}

// Only sibling IDs introduce a scope. In particular, passing a parameter
// called "id" in a nested v0.4 call must not change capture visibility.
func usesBindings(body *yaml.Node, v Vocabulary, defs map[string]*functionDef) bool {
	for _, step := range body.Content {
		if step.Kind != yaml.MappingNode {
			continue
		}
		for i := 0; i < len(step.Content); i += 2 {
			key, value := step.Content[i].Value, step.Content[i+1]
			if key == "id" || (key != "call" && isReference(value)) {
				return true
			}
			if (key == "with" || key == "difference" || v[key].Named || defs[key] != nil) && boundArguments(value) {
				return true
			}
		}
	}
	return false
}

func (s *scope) capture(name, where string) (binding, error) {
	if strings.TrimSpace(name) == "" {
		return binding{}, fmt.Errorf("%s: expected a nonempty capture name", where)
	}
	if b, ok := s.captures[name]; ok {
		return b, nil
	}
	if b, ok := s.legacy[name]; ok {
		return b, nil
	}
	if s.allowExternal {
		return symbolic, nil
	}
	return binding{}, fmt.Errorf("%s: capture %q is not available before use", where, name)
}

func (s *scope) reference(text, where string) (binding, error) {
	name, output, dotted := strings.Cut(text[1:], ".")
	if !bindingName.MatchString(name) || (dotted && !bindingName.MatchString(output)) {
		return binding{}, fmt.Errorf("%s: invalid reference %q", where, text)
	}
	var b binding
	var ok bool
	if dotted {
		b, ok = s.ids[name][output]
	} else {
		b, ok = s.args[name]
		if !ok {
			b, ok = s.captures[name]
		}
	}
	if !ok {
		return binding{}, fmt.Errorf("%s: reference %q is not available before use", where, text)
	}
	if b.dynamic() && b != symbolic {
		b.text = text[1:]
	}
	return b, nil
}

// Parse only the YAML value at the use site. A bound argument or output is
// already a literal or a link to an earlier step; never parse it again.
func (s *scope) value(node *yaml.Node, where string, allowUse bool) (binding, error) {
	if node.Kind == yaml.ScalarNode && node.Tag == "!!str" {
		switch {
		case strings.HasPrefix(node.Value, "$$"):
			return binding{text: node.Value[1:]}, nil
		case strings.HasPrefix(node.Value, "$"):
			return s.reference(node.Value, where)
		default:
			return binding{text: node.Value}, nil
		}
	}
	kind, name, err := wholeRef(node, where)
	if err != nil {
		return binding{}, err
	}
	switch kind {
	case "arg":
		b, ok := s.args[name]
		if !ok {
			return binding{}, fmt.Errorf("%s: unknown argument %q", where, name)
		}
		return b, nil
	case "use":
		if allowUse {
			return s.capture(name, where)
		}
		return binding{}, fmt.Errorf("%s: use is not allowed here", where)
	}
	return binding{}, fmt.Errorf("%s must be a string", where)
}

func (s *scope) number(node *yaml.Node, where string, allowUse bool) (binding, error) {
	var b binding
	if node.Kind == yaml.ScalarNode && (node.Tag == "!!int" || node.Tag == "!!float") {
		b.text = node.Value
	} else {
		var err error
		b, err = s.value(node, where, allowUse)
		if err != nil {
			return binding{}, err
		}
	}
	if !b.dynamic() && !decimal(b.text) {
		return binding{}, fmt.Errorf("%s: expected a bounded decimal", where)
	}
	return b, nil
}

func (s *scope) outputs(fn *functionDef) (map[string]binding, error) {
	out := make(map[string]binding, len(fn.outputs))
	for _, field := range fn.outputs {
		b, err := s.value(field.value, fmt.Sprintf("function %q: output %q", fn.name, field.key), true)
		if err != nil {
			return nil, &mappingError{err, Step{Source: Source{Library: fn.library, Line: field.value.Line}}}
		}
		out[field.key] = b
	}
	return out, nil
}

func (s *Step) bind(key string, b binding) {
	if s.Refs == nil {
		s.Refs = make(map[string]string)
	}
	s.Refs[key] = b.text
	if b.src.step != 0 || b.src.name != b.text {
		if s.sources == nil {
			s.sources = make(map[string]slot)
		}
		s.sources[key] = b.src
	}
}

func (s Step) source(key string) slot {
	if src, ok := s.sources[key]; ok {
		return src
	}
	return slot{name: s.Refs[key]}
}

func (s Step) captureSlot(number int) slot {
	if s.localCapture {
		return slot{step: number}
	}
	return slot{name: s.Capture}
}
