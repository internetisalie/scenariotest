package scenariotest_test

import (
	"context"
	"fmt"
	"strconv"

	"code.internetisalie.net/scenariotest"
)

type counters map[string]int

func (c counters) Try(_ context.Context, step scenariotest.Step) (bool, string, error) {
	switch step.Action {
	case "increment":
		c[step.Target]++
		return true, "", nil
	case "count":
		return true, strconv.Itoa(c[step.Target]), nil
	default:
		return false, "", fmt.Errorf("unknown action %q", step.Action)
	}
}

func (c counters) Dump() string { return fmt.Sprint(c) }

func ExampleRun() {
	driver := counters{}
	verbs := scenariotest.Vocabulary{
		"increment": {},
		"count":     {Observe: true},
	}
	doc := []byte(`steps:
  - increment: orders
  - count: orders
    ge: 1
  - inspect: true
`)
	output, err := scenariotest.Run(context.Background(), driver, verbs, doc)
	if err != nil {
		panic(err)
	}
	fmt.Println(output)
	// Output: map[orders:1]
}
