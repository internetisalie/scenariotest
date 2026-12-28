package scenariotest

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

const (
	defaultWithin    = time.Second
	maxWithin        = 5 * time.Second
	maxExpandedSteps = 512
	maxCallDepth     = 16
)

var reservedNames = map[string]bool{
	"steps":      true,
	"functions":  true,
	"params":     true,
	"call":       true,
	"with":       true,
	"arg":        true,
	"use":        true,
	"within":     true,
	"inspect":    true,
	"difference": true,
	"capture":    true,
	"gt":         true,
	"ge":         true,
	"lt":         true,
	"le":         true,
}

var comparisonNames = map[string]bool{
	"gt": true,
	"ge": true,
	"lt": true,
	"le": true,
}

type functionDef struct {
	library  int
	name     string
	params   []string
	paramSet map[string]bool
	body     *yaml.Node
	calls    map[string]bool
}

type mappingField struct {
	key   string
	value *yaml.Node
}

type callContext struct {
	params   map[string]bool
	values   map[string]string
	concrete bool
}

type callFrame struct {
	Call
	body int
}

type stepLocation struct {
	source Source
	number int
	frames []callFrame
}

func (l stepLocation) String() string {
	text := fmt.Sprintf("step %d", l.number)
	for _, frame := range l.frames {
		text += fmt.Sprintf(" call %s body %d", frame.Name, frame.body)
	}
	return text
}

type compiler struct {
	limits   Limits
	v        Vocabulary
	defs     map[string]*functionDef
	steps    []Step
	captures map[string]bool
	// When checking an unexpanded definition, collect edges instead of
	// following calls. This validates unused functions with the same grammar.
	template *functionDef
}

// Compile validates and expands one scenario document with optional
// functions-only libraries. It performs no I/O and touches no driver.
func Compile(v Vocabulary, document []byte, libraries ...[]byte) ([]Step, error) {
	return Limits{}.Compile(v, document, libraries...)
}

// Compile applies the same step deadlines as Limits.Run without dispatching.
func (l Limits) Compile(v Vocabulary, document []byte, libraries ...[]byte) ([]Step, error) {
	steps, err := l.compile(v, document, libraries...)
	if err != nil {
		f := &Failure{Event: Event{Kind: InvalidDocument}, Err: err}
		var at *mappingError
		if errors.As(err, &at) {
			f.Step = at.step
		}
		return nil, f
	}
	return steps, nil
}

func (l Limits) compile(v Vocabulary, document []byte, libraries ...[]byte) ([]Step, error) {
	if l.MaxWithin == 0 {
		l.MaxWithin = maxWithin
	}
	if l.DefaultWithin == 0 {
		l.DefaultWithin = min(defaultWithin, l.MaxWithin)
	}
	if l.MaxWithin < 0 || l.DefaultWithin < 0 || l.DefaultWithin > l.MaxWithin {
		return nil, fmt.Errorf("scenariotest: invalid step limits: default %s, maximum %s", l.DefaultWithin, l.MaxWithin)
	}
	for verb, action := range v {
		if strings.TrimSpace(verb) == "" || reservedNames[verb] {
			return nil, fmt.Errorf("scenariotest: invalid or reserved action %q", verb)
		}
		for field := range action.Fields {
			_, isVerb := v[field]
			if strings.TrimSpace(field) == "" || reservedNames[field] || isVerb {
				return nil, fmt.Errorf("scenariotest: action %q has ambiguous field %q", verb, field)
			}
		}
	}
	root, err := decodeYAML(document, "scenariotest")
	if err != nil {
		return nil, err
	}
	fields, err := mappingFields(root, "scenariotest: document")
	if err != nil {
		return nil, err
	}
	if len(fields) == 0 {
		return nil, errors.New("step 1: empty step")
	}
	hasSteps := containsField(fields, "steps")
	hasFunctions := containsField(fields, "functions")
	if hasFunctions && !hasSteps {
		return nil, errors.New("scenariotest: functions requires steps")
	}
	defs := make(map[string]*functionDef)
	var stepsNode *yaml.Node
	single := false
	if hasSteps {
		var functionsNode *yaml.Node
		for _, field := range fields {
			switch field.key {
			case "steps":
				stepsNode = field.value
			case "functions":
				functionsNode = field.value
			default:
				return nil, fmt.Errorf("scenariotest: unknown field %q alongside steps", field.key)
			}
		}
		if functionsNode != nil {
			defs, err = parseFunctionNodes(functionsNode, "scenariotest: functions", v)
			if err != nil {
				return nil, err
			}
		}
	} else {
		single = true
	}
	for i, library := range libraries {
		parsed, err := parseLibrary(library, i+1, v)
		if err != nil {
			return nil, err
		}
		for _, def := range parsed {
			def.library = i + 1
		}
		if err := mergeFunctionDefs(defs, parsed); err != nil {
			return nil, err
		}
	}
	if err := l.validateDefinitions(v, defs); err != nil {
		return nil, err
	}
	c := &compiler{
		limits:   l,
		v:        v,
		defs:     defs,
		captures: make(map[string]bool),
	}
	if single {
		if err := c.compileStepNode(root, stepLocation{number: 1}, nil, 0); err != nil {
			return nil, err
		}
		return c.steps, nil
	}
	if stepsNode.Kind != yaml.SequenceNode || stepsNode.Tag != "!!seq" || len(stepsNode.Content) == 0 {
		return nil, errors.New("scenariotest: steps must be a nonempty sequence")
	}
	for i, node := range stepsNode.Content {
		if err := c.compileStepNode(node, stepLocation{number: i + 1}, nil, 0); err != nil {
			return nil, err
		}
	}
	return c.steps, nil
}

