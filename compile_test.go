package scenariotest

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func compileVocabulary() Vocabulary {
	role := func(value string) error {
		if value != "button" && value != "textfield" {
			return fmt.Errorf("unknown role %q", value)
		}
		return nil
	}
	return Vocabulary{
		"click": {
			Fields: map[string]Field{"role": {Check: role}},
		},
		"expect": {
			Observe: true,
			Fields: map[string]Field{
				"role":  {Check: role},
				"value": {AllowEmpty: true},
			},
		},
		"type": {
			Fields: map[string]Field{
				"role": {Check: role},
				"text": {Required: true},
			},
		},
		"observe": {
			Observe: true,
		},
		"driver.open": {
			Fields: map[string]Field{"title": {Required: true}},
		},
	}
}

func TestCompileLegacyExampleAndOrigin(t *testing.T) {
	document := []byte(`
functions:
  openSession:
    params: [title, draft]
    steps:
      - click: {arg: title}
        role: button
      - expect: Prompt
        role: textfield
        value: {arg: draft}
steps:
  - inspect: true
  - call: openSession
    with: {title: Fix the build, draft: ""}
`)
	steps, err := Compile(compileVocabulary(), document)
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	if len(steps) != 3 {
		t.Fatalf("len(steps) = %d, want 3: %#v", len(steps), steps)
	}
	if steps[0].Action != "inspect" || steps[0].Within != 0 || steps[0].Origin != "" {
		t.Fatalf("inspect step = %#v", steps[0])
	}
	click := steps[1]
	if click.Action != "click" || click.Target != "Fix the build" || click.Fields["role"] != "button" ||
		click.Within != time.Second || click.Origin != "step 2 call openSession body 1" {
		t.Fatalf("click step = %#v", click)
	}
	expect := steps[2]
	if expect.Action != "expect" || expect.Target != "Prompt" || expect.Fields["role"] != "textfield" ||
		expect.Fields["value"] != "" || expect.Within != time.Second ||
		expect.Origin != "step 2 call openSession body 2" {
		t.Fatalf("expect step = %#v", expect)
	}
}

func TestCompileDirectCallsZeroArgsAndLibraries(t *testing.T) {
	library := []byte(`
functions:
  session.open:
    params: [title]
    steps:
      - click: {arg: title}
        role: button
  noop:
    params: []
    steps:
      - inspect: true
`)
	document := []byte(`
steps:
  - session.open: {title: First}
  - session.open: {title: "Second title"}
  - noop: {}
`)
	steps, err := Compile(compileVocabulary(), document, library)
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	if len(steps) != 3 {
		t.Fatalf("len(steps) = %d: %#v", len(steps), steps)
	}
	if steps[0].Action != "click" || steps[0].Target != "First" ||
		steps[0].Fields["role"] != "button" || steps[0].Origin != "step 1 call session.open body 1" {
		t.Fatalf("step 0 = %#v", steps[0])
	}
	if steps[1].Target != "Second title" || steps[1].Origin != "step 2 call session.open body 1" {
		t.Fatalf("step 1 = %#v", steps[1])
	}
	if steps[2].Action != "inspect" || steps[2].Origin != "step 3 call noop body 1" {
		t.Fatalf("step 2 = %#v", steps[2])
	}
}

func TestCompileDottedVerbLiteral(t *testing.T) {
	steps, err := Compile(compileVocabulary(), []byte("steps:\n  - driver.open: Root\n    title: T\n"))
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	if len(steps) != 1 || steps[0].Action != "driver.open" || steps[0].Target != "Root" || steps[0].Fields["title"] != "T" {
		t.Fatalf("steps = %#v", steps)
	}
}

func TestCompileBareLibraryMapping(t *testing.T) {
	library := []byte(`
ping:
  params: []
  steps:
    - click: Ping
`)
	steps, err := Compile(compileVocabulary(), []byte("steps:\n  - ping: {}\n"), library)
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	if len(steps) != 1 || steps[0].Target != "Ping" || steps[0].Origin != "step 1 call ping body 1" {
		t.Fatalf("steps = %#v", steps)
	}
}

