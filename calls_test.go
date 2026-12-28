package scenariotest_test

import (
	"context"
	"strings"
	"testing"

	"code.internetisalie.net/scenariotest"
)

func TestDottedCalls(t *testing.T) {
	if _, err := scenariotest.Compile(jobs, []byte("job.clsoe: {}")); err == nil || !strings.Contains(err.Error(), "job.clsoe") {
		t.Fatalf("missing misspelled function in diagnostic: %v", err)
	}
	const defs = `functions:
  job.finish:
    params: [id]
    steps:
      - job.close: {arg: id}
  job.finish.default:
    params: []
    steps:
      - job.finish: {id: "A: #2"}
`
	for _, doc := range []string{
		"job.finish: {id: 'A: #2'}",
		"job.finish:\n  id: 'A: #2'",
		"steps: [{job.finish.default: {}}]",
		"steps: [{call: job.finish, with: {id: 'A: #2'}}]",
	} {
		q := new(queue)
		if _, err := scenariotest.Run(context.Background(), q, jobs, []byte(doc), []byte(defs)); err != nil || q.calls != 1 || q.closed != "A: #2" {
			t.Errorf("%s: %v, driver %+v", doc, err, q)
		}
	}
}

func TestLibraryPreflight(t *testing.T) {
	const def = "functions: {job.finish: {params: [], steps: [{job.close: A}]}}"
	for name, lib := range map[string]string{
		"duplicate":       def,
		"action":          strings.Replace(def, "job.finish", "job.close", 1),
		"reserved":        strings.Replace(def, "job.finish", "inspect", 1),
		"unused cycle":    "functions: {a: {params: [], steps: [{b: {}}]}, b: {params: [], steps: [{a: {}}]}}",
		"top level steps": "steps: [{job.submit: B}]",
		"multiple docs":   "functions: {}\n---\nfunctions: {}",
	} {
		t.Run(name, func(t *testing.T) {
			q := new(queue)
			_, err := scenariotest.Run(context.Background(), q, jobs, []byte("steps: [{job.submit: A}, {job.finish: {}}]"), []byte(def), []byte(lib))
			if err == nil || q.calls != 0 {
				t.Fatalf("expected rejection before input: %v, driver %+v", err, q)
			}
		})
	}
}

func TestOptionNameAndFunctionName(t *testing.T) {
	const lib = `functions:
  unit:
    params: []
    steps: [{job.progress: job, unit: bytes}]
`
	plan, err := scenariotest.Compile(jobs, []byte("unit: {}"), []byte(lib))
	if err != nil || len(plan) != 1 || plan[0].Fields["unit"] != "bytes" {
		t.Fatalf("option lost to a function: %+v, %v", plan, err)
	}
	for _, v := range []scenariotest.Vocabulary{
		{"inspect": {}},
		{"watch": {Fields: map[string]scenariotest.Field{"within": {}}}},
		{"watch": {Fields: map[string]scenariotest.Field{"submit": {}}}, "submit": {}},
	} {
		if _, err := scenariotest.Compile(v, []byte("inspect: true")); err == nil {
			t.Errorf("ambiguous vocabulary accepted: %v", v)
		}
	}
}