func decodeYAML(data []byte, prefix string) (*yaml.Node, error) {
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	var doc yaml.Node
	if err := decoder.Decode(&doc); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("%s: empty document", prefix)
		}
		return nil, fmt.Errorf("%s: invalid YAML: %w", prefix, err)
	}
	var extra yaml.Node
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		if err == nil {
			return nil, fmt.Errorf("%s: multiple YAML documents are not allowed", prefix)
		}
		return nil, fmt.Errorf("%s: invalid YAML after the first document: %w", prefix, err)
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) != 1 {
		return nil, fmt.Errorf("%s: invalid YAML document", prefix)
	}
	if err := rejectAliases(&doc); err != nil {
		return nil, err
	}
	root := doc.Content[0]
	if root.Kind == yaml.ScalarNode && root.Tag == "!!null" {
		return nil, fmt.Errorf("%s: empty document", prefix)
	}
	return root, nil
}

func rejectAliases(node *yaml.Node) error {
	if node.Kind == yaml.AliasNode {
		return errors.New("scenariotest: YAML aliases are not allowed")
	}
	for _, child := range node.Content {
		if err := rejectAliases(child); err != nil {
			return err
		}
	}
	return nil
}

func mappingFields(node *yaml.Node, context string) ([]mappingField, error) {
	if node == nil || node.Kind != yaml.MappingNode || node.Tag != "!!map" {
		return nil, fmt.Errorf("%s must be a mapping", context)
	}
	seen := make(map[string]bool, len(node.Content)/2)
	fields := make([]mappingField, 0, len(node.Content)/2)
	for i := 0; i < len(node.Content); i += 2 {
		keyNode, valueNode := node.Content[i], node.Content[i+1]
		if keyNode.Kind != yaml.ScalarNode || keyNode.Tag != "!!str" {
			return nil, fmt.Errorf("%s: field names must be strings", context)
		}
		key := keyNode.Value
		if seen[key] {
			return nil, fmt.Errorf("%s: duplicate field %q", context, key)
		}
		seen[key] = true
		fields = append(fields, mappingField{key: key, value: valueNode})
	}
	return fields, nil
}

func containsField(fields []mappingField, name string) bool {
	for _, field := range fields {
		if field.key == name {
			return true
		}
	}
	return false
}

func nonemptyStringNode(node *yaml.Node, context string) (string, error) {
	if node.Kind != yaml.ScalarNode || node.Tag != "!!str" || strings.TrimSpace(node.Value) == "" {
		return "", fmt.Errorf("%s must be a nonempty string", context)
	}
	return node.Value, nil
}

func parseLibrary(data []byte, index int, v Vocabulary) (map[string]*functionDef, error) {
	context := fmt.Sprintf("scenariotest: library %d", index)
	root, err := decodeYAML(data, context)
	if err != nil {
		return nil, err
	}
	fields, err := mappingFields(root, context)
	if err != nil {
		return nil, err
	}
	if len(fields) == 0 {
		return nil, fmt.Errorf("%s: empty library", context)
	}
	if containsField(fields, "functions") {
		if len(fields) != 1 {
			for _, field := range fields {
				if field.key != "functions" {
					return nil, fmt.Errorf("%s: %q is not allowed in a functions-only library", context, field.key)
				}
			}
		}
		for _, field := range fields {
			if field.key == "functions" {
				return parseFunctionNodes(field.value, context+": functions", v)
			}
		}
	}
	return parseFunctionNodes(root, context, v)
}

