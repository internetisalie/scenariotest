# scenariotest

Run YAML scenarios against a Go test driver. The host defines the actions,
performs them and reports state. The runner expands reusable steps, waits
for observations and explains where a scenario failed.

**Status:** pre-1.0. The Go API, driver contract and YAML syntax can change.
Pin a release when using the runner in CI. The next milestone,
[v0.4.0](https://github.com/internetisalie/scenariotest/milestone/1),
will explore structured failures and execution traces with independent
drivers. A stability commitment will wait for experience across applications.

Use Go 1.26.6 or newer:

```sh
go get code.internetisalie.net/scenariotest
```

Start with the [counter driver](example_test.go). Run `go test -run ExampleRun`
in this repository to try it. The [queue test](workflow_test.go) shows how
to wait for updates and pass a captured job ID to the next step.

## Writing a scenario

Use one step or a nonempty `steps` sequence. Each driver verb takes a
nonempty string target. The host's `Vocabulary` specifies additional
string fields, whether each is required or can be empty, and any validation.
An `inspect: true` step returns the driver's state. Quote strings that look
like numbers or booleans. Duplicate keys, YAML aliases, multiple documents
and undeclared fields are rejected.

## Calls

```yaml
functions:
  batch.start:
    params: [name]
    steps:
      - job.submit: {arg: name}
      - job.latest: {arg: name}
        capture: id
steps:
  - batch.start: {name: "one: #2"}
  - job.progress: {use: id}
    unit: bytes
    ge: 100
    within: 2s
  - job.close: {use: id}
```

Here the driver defines `job.submit`, `job.latest`, `job.progress` and
`job.close`. The author defines `batch.start`. A dot is part of the key.
Write `batch.start: {name: sample}` or the equivalent block mapping.
For a function with `params: []`, pass `{}`. The older
`{call: batch.start, with: {name: sample}}` syntax remains valid.

Each argument is a string. Quote numbers, booleans and empty strings.
Use `{arg: name}` for a whole value inside the function, including when
forwarding a parameter to another call. There is no string interpolation.
The host can pass a document containing just `functions` as a library.
There are no file directives. Definitions must be unique across libraries
and the scenario, and cannot shadow a verb. Calls can nest up to 16 levels.
Recursion is rejected. The expanded document can contain up to 512 steps.

## Observations

A driver marks verbs that read state with `Observe: true`. Use `capture` to
name the successful observation's string and `{use: id}` in a later target
or driver field. Captures are single assignment per run, including across
function calls. A new document starts fresh. Dynamic values are checked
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
  - difference: {from: opening, to: closing, equals: {use: amount}}
```

`from` and `to` name existing captures. This step asserts `to - from`
exactly once, without rounding. The driver should report `settled.balance`
as ready only after the deposit has cleared. The runner rejects missing
references before any input and checks the observed decimal values at run
time. `difference` is a reserved name as of v0.3.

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

The runner exports no logs, traces or metrics. The caller controls where
results go. Errors can include targets, field values and driver state; keep
sensitive data out of these and redact `Dump` as needed.