func TestCompileNestedForwardingAndWithinArgument(t *testing.T) {
	document := []byte(`
functions:
  leaf:
    params: [label]
    steps:
      - click: {arg: label}
        role: button
  middle:
    params: [label]
    steps:
      - leaf: {label: {arg: label}}
  outer:
    params: [label]
    steps:
      - call: middle
        with: {label: {arg: label}}
  timed:
    params: [wait]
    steps:
      - click: Timed
        within: {arg: wait}
steps:
  - outer: {label: Nested}
  - timed: {wait: 2s}
`)
	steps, err := Compile(compileVocabulary(), document)
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	if len(steps) != 2 {
		t.Fatalf("len(steps) = %d: %#v", len(steps), steps)
	}
	wantOrigin := "step 1 call outer body 1 call middle body 1 call leaf body 1"
	if steps[0].Target != "Nested" || steps[0].Origin != wantOrigin {
		t.Fatalf("nested step = %#v, want origin %q", steps[0], wantOrigin)
	}
	if steps[1].Target != "Timed" || steps[1].Within != 2*time.Second {
		t.Fatalf("timed step = %#v", steps[1])
	}
}

func TestCompileUnusedDefinitionsAreValidated(t *testing.T) {
	cases := map[string]string{
		"unknown action": `
functions:
  unused:
    params: []
    steps: [{bogus: A}]
steps: [{inspect: true}]
`,
		"unknown role": `
functions:
  unused:
    params: []
    steps: [{click: A, role: nope}]
steps: [{inspect: true}]
`,
		"unknown arg": `
functions:
  unused:
    params: [x]
    steps: [{click: {arg: y}}]
steps: [{inspect: true}]
`,
		"missing required field": `
functions:
  unused:
    params: []
    steps: [{type: A}]
steps: [{inspect: true}]
`,
		"unknown nested function": `
functions:
  unused:
    params: []
    steps: [{missing: {}}]
steps: [{inspect: true}]
`,
		"cycle": `
functions:
  a:
    params: []
    steps: [{call: b}]
  b:
    params: []
    steps: [{call: a}]
steps: [{inspect: true}]
`,
		"self cycle": `
functions:
  a:
    params: []
    steps: [{a: {}}]
steps: [{inspect: true}]
`,
		"bad library definition": `
functions: {}
steps: [{inspect: true}]
`,
	}
	for name, document := range cases {
		t.Run(name, func(t *testing.T) {
			var libs [][]byte
			if name == "bad library definition" {
				libs = append(libs, []byte("functions:\n  bad:\n    params: []\n    steps: [{unknown: A}]\n"))
			}
			if _, err := Compile(compileVocabulary(), []byte(document), libs...); err == nil {
				t.Fatal("Compile succeeded, want error")
			}
		})
	}
}

func TestCompileFunctionNameRestrictionsAndLibraryCollisions(t *testing.T) {
	invalidNames := []string{"steps", "functions", "params", "call", "with", "arg", "use", "within", "inspect", "capture", "gt", "ge", "lt", "le", "click"}
	for _, name := range invalidNames {
		t.Run(name, func(t *testing.T) {
			document := fmt.Sprintf("functions:\n  %s:\n    params: []\n    steps: [{inspect: true}]\nsteps: [{inspect: true}]\n", name)
			if _, err := Compile(compileVocabulary(), []byte(document)); err == nil {
				t.Fatalf("function %q accepted, want error", name)
			}
		})
	}
	validDoc := []byte("steps: [{inspect: true}]\n")
	f := []byte("functions:\n  shared:\n    params: []\n    steps: [{inspect: true}]\n")
	if _, err := Compile(compileVocabulary(), validDoc, f, f); err == nil {
		t.Fatal("library collision accepted")
	}
	docWithFunction := []byte("functions:\n  shared:\n    params: []\n    steps: [{inspect: true}]\nsteps: [{inspect: true}]\n")
	if _, err := Compile(compileVocabulary(), docWithFunction, f); err == nil {
		t.Fatal("document/library collision accepted")
	}
	withSteps := []byte("functions:\n  x:\n    params: []\n    steps: [{inspect: true}]\nsteps: [{inspect: true}]\n")
	if _, err := Compile(compileVocabulary(), validDoc, withSteps); err == nil {
		t.Fatal("library with steps accepted")
	}
}

