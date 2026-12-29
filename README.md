# scenariotest

Run YAML scenarios against a Go test driver. The host defines the actions,
performs them and reports state. The runner expands reusable steps, waits
for observations and explains where a scenario failed.

**Status:** pre-1.0. The Go API, driver contract and YAML syntax can change.
Pin a release when using the runner in CI. Version 0.5 adds whole-value
bindings, scoped functions and named driver results. Use keyed Go literals
for `Action` and `Step`.

Use Go 1.26.6 or newer:

```sh
go get code.internetisalie.net/scenariotest@v0.5.0
```

Start with the [counter driver](example_test.go). Run `go test -run ExampleRun`
in this repository to try it. The [queue test](workflow_test.go) shows how
to wait for updates and pass a captured job ID to the next step.
The [mining scenario](testdata/mining.yaml) runs two independent trips,
checks the proceeds of each sale and compares their results. Run
`go test -run TestMiningTrips` to try it with a [scripted driver](mining_test.go).

## Writing a scenario

Use one step or a nonempty `steps` sequence. Most driver verbs take a
nonempty string target and optional fields. A verb declared with `Named: true`
accepts a mapping of fields without a target. The host's `Vocabulary`
defines the fields, whether each is required or can be empty, and any validation.
An `inspect: true` step returns the driver's state. Quote strings that look
like numbers or booleans. Duplicate keys, YAML aliases, multiple documents
and undeclared fields are rejected.

## Calls and named outputs

`params` names the inputs to a function. Give a call an `id` to use its
results in later steps. `outputs` lists the values that callers can read.

```yaml
functions:
  batch.start:
    params: [name, queue]
    outputs:
      job: $submitted
    steps:
      - job.submit: $name
        queue: $queue
      - job.latest: $name
        capture: submitted
steps:
  - queue.select: priority
    capture: selected
  - batch.start: {name: "one: #2", queue: $selected}
    id: first
  - batch.start: {name: backup, queue: normal}
    id: second
  - job.progress: $first.job
    unit: bytes
    ge: 100
    within: 2s
  - job.close: $first.job
  - job.close: $second.job
```

Both calls capture `submitted` locally. `$first.job` still holds the first
job ID after the second call. A caller can only see declared outputs. Nested
functions can pass them on by listing them in their own `outputs`.
An unknown output, a reference to a later step or a duplicate step ID in
one scope fails before the first driver operation.

Use `$name` for a parameter or capture and `$id.output` for an earlier
result. Each part of a reference starts with an ASCII letter or underscore
and continues with letters, digits, underscores or hyphens. References
occupy the entire value. There is no interpolation. Double a leading dollar
sign for literal text, even inside quotes: `$$name` gives `$name`. Text
returned by a driver is never reinterpreted as a reference.

Arguments can mix literals and bindings. Use a flow mapping as above or
one field per line. For a function with `params: []`, pass `{}`. Quote
string arguments that look like numbers, booleans or empty values.

The host can pass a document containing just `functions` as a library.
There are no file directives. Definitions must be unique across libraries
and the scenario, and cannot shadow a verb. Calls can nest up to 16 levels.
Recursion is rejected. The expanded document can contain up to 512 steps.

### Driver outputs

A single driver operation can produce multiple strings. For example,
`pilot.cargo` returns both the item and its quantity. `report.summary`
accepts two named fields:

```go
verbs := scenariotest.Vocabulary{
    "pilot.cargo": {Observe: true, Outputs: []string{"item", "quantity"}},
    "report.summary": {Named: true, Fields: map[string]scenariotest.Field{
        "item": {Required: true}, "count": {Required: true},
    }},
}
```

```yaml
steps:
  - pilot.cargo: Alice
    id: cargo
  - report.summary: {item: $cargo.item, count: $cargo.quantity}
```

For verbs with `Outputs`, implement `OutputDriver` alongside `Driver`:

```go
func (d *driver) TryOutputs(ctx context.Context, s scenariotest.Step) (bool, string, map[string]string, error) {
    // This driver's only verb with outputs is pilot.cargo.
    item, count, err := d.cargo(ctx, s.Target)
    if err != nil {
        return false, "", nil, err
    }
    return true, "", map[string]string{"item": item, "quantity": count}, nil
}
```

The runner calls exactly one method per attempt: `TryOutputs` for a verb
declaring outputs and `Try` for other verbs. The second return value is
the usual observation string. The map must supply every declared output on
success, even when its value is empty. A missing key stops the run without
replaying the operation.
Actions that change state can also return named results, such as a sale
receipt. The same rules on readiness and cancellation apply to both methods.

## Observations

A driver marks verbs that read state with `Observe: true`. Use `capture` to
name the successful observation's string and `$name` to use it in a later
step. A new document starts fresh. Dynamic values are checked
before dispatch. A bad value can stop a run after earlier steps have executed.

An observation can have one numeric comparison: `gt`, `ge`, `lt` or `le`.
Use signed or unsigned decimal strings with digits on each side of an optional
decimal point, up to 128 characters. A leading minus is allowed. Integers
above the exact range of floating point still compare exactly. On mismatch
the executor retries the observation until it succeeds or times out.

Use `difference` to check two completed observations against a decimal
literal or another capture. For example, verify the exact amount credited:

```yaml
steps:
  - balance: account
    capture: opening
  - deposit: account
  - receipt: account
    capture: amount
  - settled.balance: account
    capture: closing
  - difference: {from: $opening, to: $closing, equals: $amount}
```

This step asserts `to - from = equals`
exactly once, without rounding. The driver should report `settled.balance`
as ready only after the deposit has cleared. The runner rejects missing
references before any input and checks the observed decimal values at run
time. `difference` is a reserved name as of v0.3.