func parseFunctionNodes(node *yaml.Node, context string, v Vocabulary) (map[string]*functionDef, error) {
	fields, err := mappingFields(node, context)
	if err != nil {
		return nil, err
	}
	defs := make(map[string]*functionDef, len(fields))
	for _, field := range fields {
		name := field.key
		if strings.TrimSpace(name) == "" {
			return nil, fmt.Errorf("%s: function name must be a nonempty string", context)
		}
		if reservedNames[name] {
			return nil, fmt.Errorf("%s: function name %q is reserved", context, name)
		}
		if _, ok := v[name]; ok {
			return nil, fmt.Errorf("%s: function name %q shadows a verb", context, name)
		}
		def, err := parseFunctionDef(name, field.value)
		if err != nil {
			return nil, err
		}
		defs[name] = def
	}
	return defs, nil
}

func parseFunctionDef(name string, node *yaml.Node) (*functionDef, error) {
	context := fmt.Sprintf("function %q", name)
	fields, err := mappingFields(node, context)
	if err != nil {
		return nil, err
	}
	def := &functionDef{
		name:     name,
		paramSet: make(map[string]bool),
	}
	hasParams, hasSteps := false, false
	for _, field := range fields {
		switch field.key {
		case "params":
			if field.value.Kind != yaml.SequenceNode || field.value.Tag != "!!seq" {
				return nil, fmt.Errorf("%s: params must be a sequence of strings", context)
			}
			seen := make(map[string]bool, len(field.value.Content))
			for i, param := range field.value.Content {
				pname, err := nonemptyStringNode(param, fmt.Sprintf("%s: params[%d]", context, i))
				if err != nil {
					return nil, err
				}
				if seen[pname] {
					return nil, fmt.Errorf("%s: duplicate parameter %q", context, pname)
				}
				seen[pname] = true
				def.params = append(def.params, pname)
				def.paramSet[pname] = true
			}
			hasParams = true
		case "steps":
			if field.value.Kind != yaml.SequenceNode || field.value.Tag != "!!seq" || len(field.value.Content) == 0 {
				return nil, fmt.Errorf("%s: steps must be a nonempty sequence", context)
			}
			if len(field.value.Content) > maxExpandedSteps {
				return nil, fmt.Errorf("%s: steps exceed %d", context, maxExpandedSteps)
			}
			def.body = field.value
			hasSteps = true
		default:
			return nil, fmt.Errorf("%s: unknown field %q", context, field.key)
		}
	}
	if !hasParams {
		return nil, fmt.Errorf("%s: missing params", context)
	}
	if !hasSteps {
		return nil, fmt.Errorf("%s: missing steps", context)
	}
	return def, nil
}

func mergeFunctionDefs(dest, source map[string]*functionDef) error {
	names := make([]string, 0, len(source))
	for name := range source {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if _, ok := dest[name]; ok {
			return fmt.Errorf("scenariotest: functions: function %q collides with an existing definition", name)
		}
		dest[name] = source[name]
	}
	return nil
}

