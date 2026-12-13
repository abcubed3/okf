# Package `computation` (`pkg/computation`)

## Overview

Package `computation` (`github.com/abcubed3/okf/pkg/computation`) loads OKF `Attested Computation` concepts (§10) into immutable `Definition` snapshots and dispatches execution and receipt attestation through explicitly registered Go implementations (`Runner`). It treats `runtime` and `attester.resource` purely as allowlisted lookup identifiers and never fetches, compiles, or executes external files referenced by `executor.resource` or `attester.resource`.

## Usage

```go
definition, err := computation.Load(ctx, "./knowledge", "computations/revenue")
if err != nil {
	return err
}

if definition.IsStale(time.Now().UTC()) {
	// Handle stale computation definition per OKF §10.5.
}

runner := computation.NewRunner()
if err := runner.RegisterExecutor("bigquery", bigQueryExecutor); err != nil {
	return err
}
// Register statically allowlisted attester resources rather than trusting
// definition.AttesterSpec().Resource dynamically.
if err := runner.RegisterAttester(
	"/references/attesters/revenue.go",
	revenueAttester,
); err != nil {
	return err
}

receipt, err := runner.Execute(ctx, definition, map[string]any{
	"year": 2026,
})
if err != nil {
	return err
}

verdict, err := runner.Attest(ctx, definition, receipt)
if err != nil {
	return err
}
if !verdict.OK {
	// Execution succeeded, but the attester rejected the receipt.
}
```

For callers that already parsed a bundle, `computation.FromBundle` builds a `Definition` without parsing the bundle directory again.

## Interface

- `[compute.go:Executor]` — `type Executor interface { Execute(context.Context, ExecutionRequest) (Receipt, error) }`: Runs a computation definition with validated parameter values and returns a JSON `Receipt`.
- `[compute.go:Attester]` — `type Attester interface { Attest(context.Context, AttestationRequest) (Verdict, error) }`: Deterministic verifier inspecting a `Receipt` against its `Definition`.
- `[compute.go:Definition]` — Immutable computation snapshot with defensive-copy accessors: `ID`, `Title`, `Description`, `Status`, `StaleAfter`, `TrustTier`, `IsStale`, `Runtime`, `Program`, `Parameters`, `ExecutorSpec`, and `AttesterSpec`.
- `[compute.go:ExecutionRequest]` — `type ExecutionRequest struct { Definition Definition; Parameters map[string]any }`: Payload passed to `Executor.Execute`.
- `[compute.go:AttestationRequest]` — `type AttestationRequest struct { Definition Definition; Receipt Receipt }`: Payload passed to `Attester.Attest`.
- `[compute.go:Receipt]` — `type Receipt struct { Values map[string]json.RawMessage }`: Executor-returned evidence fields.
- `[compute.go:Verdict]` — `type Verdict struct { OK bool; Message string; Details map[string]json.RawMessage }`: Attester outcome (`OK: false` indicates a completed failed attestation rather than an execution error).
- `[compute.go:Load]` — `func Load(ctx context.Context, bundlePath, conceptID string) (Definition, error)`: Parses an OKF bundle and constructs the `Definition` for `conceptID`.
- `[compute.go:FromBundle]` — `func FromBundle(b *bundle.Bundle, conceptID string) (Definition, error)`: Builds a `Definition` from an already parsed `*bundle.Bundle`.
- `[compute.go:Runner]` — Thread-safe registry and dispatcher (`NewRunner`, `RegisterExecutor`, `RegisterAttester`, `Execute`, `Attest`).

## Invariants

- `[compute.go:FromBundle]` requires an `Attested Computation` concept with a non-empty `runtime`, a resolved non-empty computation body or file (failing if an external `computation` path is needed when `b.Path` is empty), valid non-duplicate `parameters` (`name` and `type`), and non-empty `executor.receipt` entries (trimmed and deduplicated).
- `[compute.go:Definition]` accessors (`Program`, `Parameters`, `ExecutorSpec`, `AttesterSpec`) return independent copies so caller mutations cannot alter the loaded definition.
- `[compute.go:Runner.RegisterExecutor]` normalizes `runtime` via lowercase + whitespace trimming and rejects duplicate registrations, nil runners, empty runtimes, and nil/typed-nil executors.
- `[compute.go:Runner.RegisterAttester]` matches `attester.resource` by exact whitespace-trimmed string (relative paths are not normalized against bundle roots) and rejects duplicates, nil runners, empty resources, and nil/typed-nil attesters. Callers should register statically allowlisted resource strings rather than copying `definition.AttesterSpec().Resource` dynamically.
- `[compute.go:Runner.Execute]` validates `Definition`, rejects undeclared parameters, rejects missing or `nil`/JSON-`null` values on `required: true` parameters (including extension types), permits omitted or `nil` values on `required: false` parameters, enforces JSON type compatibility for `string`, `integer`/`int` (rejecting non-integers, `[]byte`, and unsafe exponent allocations), `number`/`float`, `boolean`/`bool`, `date` (`YYYY-MM-DD`), `datetime`/`timestamp` (RFC 3339), `array`, and `object` (leaving custom non-empty extension types to the executor), deep-clones `Parameters` across the executor boundary, and rejects executor receipts with invalid JSON, empty field names, or missing `executor.receipt` keys.
- `[compute.go:Runner.Attest]` validates `Definition`, `Receipt` JSON/field integrity (including `executor.receipt`), and `attester.resource`, returns negative verdicts (`Verdict{OK: false}`) without converting them to errors, validates `Verdict.Details` JSON/keys, and clones receipts/verdicts across boundaries.

## Side Effects

- `[compute.go:Load]` and `[compute.go:FromBundle]` read referenced computation files from disk via `Concept.ResolveComputation` (and `Load` reads the bundle directory via `parser.ParseBundle`).

## Verification

- Run: `go test -race ./pkg/computation/...` (or `go test -race ./...`)
