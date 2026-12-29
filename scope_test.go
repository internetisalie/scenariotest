package scenariotest_test

import (
	"strings"
	"testing"

	"code.internetisalie.net/scenariotest"
)

func TestBoundCallsKeepCapturesPrivate(t *testing.T) {
	const doc = `functions:
  source:
    params: []
    steps: [{read: seed, capture: actual}]
    outputs: {value: RESULT}
  consume:
    params: [x]
    steps: [{read: {arg: x}, capture: hidden}]
steps:
  - {source: {}, id: first}
  - consume: {x: $first.value}
`
	v := scenariotest.Vocabulary{"read": {Observe: true}, "send": {}}
	for _, result := range []string{"fixed", "$actual"} {
		t.Run(result, func(t *testing.T) {
			base := strings.Replace(doc, "RESULT", result, 1)
			if _, err := scenariotest.Compile(v, []byte(base+"  - call: consume\n    with: {x: $first.value}")); err != nil {
				t.Errorf("independent calls: %v", err)
			}
			_, err := scenariotest.Compile(v, []byte(base+"  - send: {use: hidden}"))
			if err == nil || !strings.Contains(err.Error(), "hidden") {
				t.Errorf("expected private capture rejection, got %v", err)
			}
		})
	}
}

func TestEscapedDollarPreservesLegacyCaptures(t *testing.T) {
	const doc = `functions:
  load:
    params: []
    steps: [{read: "$$price", capture: saved}]
steps: [{load: {}}, {send: {use: saved}}]`
	v := scenariotest.Vocabulary{"read": {Observe: true}, "send": {}}
	steps, err := scenariotest.Compile(v, []byte(doc))
	if err != nil || len(steps) != 2 || steps[0].Target != "$price" || steps[1].Refs["send"] != "saved" {
		t.Fatalf("legacy capture: %+v, %v", steps, err)
	}
}

func TestOutputNamesInDriverFields(t *testing.T) {
	v := scenariotest.Vocabulary{
		"send":   {Fields: map[string]scenariotest.Field{"outputs": {}}},
		"lookup": {Named: true, Fields: map[string]scenariotest.Field{"id": {}}},
	}
	steps, err := scenariotest.Compile(v, []byte(`steps:
  - send: report
    outputs: log
  - lookup: {id: account}
    id: query`))
	if err != nil || len(steps) != 2 || steps[0].Fields["outputs"] != "log" || steps[1].Fields["id"] != "account" {
		t.Fatalf("driver fields: %+v, %v", steps, err)
	}
}

func TestDifferenceCaptureNamesAreStatic(t *testing.T) {
	const doc = `functions:
  verify:
    params: [x]
    steps:
      - read: opening
        capture: "1"
      - read: closing
        capture: last
      - difference: {from: {arg: x}, to: last, equals: 2}
steps:
  - read: amount
    capture: amount
  - verify: {x: $amount}`
	v := scenariotest.Vocabulary{"read": {Observe: true}}
	if _, err := scenariotest.Compile(v, []byte(doc)); err == nil || !strings.Contains(err.Error(), "static") {
		t.Errorf("dynamic capture name should fail preflight: %v", err)
	}
	for _, valid := range []string{
		strings.Replace(doc, "{arg: x}", "$x", 1),
		strings.Replace(doc, "$amount", `"1"`, 1),
	} {
		if _, err := scenariotest.Compile(v, []byte(valid)); err != nil {
			t.Error(err)
		}
	}
}