### Upgrading from 0.4

The older `call`/`with`, `{arg: name}` and `{use: name}` forms and bare
capture names in `difference.from` and `difference.to` remain available.
In those two fields `{arg: x}` supplies a static capture *name*.
Use `$x` to pass the decimal value itself, including a runtime result.
Escape literal leading dollar signs. `id` is now reserved for step IDs:
rename verbs, functions and sibling fields called `id`. A parameter,
output or field inside a `Named` mapping can still be called `id`.

A function has private captures if it declares `outputs` (even `{}`),
uses a step ID or uses a dollar reference. Calling it with an ID or a
dollar reference as an argument also isolates that invocation. Otherwise
old-style calls in the top-level shared scope retain their shared captures
for `{use: name}` and bare difference endpoints. `$name` only reads a
parameter or capture from its own scope.

When converting a function that shared captures with its caller, declare
its outputs, give each call an ID and change the caller to use `$id.output`.

## Host contract

Call `scenariotest.Run(ctx, driver, vocabulary, document, libraries...)`.
The executor checks static syntax and expands functions before invoking the
driver. Use `Compile` with the same vocabulary and document bytes to check
the expanded steps without executing them. `Run` joins inspection results
with newlines. A driver error stops the run; the error includes the expanded
step number, function location when applicable and a state excerpt.

`Try` must return promptly and respect cancellation. A refusal returns an
error. Return `ready=false` only when no input was sent and another attempt
is safe. A submitted command should succeed immediately; wait for the result
with a separate observation. A real-time driver may implement `Wait(ctx)`
to consume a pending update or wait on a subscription. Otherwise the executor
uses a timer. Implement `Advance` for simulated time. The default per-step
deadline is 1 second; `within` accepts a positive duration up to 5 seconds.
The host owns the overall context deadline and all external connections.

For slower targets, set limits on the host. For example:

```go
limits := scenariotest.Limits{DefaultWithin: 2 * time.Second, MaxWithin: 30 * time.Second}
output, err := limits.Run(ctx, driver, verbs, document, libraries...)
```

`limits.Compile` applies the same rules to every step, including nested
library calls. A zero maximum selects five seconds. A zero default selects
one second or the maximum, whichever is shorter. Negative durations and
defaults above the maximum fail preflight.

## Interactive use

Pass `Serve` a reader, writer and a function that calls `Run` with the same
driver each time. Each nonblank input line is one inline YAML document
(scanner buffer limit 64 KiB). Each reply is one JSON line with `ok` and
optional `output` or `error`. A failed command leaves the stream available
for inspection. Stream errors stop `Serve`. The driver can retain its state
between commands; captures belong to a single run.

## Dependencies and diagnostics

The only direct external dependency is `gopkg.in/yaml.v3`. To keep test
dependencies outside an application's module graph, put the driver and
scenario tests in a separate module, for example `tests/scenarios/go.mod`.
Use a published client API or communicate with the target over its protocol.
The latter lets you build the tool without the target's source code.
Run that suite explicitly with `GOWORK=off go -C tests/scenarios test ./...`
in CI. Importing the runner from an application's `_test.go` file still
adds it to that application's module graph.

### What failed?

`Compile` and `Run` return `*scenariotest.Failure` on error. The usual
`errors.Is` checks for driver errors, cancellation and deadlines still work.

```go
var f *scenariotest.Failure
if errors.As(err, &f) {
    fmt.Printf("%s at step %d, library %d line %d, %d attempts\n",
        f.Kind, f.Number, f.Step.Source.Library, f.Step.Source.Line, f.Attempts)
    if f.Last != nil {
        fmt.Printf("last observation %q at %s\n", f.Last.Value, f.Last.At)
    }
}
```

`Number` counts expanded steps. Zero means preflight. Source library zero
means the scenario itself. Line zero means there was no identifiable step
mapping. `Step.Calls` preserves the outermost call first, including the
resolved arguments. `Timeout` means the step exhausted its budget; `Deadline`
and `Canceled` identify the caller's context. A refusal from `Try` or an
error from `Wait` retains its own category and cause.

`Last` is nil until a sample arrives. A ready observation can be empty.
A pending observation can return a nonempty sample; an empty pending reply
leaves the previous sample intact. `Difference` holds the original `From`,
`To` and `Expected` strings. `State` holds the driver excerpt. Implement
`FailureNote(Step) string` on the driver to add context after a failed
operation, for example the number of unrelated updates it saw.

### Tracing

The core emits nothing by default. For one summary per completed step and
one for the run, including preflight failures:

```go
r := scenariotest.Runner{Trace: scenariotest.OnFinish(func(e scenariotest.Event) {
    fmt.Printf("%d %s %s %d tries %s\n", e.Number, e.Action, e.Kind, e.Attempts, e.Elapsed)
})}
output, err := r.Run(ctx, driver, verbs, document)
```

`Started` and `Ended` are UTC. `Elapsed` measures wall duration using Go's
monotonic clock; `Advanced` measures simulated time. `Attempts` counts
`Try` calls, including the first. Built-ins issue no `Try` calls.

For a searchable trace, use the separate [OpenTelemetry adapter](otelscenario)
or implement `Trace`. The hook starts a run before compilation and a child
for every expanded step. It passes the child context to `Try` and `Wait`.
`Hooks.Attempt` streams individual responses; `Hooks.Finish` receives the
full `Result`. Hooks run inline: return promptly, retain cancellation,
and treat the supplied data as read-only. Results, local errors and `Serve`
replies can include all input values and driver state. The host chooses
which signals to collect and where they go.
