# computation

Package `computation` loads OKF Attested Computation concepts and runs them
through application-registered Go implementations. It does not fetch or
execute code referenced by `executor.resource` or `attester.resource`.

## Load and run a computation

```go
definition, err := computation.Load(ctx, "./knowledge", "computations/revenue")
if err != nil {
	return err
}

runner := computation.NewRunner()
if err := runner.RegisterExecutor("bigquery", bigQueryExecutor); err != nil {
	return err
}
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

For callers that already parsed a bundle, `computation.FromBundle` builds a
definition from that bundle without parsing it again.

`Definition` is a snapshot: accessors return copies of the program and metadata.
The runner rejects missing required parameters, undeclared parameters, values
that do not match supported JSON types (`string`, `integer`, `number`,
`boolean`, `date`, `datetime`, `timestamp`, `array`, and `object`), and receipts
missing fields listed in `executor.receipt`. Other non-empty parameter type
names remain usable as extension types; their detailed validation is left to
the registered executor.

Executors are selected by the declared `runtime`; attesters are selected by the
exact `attester.resource` reference. Attestation failure is returned as
`Verdict{OK: false}` rather than an error.
