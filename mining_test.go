package scenariotest_test

import (
	"context"
	"errors"
	"maps"
	"os"
	"testing"
	"time"

	"code.internetisalie.net/scenariotest"
)

func required(names ...string) map[string]scenariotest.Field {
	fields := make(map[string]scenariotest.Field)
	for _, name := range names {
		fields[name] = scenariotest.Field{Required: true}
	}
	return fields
}

var mining = scenariotest.Vocabulary{
	"pilot.location":        {Observe: true, Outputs: []string{"station"}},
	"pilot.undock":          {},
	"pilot.travel":          {Fields: required("destination")},
	"mining.findAsteroid":   {Observe: true, Fields: required("ore"), Outputs: []string{"id"}},
	"mining.activateLaser":  {Fields: required("target")},
	"pilot.awaitFullHold":   {Observe: true},
	"pilot.cargo":           {Observe: true, Outputs: []string{"item", "quantity"}},
	"pilot.dock":            {Fields: required("station")},
	"wallet.read":           {Observe: true, Outputs: []string{"balance"}},
	"market.quote":          {Fields: required("station", "quantity"), Outputs: []string{"id"}},
	"market.sell":           {Fields: required("quote"), Outputs: []string{"revenue", "tax", "proceeds"}},
	"pilot.assertEmptyHold": {Observe: true},
	"report.compareTrips":   {Named: true, Fields: required("first", "second")},
	"report.summary":        {Named: true, Fields: required("aliceQuantity", "aliceProfit", "bobQuantity", "bobProfit")},
}

type values = map[string]string

type exchange struct {
	action, target  string
	fields, outputs values
}

// Script the driver boundary so a replayed sale or a stale binding fails at
// the first unexpected request. Built-ins never reach this driver.
type tripDriver struct {
	t    *testing.T
	next []exchange
}

func (d *tripDriver) Dump() string { return "mining fixture" }

func (d *tripDriver) request(s scenariotest.Step, namedResults bool) values {
	d.t.Helper()
	if len(d.next) == 0 {
		d.t.Fatalf("unexpected call: %s", s.Action)
	}
	w := d.next[0]
	d.next = d.next[1:]
	if s.Action != w.action || s.Target != w.target || !maps.Equal(s.Fields, w.fields) || namedResults != (w.outputs != nil) {
		d.t.Fatalf("got %s %q %v (TryOutputs=%t), want %+v", s.Action, s.Target, s.Fields, namedResults, w)
	}
	return w.outputs
}

func (d *tripDriver) Try(_ context.Context, s scenariotest.Step) (bool, string, error) {
	d.request(s, false)
	return true, "", nil
}

func (d *tripDriver) TryOutputs(_ context.Context, s scenariotest.Step) (bool, string, values, error) {
	return true, "", d.request(s, true), nil
}

func TestMiningTrips(t *testing.T) {
	doc, err := os.ReadFile("testdata/mining.yaml")
	if err != nil {
		t.Fatal(err)
	}
	limits := scenariotest.Limits{MaxWithin: 5 * time.Minute}
	for _, closing := range []string{"59.50", "59.49"} {
		t.Run(closing, func(t *testing.T) {
			d := &tripDriver{t, []exchange{
				{"pilot.location", "Alice", nil, values{"station": "A"}},
				{"pilot.undock", "Alice", nil, nil},
				{"pilot.travel", "Alice", values{"destination": "Jita"}, nil},
				{"mining.findAsteroid", "Alice", values{"ore": "Veldspar"}, values{"id": "rock-1"}},
				{"mining.activateLaser", "Alice", values{"target": "rock-1"}, nil},
				{"pilot.awaitFullHold", "Alice", nil, nil},
				{"pilot.cargo", "Alice", nil, values{"item": "lot-1", "quantity": "30"}},
				{"pilot.dock", "Alice", values{"station": "A"}, nil},
				{"wallet.read", "Alice", nil, values{"balance": "100"}},
				{"market.quote", "lot-1", values{"station": "A", "quantity": "30"}, values{"id": "q1"}},
				{"market.sell", "Alice", values{"quote": "q1"}, values{"revenue": "60", "tax": "3", "proceeds": "57"}},
				{"wallet.read", "Alice", nil, values{"balance": "157"}},
				{"pilot.assertEmptyHold", "Alice", nil, nil},
				{"pilot.location", "Bob", nil, values{"station": "B"}},
				{"pilot.undock", "Bob", nil, nil},
				{"pilot.travel", "Bob", values{"destination": "Amarr"}, nil},
				{"mining.findAsteroid", "Bob", values{"ore": "Scordite"}, values{"id": "rock-2"}},
				{"mining.activateLaser", "Bob", values{"target": "rock-2"}, nil},
				{"pilot.awaitFullHold", "Bob", nil, nil},
				{"pilot.cargo", "Bob", nil, values{"item": "lot-2", "quantity": "10"}},
				{"pilot.dock", "Bob", values{"station": "B"}, nil},
				{"wallet.read", "Bob", nil, values{"balance": "50"}},
				{"market.quote", "lot-2", values{"station": "B", "quantity": "10"}, values{"id": "q2"}},
				{"market.sell", "Bob", values{"quote": "q2"}, values{"revenue": "10", "tax": "0.50", "proceeds": "9.50"}},
				{"wallet.read", "Bob", nil, values{"balance": closing}},
				{"pilot.assertEmptyHold", "Bob", nil, nil},
				{"report.compareTrips", "", values{"first": "57", "second": "9.50"}, nil},
				{"report.summary", "", values{"aliceQuantity": "30", "aliceProfit": "57", "bobQuantity": "10", "bobProfit": "9.50"}, nil},
			}}
			_, err := limits.Run(t.Context(), d, mining, doc)
			if closing == "59.50" {
				if err != nil || len(d.next) != 0 {
					t.Fatalf("%d calls left: %v", len(d.next), err)
				}
				return
			}
			var f *scenariotest.Failure
			if !errors.As(err, &f) || f.Kind != scenariotest.DifferenceError || f.Number != 27 || len(d.next) != 3 ||
				f.Difference == nil || *f.Difference != (scenariotest.Difference{From: "50", To: "59.49", Expected: "9.50"}) {
				t.Fatalf("expected Bob's balance mismatch: %+v", f)
			}
			if len(f.Step.Calls) != 2 || f.Step.Calls[0].Name != "pilot.miningTrip" ||
				f.Step.Calls[1].Name != "pilot.sell" || !maps.Equal(f.Step.Calls[1].Args, values{
				"pilot": "Bob", "item": "lot-2", "station": "B", "quantity": "10",
			}) {
				t.Fatalf("unresolved sale: %+v", f.Step.Calls)
			}
		})
	}
}