func TestCompileExpansionBoundsAndDepth(t *testing.T) {
	buildBound := func(calls int) string {
		body := strings.Repeat("      - click: A\n", 256)
		var top strings.Builder
		for i := 0; i < calls; i++ {
			top.WriteString("  - call: f\n")
		}
		return "functions:\n  f:\n    params: []\n    steps:\n" + body + "steps:\n" + top.String()
	}
	steps, err := Compile(compileVocabulary(), []byte(buildBound(2)))
	if err != nil {
		t.Fatalf("512 expanded steps refused: %v", err)
	}
	if len(steps) != 512 {
		t.Fatalf("len(steps) = %d, want 512", len(steps))
	}
	if _, err := Compile(compileVocabulary(), []byte(buildBound(3))); err == nil {
		t.Fatal("513 expanded steps accepted")
	}
	plain := "steps:\n" + strings.Repeat("  - inspect: true\n", 513)
	if _, err := Compile(compileVocabulary(), []byte(plain)); err == nil {
		t.Fatal("513 plain steps accepted")
	}

	buildDepth := func(depth int) string {
		var body strings.Builder
		for i := 1; i <= depth; i++ {
			fmt.Fprintf(&body, "  f%d:\n    params: []\n    steps:\n", i)
			if i == depth {
				body.WriteString("      - click: A\n")
			} else {
				fmt.Fprintf(&body, "      - call: f%d\n", i+1)
			}
		}
		return "functions:\n" + body.String() + "steps:\n  - call: f1\n"
	}
	if _, err := Compile(compileVocabulary(), []byte(buildDepth(16))); err != nil {
		t.Fatalf("depth 16 refused: %v", err)
	}
	if _, err := Compile(compileVocabulary(), []byte(buildDepth(17))); err == nil {
		t.Fatal("depth 17 accepted")
	}
}

func TestCompileObservationsCapturesAndRefs(t *testing.T) {
	document := []byte(`
steps:
  - observe: sessions
    capture: target
    gt: 2
  - observe: sessions
    capture: role
    ge: "2.5"
  - click: {use: target}
    role: {use: role}
  - expect: {use: target}
    value: ""
    lt: -1.5
  - expect: Fixed
    le: 10
  - observe: plain
`)
	steps, err := Compile(compileVocabulary(), document)
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	if len(steps) != 6 {
		t.Fatalf("len(steps) = %d", len(steps))
	}
	if steps[0].Capture != "target" || steps[0].Compare != "gt" || steps[0].Limit != "2" {
		t.Fatalf("step 0 = %#v", steps[0])
	}
	if steps[1].Capture != "role" || steps[1].Compare != "ge" || steps[1].Limit != "2.5" {
		t.Fatalf("step 1 = %#v", steps[1])
	}
	click := steps[2]
	if click.Target != "" || click.Refs["click"] != "target" || click.Refs["role"] != "role" {
		t.Fatalf("click refs = %#v", click)
	}
	if _, ok := click.Fields["role"]; ok {
		t.Fatalf("dynamic field was stored as a literal: %#v", click.Fields)
	}
	expect := steps[3]
	if expect.Target != "" || expect.Refs["expect"] != "target" || expect.Compare != "lt" || expect.Limit != "-1.5" {
		t.Fatalf("expect refs = %#v", expect)
	}
	if expect.Fields["value"] != "" {
		t.Fatalf("literal empty value missing: %#v", expect.Fields)
	}
	if steps[4].Compare != "le" || steps[4].Limit != "10" {
		t.Fatalf("step 4 = %#v", steps[4])
	}
	if steps[5].Capture != "" || steps[5].Compare != "" || steps[5].Limit != "" {
		t.Fatalf("step 5 = %#v", steps[5])
	}
}

func TestCompileCaptureProgressionAcrossFunctionCall(t *testing.T) {
	document := []byte(`
functions:
  useCaptured:
    params: []
    steps:
      - click: {use: id}
        role: button
steps:
  - observe: sessions
    capture: id
  - useCaptured: {}
`)
	steps, err := Compile(compileVocabulary(), document)
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	if len(steps) != 2 || steps[1].Refs["click"] != "id" {
		t.Fatalf("steps = %#v", steps)
	}
}

