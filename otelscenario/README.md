# OpenTelemetry adapter

```sh
go get github.com/internetisalie/scenariotest/otelscenario@v0.4.0
```

Use the tracer from your test host. Add a meter or logger independently
if you want those signals. The host owns the providers, exporters and flush.

```go
hook, err := otelscenario.New(otelscenario.Config{Tracer: tracer})
if err != nil {
    return err
}
r := scenariotest.Runner{Trace: hook}
_, err = r.Run(ctx, driver, verbs, document)
return err
```

`scenario.run` is a child of the caller's span. Each `scenario.step`
is a child of that run. Search step attributes for `scenario.target`,
`scenario.field.<name>`, `scenario.capture` or `scenario.observed`.
`scenario.call.1.name` and `scenario.call.1.arg.<name>` identify the
outermost call and its resolved arguments; depth 2 identifies its callee.
The active step span is available in the driver:

```go
trace.SpanFromContext(ctx).SetAttributes(attribute.String("job.id", jobID))
```

For example, the [trace-only test](trace_test.go) locates an operation by
`scenario.call.1.arg.ticket = "issue-123"` or `job.id = "job-99"`.
The `scenario.try` events show progress from 1 to 2; the step requires
`ge 5` and ends in `timeout`. The final sample, its UTC timestamp, the
limit and the attempt count are span attributes, even if the SDK drops
early events. SDK sampling and attribute limits still apply.

Detailed spans include resolved inputs, observations, inspection output,
error messages, failure notes and state excerpts. Set `SummaryOnly: true`
for operation names, step numbers, outcome, counts and timings only.
This controls the adapter's attributes and events. The driver manages
its own attributes and context propagation across process boundaries.

Logs are correlated completion summaries. The histograms
`scenario.run.duration` and `scenario.step.duration` measure seconds.
`scenario.step.attempts` counts calls to `Try`. All three instruments
group only by `scenario.outcome`, including `ok` for success.