func sortedDefNames(defs map[string]*functionDef) []string {
	names := make([]string, 0, len(defs))
	for name := range defs {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func (l Limits) validateDefinitions(v Vocabulary, defs map[string]*functionDef) error {
	for _, name := range sortedDefNames(defs) {
		def := defs[name]
		def.calls = make(map[string]bool)
		check := compiler{limits: l, v: v, defs: defs, template: def, captures: make(map[string]bool)}
		ctx := &callContext{params: def.paramSet, concrete: false}
		for i, node := range def.body.Content {
			if err := check.compileStepNode(node, stepLocation{number: i + 1, source: Source{Library: def.library}}, ctx, 0); err != nil {
				return fmt.Errorf("function %q: %w", name, err)
			}
		}
	}
	state := make(map[string]int)
	var stack []string
	var visit func(string) error
	visit = func(name string) error {
		state[name] = 1
		stack = append(stack, name)
		next := make([]string, 0, len(defs[name].calls))
		for called := range defs[name].calls {
			next = append(next, called)
		}
		sort.Strings(next)
		for _, called := range next {
			switch state[called] {
			case 1:
				start := 0
				for i, item := range stack {
					if item == called {
						start = i
						break
					}
				}
				cycle := append(append([]string(nil), stack[start:]...), called)
				return fmt.Errorf("scenariotest: function call cycle: %s", strings.Join(cycle, " -> "))
			case 0:
				if err := visit(called); err != nil {
					return err
				}
			}
		}
		stack = stack[:len(stack)-1]
		state[name] = 2
		return nil
	}
	for _, name := range sortedDefNames(defs) {
		if state[name] == 0 {
			if err := visit(name); err != nil {
				return err
			}
		}
	}
	return nil
}

func checkInspect(fields []mappingField, context string) (bool, error) {
	var inspectField *yaml.Node
	for i := range fields {
		if fields[i].key == "inspect" {
			inspectField = fields[i].value
			break
		}
	}
	if inspectField == nil {
		return false, nil
	}
	if inspectField.Kind != yaml.ScalarNode || inspectField.Tag != "!!bool" {
		return true, fmt.Errorf("%s: inspect must be true", context)
	}
	var value bool
	if err := inspectField.Decode(&value); err != nil || !value {
		return true, fmt.Errorf("%s: inspect must be true", context)
	}
	if len(fields) != 1 {
		return true, fmt.Errorf("%s: inspect: true is the whole step", context)
	}
	return true, nil
}

func findFunctionField(fields []mappingField, defs map[string]*functionDef) (string, int) {
	// A function can share its name with an option such as "role". Only
	// a standalone key denotes a call; an action owns its sibling fields.
	if len(fields) == 1 && defs[fields[0].key] != nil {
		return fields[0].key, 0
	}
	return "", -1
}

func actionKeys(fields []mappingField, v Vocabulary) []string {
	var keys []string
	for _, field := range fields {
		if _, ok := v[field.key]; ok {
			keys = append(keys, field.key)
		}
	}
	return keys
}

type mappingError struct {
	error
	step Step
}

func (e *mappingError) Unwrap() error { return e.error }

func (c *compiler) compileStepNode(node *yaml.Node, loc stepLocation, current *callContext, depth int) error {
	loc.source.Line = node.Line
	err := c.compileMapping(node, loc, current, depth)
	if err != nil {
		if _, ok := err.(*mappingError); !ok {
			return &mappingError{err, Step{Source: loc.source, Origin: loc.String()}}
		}
	}
	return err
}

func (c *compiler) compileMapping(node *yaml.Node, loc stepLocation, current *callContext, depth int) error {
	context := loc.String()
	fields, err := mappingFields(node, context)
	if err != nil {
		return err
	}
	if len(fields) == 0 {
		return fmt.Errorf("%s: empty step", context)
	}
	if len(fields) == 1 && fields[0].key == "difference" {
		return c.difference(fields[0].value, loc, current)
	}
	if containsField(fields, "call") {
		var callField, withField *yaml.Node
		for _, field := range fields {
			switch field.key {
			case "call":
				callField = field.value
			case "with":
				withField = field.value
			default:
				return fmt.Errorf("%s: %q cannot be combined with call", context, field.key)
			}
		}
		name, err := nonemptyStringNode(callField, context+": call")
		if err != nil {
			return err
		}
		callee := c.defs[name]
		if callee == nil {
			return fmt.Errorf("%s: call %q: unknown function", context, name)
		}
		args, err := parseCallArgs(callee, true, withField, context+": call "+name, current)
		if err != nil {
			return err
		}
		return c.expandFunction(callee, args, loc, depth)
	}
	if name, index := findFunctionField(fields, c.defs); index >= 0 {
		callee := c.defs[name]
		args, err := parseCallArgs(callee, false, fields[index].value, context+": call "+name, current)
		if err != nil {
			return err
		}
		return c.expandFunction(callee, args, loc, depth)
	}
	foundInspect, err := checkInspect(fields, context)
	if err != nil {
		return err
	}
	if foundInspect {
		step := Step{Source: loc.source, Action: "inspect"}
		if len(loc.frames) > 0 {
			step.Origin = context
		}
		return c.addStep(step, loc)
	}
	actions := actionKeys(fields, c.v)
	if len(actions) == 0 {
		if len(fields) == 1 {
			return fmt.Errorf("%s: unknown action or function %q", context, fields[0].key)
		}
		return fmt.Errorf("%s: missing action", context)
	}
	if len(actions) > 1 {
		return fmt.Errorf("%s: multiple actions %s", context, strings.Join(actions, ", "))
	}
	action := actions[0]
	act := c.v[action]
	fieldsOut := make(map[string]string)
	step := Step{
		Source: loc.source,
		Action: action,
		Fields: fieldsOut,
		Within: c.limits.DefaultWithin,
	}
	if len(loc.frames) > 0 {
		step.Origin = context
	}
	var refs map[string]string
	supplied := make(map[string]bool)
	capture := ""
	compare := ""
	limit := ""
	comparisons := 0
	for _, field := range fields {
		fieldContext := context + ": " + field.key
		switch field.key {
		case action:
			value, ref, symbolic, err := resolveTarget(field.value, fieldContext, current)
			if err != nil {
				return err
			}
			if symbolic {
				continue
			}
			if ref != "" {
				if refs == nil {
					refs = make(map[string]string)
				}
				refs[action] = ref
			} else {
				step.Target = value
			}
		case "within":
			duration, symbolic, err := c.limits.resolveWithin(field.value, fieldContext, current)
			if err != nil {
				return err
			}
			if symbolic {
				continue
			}
			step.Within = duration
		case "capture":
			if !act.Observe {
				return fmt.Errorf("%s: capture is only allowed for observations", context)
			}
			name, symbolic, err := resolveCapture(field.value, fieldContext, current)
			if err != nil {
				return err
			}
			if symbolic {
				continue
			}
			capture = name
		default:
			if comparisonNames[field.key] {
				if !act.Observe {
					return fmt.Errorf("%s: %s is only allowed for observations", context, field.key)
				}
				comparisons++
				if comparisons > 1 {
					return fmt.Errorf("%s: multiple comparisons", context)
				}
				value, symbolic, err := resolveComparison(field.value, fieldContext, current)
				if err != nil {
					return err
				}
				if symbolic {
					continue
				}
				compare = field.key
				limit = value
				continue
			}
			declared, ok := act.Fields[field.key]
			if !ok {
				return fmt.Errorf("%s: unknown field %q", context, field.key)
			}
			supplied[field.key] = true
			value, ref, symbolic, err := resolveField(field.value, fieldContext, current, declared)
			if err != nil {
				return err
			}
			if symbolic {
				continue
			}
			if ref != "" {
				if refs == nil {
					refs = make(map[string]string)
				}
				refs[field.key] = ref
			} else {
				fieldsOut[field.key] = value
			}
		}
	}
	for name, declared := range act.Fields {
		if declared.Required && !supplied[name] {
			return fmt.Errorf("%s: missing required field %q", context, name)
		}
	}
	if capture != "" {
		if c.captures[capture] {
			return fmt.Errorf("%s: duplicate capture %q", context, capture)
		}
	}
	if refs != nil && c.template == nil {
		keys := make([]string, 0, len(refs))
		for key := range refs {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			name := refs[key]
			if !c.captures[name] {
				return fmt.Errorf("%s: capture %q is not available before use", context, name)
			}
		}
		step.Refs = refs
	}
	step.Capture = capture
	step.Compare = compare
	step.Limit = limit
	if err := c.addStep(step, loc); err != nil {
		return err
	}
	if capture != "" {
		c.captures[capture] = true
	}
	return nil
}

func (c *compiler) addStep(step Step, loc stepLocation) error {
	if c.template != nil {
		return nil
	}
	if len(c.steps) >= maxExpandedSteps {
		return fmt.Errorf("scenariotest: expanded steps exceed %d", maxExpandedSteps)
	}
	for _, frame := range loc.frames {
		step.Calls = append(step.Calls, frame.Call)
	}
	c.steps = append(c.steps, step)
	return nil
}

func (c *compiler) expandFunction(fn *functionDef, args map[string]string, callLoc stepLocation, depth int) error {
	if c.template != nil {
		c.template.calls[fn.name] = true
		return nil
	}
	if depth+1 > maxCallDepth {
		return fmt.Errorf("%s: call %s: exceeds maximum call depth %d", callLoc.String(), fn.name, maxCallDepth)
	}
	nextDepth := depth + 1
	current := &callContext{
		params:   fn.paramSet,
		values:   args,
		concrete: true,
	}
	base := append([]callFrame(nil), callLoc.frames...)
	for i, node := range fn.body.Content {
		call := Call{Name: fn.name, Args: args, Source: callLoc.source}
		frames := append(append([]callFrame(nil), base...), callFrame{Call: call, body: i + 1})
		child := stepLocation{number: callLoc.number, frames: frames, source: Source{Library: fn.library}}
		if err := c.compileStepNode(node, child, current, nextDepth); err != nil {
			return err
		}
	}
	return nil
}

func wholeRef(node *yaml.Node, context string) (kind, name string, ok bool, err error) {
	if node == nil || node.Kind != yaml.MappingNode || node.Tag != "!!map" {
		return "", "", false, nil
	}
	fields, err := mappingFields(node, context)
	if err != nil {
		return "", "", false, err
	}
	if len(fields) == 1 && (fields[0].key == "arg" || fields[0].key == "use") {
		key := fields[0].key
		value := fields[0].value
		if value.Kind != yaml.ScalarNode || value.Tag != "!!str" || strings.TrimSpace(value.Value) == "" {
			if key == "arg" {
				return "", "", true, fmt.Errorf("%s: arg must name a parameter", context)
			}
			return "", "", true, fmt.Errorf("%s: use must name a capture", context)
		}
		return key, value.Value, true, nil
	}
	return "", "", false, nil
}

func resolveArgValue(current *callContext, name, context string) (string, bool, error) {
	if current == nil || !current.params[name] {
		return "", false, fmt.Errorf("%s: unknown argument %q", context, name)
	}
	if !current.concrete {
		return "", true, nil
	}
	value, ok := current.values[name]
	if !ok {
		return "", false, fmt.Errorf("%s: unknown argument %q", context, name)
	}
	return value, false, nil
}

func validateCaptureName(name, context string) error {
	if strings.TrimSpace(name) == "" {
		return fmt.Errorf("%s: capture name must be a nonempty string", context)
	}
	return nil
}

func resolveTarget(node *yaml.Node, context string, current *callContext) (string, string, bool, error) {
	kind, name, ok, err := wholeRef(node, context)
	if err != nil {
		return "", "", false, err
	}
	if ok {
		switch kind {
		case "arg":
			value, symbolic, err := resolveArgValue(current, name, context)
			if err != nil {
				return "", "", false, err
			}
			if symbolic {
				return "", "", true, nil
			}
			if strings.TrimSpace(value) == "" {
				return "", "", false, fmt.Errorf("%s must be a nonempty string", context)
			}
			return value, "", false, nil
		case "use":
			if err := validateCaptureName(name, context); err != nil {
				return "", "", false, err
			}
			return "", name, false, nil
		}
	}
	if node.Kind != yaml.ScalarNode || node.Tag != "!!str" || strings.TrimSpace(node.Value) == "" {
		return "", "", false, fmt.Errorf("%s must be a nonempty string", context)
	}
	return node.Value, "", false, nil
}

func resolveField(node *yaml.Node, context string, current *callContext, field Field) (string, string, bool, error) {
	kind, name, ok, err := wholeRef(node, context)
	if err != nil {
		return "", "", false, err
	}
	if ok {
		switch kind {
		case "arg":
			value, symbolic, err := resolveArgValue(current, name, context)
			if err != nil {
				return "", "", false, err
			}
			if symbolic {
				return "", "", true, nil
			}
			if err := field.Validate(value); err != nil {
				return "", "", false, fmt.Errorf("%s: %w", context, err)
			}
			return value, "", false, nil
		case "use":
			if err := validateCaptureName(name, context); err != nil {
				return "", "", false, err
			}
			return "", name, false, nil
		}
	}
	if node.Kind != yaml.ScalarNode || node.Tag != "!!str" {
		return "", "", false, fmt.Errorf("%s must be a string", context)
	}
	if err := field.Validate(node.Value); err != nil {
		return "", "", false, fmt.Errorf("%s: %w", context, err)
	}
	return node.Value, "", false, nil
}

func resolveCallArg(node *yaml.Node, context string, current *callContext) (string, bool, error) {
	kind, name, ok, err := wholeRef(node, context)
	if err != nil {
		return "", false, err
	}
	if ok {
		if kind == "use" {
			return "", false, fmt.Errorf("%s: use is only allowed for a target or field", context)
		}
		return resolveArgValue(current, name, context)
	}
	if node.Kind != yaml.ScalarNode || node.Tag != "!!str" {
		return "", false, fmt.Errorf("%s must be a string", context)
	}
	return node.Value, false, nil
}

func (l Limits) resolveWithin(node *yaml.Node, context string, current *callContext) (time.Duration, bool, error) {
	kind, name, ok, err := wholeRef(node, context)
	if err != nil {
		return 0, false, err
	}
	if ok {
		if kind == "use" {
			return 0, false, fmt.Errorf("%s: within cannot use a capture", context)
		}
		value, symbolic, err := resolveArgValue(current, name, context)
		if err != nil {
			return 0, false, err
		}
		if symbolic {
			return 0, true, nil
		}
		duration, err := l.parseWithinDuration(value, context)
		return duration, false, err
	}
	if node.Kind != yaml.ScalarNode || node.Tag != "!!str" {
		return 0, false, fmt.Errorf("%s: within must be a duration string", context)
	}
	duration, err := l.parseWithinDuration(node.Value, context)
	return duration, false, err
}

func (l Limits) parseWithinDuration(value, context string) (time.Duration, error) {
	duration, err := time.ParseDuration(value)
	if err != nil {
		return 0, fmt.Errorf("%s: invalid within duration %q: %w", context, value, err)
	}
	if duration <= 0 || duration > l.MaxWithin {
		return 0, fmt.Errorf("%s: within must be greater than 0 and at most %s", context, l.MaxWithin)
	}
	return duration, nil
}

func resolveCapture(node *yaml.Node, context string, current *callContext) (string, bool, error) {
	kind, name, ok, err := wholeRef(node, context)
	if err != nil {
		return "", false, err
	}
	if ok {
		if kind == "use" {
			return "", false, fmt.Errorf("%s: capture cannot use a capture", context)
		}
		value, symbolic, err := resolveArgValue(current, name, context)
		if err != nil {
			return "", false, err
		}
		if symbolic {
			return "", true, nil
		}
		if strings.TrimSpace(value) == "" {
			return "", false, fmt.Errorf("%s must be a nonempty string", context)
		}
		return value, false, nil
	}
	if node.Kind != yaml.ScalarNode || node.Tag != "!!str" || strings.TrimSpace(node.Value) == "" {
		return "", false, fmt.Errorf("%s must be a nonempty string", context)
	}
	return node.Value, false, nil
}

func resolveComparison(node *yaml.Node, context string, current *callContext) (string, bool, error) {
	kind, name, ok, err := wholeRef(node, context)
	if err != nil {
		return "", false, err
	}
	if ok {
		if kind == "use" {
			return "", false, fmt.Errorf("%s: comparison cannot use a capture", context)
		}
		value, symbolic, err := resolveArgValue(current, name, context)
		if err != nil {
			return "", false, err
		}
		if symbolic {
			return "", true, nil
		}
		if !decimal(value) {
			return "", false, fmt.Errorf("%s: comparison must be a decimal", context)
		}
		return value, false, nil
	}
	if node.Kind != yaml.ScalarNode {
		return "", false, fmt.Errorf("%s: comparison must be a decimal", context)
	}
	switch node.Tag {
	case "!!str", "!!int", "!!float":
		if !decimal(node.Value) {
			return "", false, fmt.Errorf("%s: comparison must be a decimal", context)
		}
		return node.Value, false, nil
	default:
		return "", false, fmt.Errorf("%s: comparison must be a decimal", context)
	}
}

func parseCallArgs(callee *functionDef, legacy bool, node *yaml.Node, context string, current *callContext) (map[string]string, error) {
	args := make(map[string]string, len(callee.params))
	if node == nil && !legacy {
		return nil, fmt.Errorf("%s: arguments must be a mapping", context)
	}
	if node != nil {
		if node.Kind != yaml.MappingNode || node.Tag != "!!map" {
			return nil, fmt.Errorf("%s: arguments must be a mapping", context)
		}
		fields, err := mappingFields(node, context)
		if err != nil {
			return nil, err
		}
		for _, arg := range fields {
			if !callee.paramSet[arg.key] {
				return nil, fmt.Errorf("%s: unknown argument %q", context, arg.key)
			}
			value, _, err := resolveCallArg(arg.value, context+": "+arg.key, current)
			if err != nil {
				return nil, err
			}
			args[arg.key] = value
		}
	}
	for _, param := range callee.params {
		if _, ok := args[param]; !ok {
			return nil, fmt.Errorf("%s: missing argument %q", context, param)
		}
	}
	return args, nil
}