func TestCompileObservationValidation(t *testing.T) {
	cases := map[string]string{
		"forward use": `
steps:
  - click: {use: later}
  - observe: sessions
    capture: later
`,
		"duplicate capture": `
steps:
  - observe: a
    capture: x
  - observe: b
    capture: x
`,
		"use same step capture": `
steps:
  - observe: {use: x}
    capture: x
`,
		"capture on non-observation": `
steps:
  - click: A
    capture: x
`,
		"compare on non-observation": `
steps:
  - click: A
    gt: 1
`,
		"multiple comparisons": `
steps:
  - observe: a
    gt: 1
    lt: 2
`,
		"non decimal string":     "steps:\n  - observe: a\n    gt: nope\n",
		"non decimal scientific": "steps:\n  - observe: a\n    gt: 1e3\n",
		"non decimal bool":       "steps:\n  - observe: a\n    gt: true\n",
		"use in within": `
steps:
  - observe: a
    capture: wait
  - click: A
    within: {use: wait}
`,
		"use in capture": `
steps:
  - observe: a
    capture: first
  - observe: b
    capture: {use: first}
`,
		"use in compare": `
steps:
  - observe: a
    capture: n
  - observe: b
    gt: {use: n}
`,
		"use in call argument": `
functions:
  f:
    params: [x]
    steps: [{click: {arg: x}}]
steps:
  - observe: a
    capture: n
  - call: f
    with: {x: {use: n}}
`,
		"arg top level": `
functions:
  f:
    params: [x]
    steps: [{click: {arg: x}}]
steps:
  - call: f
    with: {x: {arg: y}}
`,
	}
	for name, document := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := Compile(compileVocabulary(), []byte(document)); err == nil {
				t.Fatal("Compile succeeded, want error")
			}
		})
	}
}

func TestCompileStrictLegacyValidation(t *testing.T) {
	cases := map[string]string{
		"empty":               "",
		"comment":             "# nothing",
		"null":                "null",
		"scalar":              "hello",
		"empty mapping":       "{}",
		"multiple docs":       "click: A\n---\nclick: B",
		"alias":               "steps:\n  - click: &a Apply\n  - click: *a\n",
		"duplicate field":     "click: A\nclick: A\n",
		"unknown field":       "click: A\nlabel: B\n",
		"mixed root":          "steps: [{click: A}]\nother: B\n",
		"empty steps":         "steps: []",
		"steps not sequence":  "steps: {click: A}",
		"no action":           "role: button",
		"multiple actions":    "click: A\nexpect: B",
		"empty label":         "click: \"\"",
		"empty role":          "click: A\nrole: \"\"",
		"text on click":       "click: A\ntext: hi",
		"type no text":        "type: A",
		"type empty text":     "type: A\ntext: \"\"",
		"inspect false":       "inspect: false",
		"inspect extra":       "inspect: true\nrole: button",
		"inspect string":      "inspect: \"true\"",
		"within zero":         "click: A\nwithin: 0s",
		"within negative":     "click: A\nwithin: -1s",
		"within too long":     "click: A\nwithin: 5s1ms",
		"within number":       "click: A\nwithin: 2",
		"within invalid":      "click: A\nwithin: soon",
		"non-string key":      "1: A",
		"bad step":            "steps:\n  - click: A\n  - bogus: B\n",
		"bad role":            "click: A\nrole: unknown",
		"functions alone":     "functions: {f: {params: [], steps: [{click: A}]}}\n",
		"unknown function":    "steps: [{call: nope}]\n",
		"call combined":       "functions: {f: {params: [], steps: [{click: A}]}}\nsteps: [{call: f, click: B}]\n",
		"duplicate param":     "functions: {f: {params: [x, x], steps: [{click: A}]}}\nsteps: [{inspect: true}]\n",
		"empty function body": "functions: {f: {params: [], steps: []}}\nsteps: [{inspect: true}]\n",
		"missing params":      "functions: {f: {steps: [{click: A}]}}\nsteps: [{inspect: true}]\n",
		"missing steps":       "functions: {f: {params: []}}\nsteps: [{inspect: true}]\n",
	}
	for name, document := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := Compile(compileVocabulary(), []byte(document)); err == nil {
				t.Fatal("Compile succeeded, want error")
			}
		})
	}
}
