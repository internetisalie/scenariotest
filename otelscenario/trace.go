// Package otelscenario connects scenariotest to host-provided OpenTelemetry
// instruments. It configures no globals, exporters or network connections.
package otelscenario

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"time"

	"code.internetisalie.net/scenariotest"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/log"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"
)

// Config enables each signal separately. Spans include scenario data by
// default. SummaryOnly omits arguments, targets, values and error details
// from this instrumentation. It does not filter driver instrumentation.
type Config struct {
	Tracer      trace.Tracer
	Logger      log.Logger
	Meter       metric.Meter
	SummaryOnly bool
}

// New creates a reusable trace hook. Run and step duration histograms are
// in seconds. The attempts counter counts Try calls once, at step completion.
func New(c Config) (scenariotest.Trace, error) {
	var runs, steps metric.Float64Histogram
	var attempts metric.Int64Counter
	if c.Meter != nil {
		var err error
		runs, err = c.Meter.Float64Histogram("scenario.run.duration", metric.WithUnit("s"))
		if err != nil {
			return nil, err
		}
		steps, err = c.Meter.Float64Histogram("scenario.step.duration", metric.WithUnit("s"))
		if err != nil {
			return nil, err
		}
		attempts, err = c.Meter.Int64Counter("scenario.step.attempts")
		if err != nil {
			return nil, err
		}
	}
	return func(ctx context.Context, start scenariotest.Start) (context.Context, scenariotest.Hooks) {
		name := "scenario.run"
		if start.Number != 0 {
			name = "scenario.step"
		}
		var span trace.Span
		var hooks scenariotest.Hooks
		if c.Tracer != nil {
			ctx, span = c.Tracer.Start(ctx, name, trace.WithTimestamp(start.Started))
			if start.Number != 0 && span.IsRecording() && !c.SummaryOnly {
				hooks.Attempt = func(a scenariotest.Attempt) {
					attrs := []attribute.KeyValue{
						attribute.Int("scenario.attempt", a.Number),
						attribute.Bool("scenario.ready", a.Ready),
						attribute.Int64("scenario.advanced_ns", int64(a.Advanced)),
					}
					if a.Observation != nil {
						attrs = append(attrs, attribute.String("scenario.observed", a.Observation.Value))
					}
					if a.Err != nil {
						attrs = append(attrs, attribute.String("error.message", a.Err.Error()))
					}
					span.AddEvent("scenario.try", trace.WithTimestamp(a.At), trace.WithAttributes(attrs...))
				}
			}
		}
		hooks.Finish = func(r scenariotest.Result) {
			outcome := string(r.Kind)
			if outcome == "" {
				outcome = "ok"
			}
			status := attribute.String("scenario.outcome", outcome)
			attrs := []attribute.KeyValue{status,
				attribute.Int("scenario.attempts", r.Attempts),
				attribute.Int64("scenario.elapsed_ns", int64(r.Elapsed)),
				attribute.Int64("scenario.advanced_ns", int64(r.Advanced)),
			}
			if r.Number != 0 {
				attrs = append(attrs, attribute.Int("scenario.step", r.Number), attribute.String("scenario.action", r.Action))
			}
			if span != nil {
				defer span.End(trace.WithTimestamp(r.Ended))
				span.SetAttributes(attrs...)
				if r.Kind != "" {
					span.SetStatus(codes.Error, outcome)
				}
				if !c.SummaryOnly && span.IsRecording() {
					details(span, r)
				}
			}
			if c.Logger != nil {
				var rec log.Record
				rec.SetEventName(name)
				rec.SetBody(attribute.StringValue(name + " " + outcome))
				rec.SetTimestamp(r.Ended)
				rec.SetSeverity(log.SeverityInfo)
				if r.Kind != "" {
					rec.SetSeverity(log.SeverityError)
				}
				rec.AddAttributes(attrs...)
				c.Logger.Emit(ctx, rec)
			}
			if c.Meter != nil {
				opt := metric.WithAttributes(status)
				if r.Number == 0 {
					runs.Record(ctx, r.Elapsed.Seconds(), opt)
				} else {
					steps.Record(ctx, r.Elapsed.Seconds(), opt)
					attempts.Add(ctx, int64(r.Attempts), opt)
				}
			}
		}
		return ctx, hooks
	}, nil
}

func details(span trace.Span, r scenariotest.Result) {
	if r.Err != nil {
		span.RecordError(r.Err, trace.WithTimestamp(r.Ended))
		span.SetAttributes(attribute.String("error.message", r.Err.Error()))
	}
	s := r.Step
	if s.Source.Line != 0 {
		span.SetAttributes(attribute.Int("scenario.line", s.Source.Line), attribute.Int("scenario.library", s.Source.Library))
	}
	if r.Number == 0 {
		return
	}
	put := func(key, value string) { span.SetAttributes(attribute.String("scenario."+key, value)) }
	fields := func(prefix string, values map[string]string) {
		for _, k := range slices.Sorted(maps.Keys(values)) {
			put(prefix+k, values[k])
		}
	}
	if s.Origin != "" {
		put("origin", s.Origin)
	}
	if s.Target != "" {
		put("target", s.Target)
	}
	if s.Within != 0 {
		put("within", s.Within.String())
	}
	if s.Capture != "" {
		put("capture", s.Capture)
	}
	if s.Compare != "" {
		put("compare", s.Compare)
		put("limit", s.Limit)
	}
	if r.Last != nil {
		put("observed", r.Last.Value)
		put("observed_at", r.Last.At.Format(time.RFC3339Nano))
	}
	if r.Difference != nil {
		put("difference.from", r.Difference.From)
		put("difference.to", r.Difference.To)
		put("difference.expected", r.Difference.Expected)
	}
	if r.Note != "" {
		put("note", r.Note)
	}
	if r.State != "" {
		put("state", r.State)
	}
	if s.Action == "inspect" {
		put("output", r.Output)
	}
	for i, call := range s.Calls {
		prefix := fmt.Sprintf("call.%d.", i+1)
		put(prefix+"name", call.Name)
		fields(prefix+"arg.", call.Args)
	}
	fields("field.", s.Fields)
	fields("ref.", s.Refs)
}
