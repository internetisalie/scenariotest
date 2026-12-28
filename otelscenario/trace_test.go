package otelscenario

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"code.internetisalie.net/scenariotest"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/log"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

type driver struct {
	tries     int
	correlate bool
}

func (d *driver) Try(ctx context.Context, s scenariotest.Step) (bool, string, error) {
	if d.correlate {
		trace.SpanFromContext(ctx).SetAttributes(attribute.String("job.id", "job-99"))
	}
	if s.Target == "latest" {
		return true, "worker-7", nil
	}
	d.tries++
	return true, fmt.Sprint(d.tries), nil
}

func (*driver) Advance(time.Duration)                {}
func (*driver) Dump() string                         { return "queue snapshot" }
func (*driver) FailureNote(scenariotest.Step) string { return "queue stalled" }

func scenario(t *testing.T, ctx context.Context, config Config) {
	t.Helper()
	hook, err := New(config)
	if err != nil {
		t.Fatal(err)
	}
	v := scenariotest.Vocabulary{"read": {Observe: true, Fields: map[string]scenariotest.Field{"pool": {}}}}
	r := scenariotest.Runner{Trace: hook}
	doc := []byte(`functions:
  outer:
    params: [ticket, name]
    steps:
      - inner: {queue: {arg: name}}
  inner:
    params: [queue]
    steps:
      - read: latest
        capture: worker
      - read: {use: worker}
        pool: {arg: queue}
        ge: 5
        within: 16ms
steps:
  - outer: {ticket: issue-123, name: priority}`)
	_, err = r.Run(ctx, &driver{correlate: !config.SummaryOnly}, v, doc)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("want timeout: %v", err)
	}
}

func attr(attrs []attribute.KeyValue, key string) string {
	for _, a := range attrs {
		if string(a.Key) == key {
			return a.Value.Emit()
		}
	}
	return ""
}

func TestTraceAlone(t *testing.T) {
	rec := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec))
	tr := tp.Tracer("test")
	ctx, parent := tr.Start(t.Context(), "consumer")
	defer parent.End()
	scenario(t, ctx, Config{Tracer: tr})
	spans := rec.Ended()
	if len(spans) != 3 {
		t.Fatalf("spans: %d", len(spans))
	}
	first, step, run := spans[0], spans[1], spans[2]
	if run.Parent().SpanID() != parent.SpanContext().SpanID() || step.Parent().SpanID() != run.SpanContext().SpanID() ||
		first.Parent().SpanID() != run.SpanContext().SpanID() || step.Status().Code != codes.Error ||
		first.Status().Code == codes.Error || run.Status().Code != codes.Error || attr(first.Attributes(), "scenario.capture") != "worker" {
		t.Fatal("incorrect hierarchy, status or capture")
	}
	for key, want := range map[string]string{
		"job.id": "job-99", "scenario.action": "read", "scenario.target": "worker-7", "scenario.ref.read": "worker",
		"scenario.call.1.name": "outer", "scenario.call.1.arg.ticket": "issue-123", "scenario.call.2.name": "inner",
		"scenario.call.2.arg.queue": "priority", "scenario.field.pool": "priority", "scenario.attempts": "2",
		"scenario.observed": "2", "scenario.limit": "5", "scenario.compare": "ge", "scenario.outcome": "timeout",
		"scenario.line": "11", "scenario.note": "queue stalled", "scenario.state": "queue snapshot",
	} {
		if got := attr(step.Attributes(), key); got != want {
			t.Errorf("%s=%q, want %q", key, got, want)
		}
	}
	events := step.Events()
	if len(events) != 3 || events[0].Name != "scenario.try" || attr(events[0].Attributes, "scenario.observed") != "1" ||
		attr(events[1].Attributes, "scenario.observed") != "2" || events[2].Name != "exception" ||
		!strings.Contains(attr(step.Attributes(), "error.message"), "timed out") {
		t.Fatalf("lost attempts or failure: %+v", events)
	}
}

type collector struct{ logs []sdklog.Record }

func (c *collector) Export(_ context.Context, records []sdklog.Record) error {
	for i := range records {
		c.logs = append(c.logs, records[i].Clone())
	}
	return nil
}
func (*collector) ForceFlush(context.Context) error { return nil }
func (*collector) Shutdown(context.Context) error   { return nil }

func TestSummaryAndMetrics(t *testing.T) {
	rec := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec))
	collector := &collector{}
	lp := sdklog.NewLoggerProvider(sdklog.WithProcessor(sdklog.NewSimpleProcessor(collector)))
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	scenario(t, t.Context(), Config{Tracer: tp.Tracer("test"), Logger: lp.Logger("test"), Meter: mp.Meter("test"), SummaryOnly: true})
	spans := rec.Ended()
	if len(spans) != 3 || len(collector.logs) != 3 {
		t.Fatal("expected three spans and three logs")
	}
	for i, span := range spans {
		entry := &collector.logs[i]
		if entry.SpanID() != span.SpanContext().SpanID() || entry.TraceID() != span.SpanContext().TraceID() || len(span.Events()) != 0 {
			t.Fatal("unexpected event or uncorrelated log")
		}
		text := fmt.Sprint(span.Attributes(), span.Status(), entry.Body())
		entry.WalkAttributes(func(a attribute.KeyValue) bool { text += fmt.Sprint(a); return true })
		for _, s := range []string{"worker-7", "issue-123", "priority", "queue stalled", "snapshot", "timed out"} {
			if strings.Contains(text, s) {
				t.Errorf("unexpected %q in summary %s", s, text)
			}
		}
	}
	if collector.logs[0].Severity() != log.SeverityInfo || collector.logs[1].Severity() != log.SeverityError {
		t.Fatal("unexpected severity")
	}
	var data metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &data); err != nil {
		t.Fatal(err)
	}
	counts := map[string]int64{}
	check := func(set attribute.Set) {
		if set.Len() != 1 || !set.HasValue("scenario.outcome") {
			t.Errorf("metric labels: %v", set)
		}
	}
	for _, scope := range data.ScopeMetrics {
		for _, m := range scope.Metrics {
			switch points := m.Data.(type) {
			case metricdata.Histogram[float64]:
				for _, p := range points.DataPoints {
					check(p.Attributes)
					counts[m.Name] += int64(p.Count)
				}
			case metricdata.Sum[int64]:
				for _, p := range points.DataPoints {
					check(p.Attributes)
					counts[m.Name] += p.Value
				}
			}
		}
	}
	if counts["scenario.run.duration"] != 1 || counts["scenario.step.duration"] != 2 || counts["scenario.step.attempts"] != 3 {
		t.Fatalf("metrics: %v", counts)
	}
}
