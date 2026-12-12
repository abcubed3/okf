package computation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/abcubed3/okf/pkg/bundle"
	"github.com/abcubed3/okf/pkg/parser"
)

const testAttestedComputation = `---
type: Attested Computation
runtime: test
parameters:
  - name: year
    type: integer
    required: true
executor:
  receipt: [job_id]
attester:
  resource: /attesters/revenue.go
---
# Computation

` + "```sql" + `
SELECT @year
` + "```" + `
`

func testBundle(t *testing.T, source string) *bundle.Bundle {
	t.Helper()
	concept, err := parser.ParseConceptReader(
		strings.NewReader(source),
		"computations/revenue.md",
		"computations/revenue",
	)
	if err != nil {
		t.Fatalf("parse test concept: %v", err)
	}
	b := bundle.NewBundle(t.TempDir())
	b.Concepts[concept.ID] = concept
	return b
}

type testExecutor struct {
	called bool
}

func (e *testExecutor) Execute(_ context.Context, request ExecutionRequest) (Receipt, error) {
	e.called = true
	if got := string(request.Definition.Program()); !strings.Contains(got, "SELECT @year") {
		return Receipt{}, fmt.Errorf("unexpected program %q", got)
	}
	if request.Parameters["year"] != 2026 {
		return Receipt{}, fmt.Errorf("year parameter = %#v, want 2026", request.Parameters["year"])
	}
	return Receipt{Values: map[string]json.RawMessage{
		"job_id": json.RawMessage(`"job-123"`),
	}}, nil
}

type testAttester struct {
	called bool
}

func (a *testAttester) Attest(_ context.Context, request AttestationRequest) (Verdict, error) {
	a.called = true
	if request.Definition.ID() != "computations/revenue" {
		return Verdict{}, fmt.Errorf("definition ID = %q", request.Definition.ID())
	}
	if _, ok := request.Receipt.Values["job_id"]; !ok {
		return Verdict{}, fmt.Errorf("receipt is missing job_id")
	}
	return Verdict{OK: false, Message: "receipt rejected"}, nil
}

type funcExecutor struct {
	fn func(context.Context, ExecutionRequest) (Receipt, error)
}

func (f funcExecutor) Execute(ctx context.Context, req ExecutionRequest) (Receipt, error) {
	return f.fn(ctx, req)
}

type funcAttester struct {
	fn func(context.Context, AttestationRequest) (Verdict, error)
}

func (f funcAttester) Attest(ctx context.Context, req AttestationRequest) (Verdict, error) {
	return f.fn(ctx, req)
}

func TestFromBundleCreatesIndependentDefinition(t *testing.T) {
	b := testBundle(t, testAttestedComputation)
	definition, err := FromBundle(b, "computations/revenue")
	if err != nil {
		t.Fatalf("FromBundle() error = %v", err)
	}

	program := definition.Program()
	program[0] = 'x'
	if strings.HasPrefix(string(definition.Program()), "x") {
		t.Fatal("Program() returned mutable internal program bytes")
	}

	parameters := definition.Parameters()
	parameters[0].Name = "changed"
	if got := definition.Parameters()[0].Name; got != "year" {
		t.Fatalf("definition parameter name = %q, want year", got)
	}
	if definition.Runtime() != "test" || definition.ID() != "computations/revenue" {
		t.Fatalf("unexpected definition metadata: id=%q runtime=%q", definition.ID(), definition.Runtime())
	}
}

func TestLoadParsesBundleAndFindsDefinition(t *testing.T) {
	root := t.TempDir()
	conceptPath := filepath.Join(root, "computations", "revenue.md")
	if err := os.MkdirAll(filepath.Dir(conceptPath), 0755); err != nil {
		t.Fatalf("create computation directory: %v", err)
	}
	if err := os.WriteFile(conceptPath, []byte(testAttestedComputation), 0600); err != nil {
		t.Fatalf("write computation concept: %v", err)
	}

	definition, err := Load(context.Background(), root, "computations/revenue")
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if definition.ID() != "computations/revenue" || !strings.Contains(string(definition.Program()), "SELECT @year") {
		t.Fatalf("unexpected loaded definition: id=%q program=%q", definition.ID(), definition.Program())
	}
}

func TestRunnerExecutesAndReturnsNegativeVerdictWithoutError(t *testing.T) {
	definition, err := FromBundle(testBundle(t, testAttestedComputation), "computations/revenue")
	if err != nil {
		t.Fatalf("FromBundle() error = %v", err)
	}

	executor := &testExecutor{}
	attester := &testAttester{}
	runner := NewRunner()
	if err := runner.RegisterExecutor(" TEST ", executor); err != nil {
		t.Fatalf("RegisterExecutor() error = %v", err)
	}
	if err := runner.RegisterAttester("/attesters/revenue.go", attester); err != nil {
		t.Fatalf("RegisterAttester() error = %v", err)
	}

	receipt, err := runner.Execute(context.Background(), definition, map[string]any{"year": 2026})
	if err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	verdict, err := runner.Attest(context.Background(), definition, receipt)
	if err != nil {
		t.Fatalf("Attest() error = %v", err)
	}
	if verdict.OK || verdict.Message != "receipt rejected" {
		t.Fatalf("Attest() verdict = %+v, want negative verdict without error", verdict)
	}
	if !executor.called || !attester.called {
		t.Fatalf("executor called=%v, attester called=%v", executor.called, attester.called)
	}
}

func TestExecuteRejectsInvalidParametersBeforeDispatch(t *testing.T) {
	definition, err := FromBundle(testBundle(t, testAttestedComputation), "computations/revenue")
	if err != nil {
		t.Fatalf("FromBundle() error = %v", err)
	}

	executor := &testExecutor{}
	runner := NewRunner()
	if err := runner.RegisterExecutor("test", executor); err != nil {
		t.Fatalf("RegisterExecutor() error = %v", err)
	}

	tests := []struct {
		name       string
		parameters map[string]any
	}{
		{name: "missing required"},
		{name: "undeclared", parameters: map[string]any{"year": 2026, "query": "SELECT 1"}},
		{name: "wrong type", parameters: map[string]any{"year": "2026"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := runner.Execute(context.Background(), definition, tt.parameters); err == nil {
				t.Fatal("Execute() error = nil, want validation error")
			}
		})
	}
	if executor.called {
		t.Fatal("executor was called with invalid parameters")
	}
}

func TestAttestRejectsMissingDeclaredReceiptField(t *testing.T) {
	definition, err := FromBundle(testBundle(t, testAttestedComputation), "computations/revenue")
	if err != nil {
		t.Fatalf("FromBundle() error = %v", err)
	}
	runner := NewRunner()
	attester := &testAttester{}
	if err := runner.RegisterAttester("/attesters/revenue.go", attester); err != nil {
		t.Fatalf("RegisterAttester() error = %v", err)
	}

	if _, err := runner.Attest(context.Background(), definition, Receipt{}); err == nil {
		t.Fatal("Attest() error = nil, want missing receipt field error")
	}
	if attester.called {
		t.Fatal("attester was called with an incomplete receipt")
	}
}

func TestFromBundleErrorsAndEdgeCases(t *testing.T) {
	t.Run("nil bundle", func(t *testing.T) {
		if _, err := FromBundle(nil, "computations/revenue"); err == nil {
			t.Fatal("FromBundle(nil) error = nil")
		}
	})

	t.Run("missing concept", func(t *testing.T) {
		b := bundle.NewBundle(t.TempDir())
		if _, err := FromBundle(b, "computations/missing"); err == nil {
			t.Fatal("FromBundle(missing) error = nil")
		}
	})

	t.Run("nil concept entry", func(t *testing.T) {
		b := bundle.NewBundle(t.TempDir())
		b.Concepts["computations/nil"] = nil
		if _, err := FromBundle(b, "computations/nil"); err == nil {
			t.Fatal("FromBundle(nil concept) error = nil")
		}
	})

	t.Run("concept parse error", func(t *testing.T) {
		b := bundle.NewBundle(t.TempDir())
		b.Concepts["computations/bad"] = &bundle.Concept{
			ID:         "computations/bad",
			ParseError: "bad frontmatter",
		}
		if _, err := FromBundle(b, "computations/bad"); err == nil {
			t.Fatal("FromBundle(parse error) error = nil")
		}
	})

	t.Run("non-attested computation type", func(t *testing.T) {
		b := bundle.NewBundle(t.TempDir())
		b.Concepts["metrics/mrr"] = &bundle.Concept{
			ID: "metrics/mrr",
			Frontmatter: bundle.Frontmatter{
				Type:    "Metric",
				Runtime: "bigquery",
			},
			Body: "# Computation\n```sql\nSELECT 1\n```\n",
		}
		if _, err := FromBundle(b, "metrics/mrr"); err == nil {
			t.Fatal("FromBundle(non-attested type) error = nil")
		}
	})

	t.Run("case-insensitive type and programmatic struct", func(t *testing.T) {
		b := bundle.NewBundle("")
		b.Concepts["computations/case"] = &bundle.Concept{
			ID: "computations/case",
			Frontmatter: bundle.Frontmatter{
				Type:       "  attested computation ",
				Title:      "Case Test",
				Desc:       "Programmatic concept",
				Status:     bundle.ConceptLifecycleDraft,
				StaleAfter: "2026-12-01T00:00:00Z",
				Runtime:    " bigquery ",
				Parameters: []bundle.Parameter{
					{Name: " year ", Type: " integer ", Required: true},
				},
				Executor: &bundle.Executor{
					Resource: " /executors/bq.md ",
					Receipt:  []string{" job_id ", "job_id", "executed_sql"},
				},
				Attester: &bundle.Attester{
					Resource: " /attesters/bq.go ",
				},
				Verified: bundle.ActorInfoList{
					{By: "human:alice", At: "2026-11-01T00:00:00Z"},
				},
			},
			Body: "# Computation\n```sql\nSELECT @year\n```\n",
		}

		def, err := FromBundle(b, "computations/case")
		if err != nil {
			t.Fatalf("FromBundle() unexpected error: %v", err)
		}
		if def.Runtime() != "bigquery" {
			t.Fatalf("Runtime() = %q, want bigquery", def.Runtime())
		}
		if def.Title() != "Case Test" || def.Description() != "Programmatic concept" {
			t.Fatalf("unexpected title/description: %q / %q", def.Title(), def.Description())
		}
		if def.Status() != bundle.ConceptLifecycleDraft {
			t.Fatalf("Status() = %q, want draft", def.Status())
		}
		if def.StaleAfter() != "2026-12-01T00:00:00Z" {
			t.Fatalf("StaleAfter() = %q", def.StaleAfter())
		}
		if def.TrustTier() != bundle.TrustTierHumanReviewed {
			t.Fatalf("TrustTier() = %q, want %q", def.TrustTier(), bundle.TrustTierHumanReviewed)
		}
		if def.IsStale(time.Date(2026, 11, 30, 23, 59, 59, 0, time.UTC)) {
			t.Fatal("IsStale(before) = true, want false")
		}
		if !def.IsStale(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)) {
			t.Fatal("IsStale(exact) = false, want true")
		}
		if !def.IsStale(time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)) {
			t.Fatal("IsStale(after) = false, want true")
		}
		params := def.Parameters()
		if params[0].Name != "year" || params[0].Type != "integer" {
			t.Fatalf("trimmed param = %+v, want year/integer", params[0])
		}
		execSpec := def.ExecutorSpec()
		if execSpec.Resource != "/executors/bq.md" {
			t.Fatalf("ExecutorSpec().Resource = %q", execSpec.Resource)
		}
		if len(execSpec.Receipt) != 2 || execSpec.Receipt[0] != "job_id" || execSpec.Receipt[1] != "executed_sql" {
			t.Fatalf("ExecutorSpec().Receipt = %v, want [job_id executed_sql]", execSpec.Receipt)
		}
		if def.AttesterSpec().Resource != "/attesters/bq.go" {
			t.Fatalf("AttesterSpec().Resource = %q", def.AttesterSpec().Resource)
		}
	})

	t.Run("zero Definition metadata defaults", func(t *testing.T) {
		var zero Definition
		if zero.TrustTier() != bundle.TrustTierUnverified {
			t.Fatalf("zero Definition.TrustTier() = %q, want %q", zero.TrustTier(), bundle.TrustTierUnverified)
		}
		if zero.IsStale(time.Now()) {
			t.Fatal("zero Definition.IsStale() = true, want false")
		}
		if zero.ExecutorSpec() != nil || zero.AttesterSpec() != nil {
			t.Fatal("zero Definition specs should be nil")
		}
	})

	t.Run("missing runtime", func(t *testing.T) {
		b := testBundle(t, "---\ntype: Attested Computation\n---\n# Computation\n```sql\nSELECT 1\n```\n")
		if _, err := FromBundle(b, "computations/revenue"); err == nil {
			t.Fatal("FromBundle(missing runtime) error = nil")
		}
	})

	t.Run("missing computation", func(t *testing.T) {
		b := testBundle(t, "---\ntype: Attested Computation\nruntime: sql\n---\nNo code here\n")
		if _, err := FromBundle(b, "computations/revenue"); err == nil {
			t.Fatal("FromBundle(missing computation) error = nil")
		}
	})

	t.Run("external computation file resolved", func(t *testing.T) {
		root := t.TempDir()
		queryPath := filepath.Join(root, "queries", "revenue.sql")
		if err := os.MkdirAll(filepath.Dir(queryPath), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(queryPath, []byte("SELECT 42 AS revenue\n"), 0600); err != nil {
			t.Fatal(err)
		}

		b := bundle.NewBundle(root)
		b.Concepts["computations/ext"] = &bundle.Concept{
			ID:   "computations/ext",
			Path: "computations/ext.md",
			Frontmatter: bundle.Frontmatter{
				Type:        bundle.AttestedComputationType,
				Runtime:     "postgres",
				Computation: "/queries/revenue.sql",
			},
		}
		def, err := FromBundle(b, "computations/ext")
		if err != nil {
			t.Fatalf("FromBundle(external) error = %v", err)
		}
		if got := string(def.Program()); got != "SELECT 42 AS revenue" {
			t.Fatalf("Program() = %q, want %q", got, "SELECT 42 AS revenue")
		}
	})

	t.Run("external computation with empty bundle path fails instead of returning path as program", func(t *testing.T) {
		b := bundle.NewBundle("")
		b.Concepts["computations/ext"] = &bundle.Concept{
			ID:   "computations/ext",
			Path: "computations/ext.md",
			Frontmatter: bundle.Frontmatter{
				Type:        bundle.AttestedComputationType,
				Runtime:     "postgres",
				Computation: "/queries/revenue.sql",
			},
		}
		if _, err := FromBundle(b, "computations/ext"); err == nil {
			t.Fatal("FromBundle(external with empty b.Path) error = nil, want error")
		}
	})

	t.Run("escaping external computation path rejected", func(t *testing.T) {
		root := t.TempDir()
		b := bundle.NewBundle(root)
		b.Concepts["computations/escape"] = &bundle.Concept{
			ID:   "computations/escape",
			Path: "computations/escape.md",
			Frontmatter: bundle.Frontmatter{
				Type:        bundle.AttestedComputationType,
				Runtime:     "postgres",
				Computation: "../../secret.sql",
			},
		}
		if _, err := FromBundle(b, "computations/escape"); err == nil {
			t.Fatal("FromBundle(escaping path) error = nil")
		}
	})

	t.Run("invalid parameter declarations and empty receipt entry", func(t *testing.T) {
		cases := []struct {
			name    string
			concept *bundle.Concept
		}{
			{
				name: "missing parameter name",
				concept: &bundle.Concept{
					ID: "computations/p",
					Frontmatter: bundle.Frontmatter{
						Type:       bundle.AttestedComputationType,
						Runtime:    "test",
						Parameters: []bundle.Parameter{{Name: " ", Type: "string"}},
					},
					Body: "# Computation\n```sql\nSELECT 1\n```\n",
				},
			},
			{
				name: "missing parameter type",
				concept: &bundle.Concept{
					ID: "computations/p",
					Frontmatter: bundle.Frontmatter{
						Type:       bundle.AttestedComputationType,
						Runtime:    "test",
						Parameters: []bundle.Parameter{{Name: "year", Type: " "}},
					},
					Body: "# Computation\n```sql\nSELECT 1\n```\n",
				},
			},
			{
				name: "duplicate parameter name",
				concept: &bundle.Concept{
					ID: "computations/p",
					Frontmatter: bundle.Frontmatter{
						Type:    bundle.AttestedComputationType,
						Runtime: "test",
						Parameters: []bundle.Parameter{
							{Name: "year", Type: "integer"},
							{Name: " year ", Type: "string"},
						},
					},
					Body: "# Computation\n```sql\nSELECT 1\n```\n",
				},
			},
			{
				name: "empty executor receipt entry",
				concept: &bundle.Concept{
					ID: "computations/p",
					Frontmatter: bundle.Frontmatter{
						Type:    bundle.AttestedComputationType,
						Runtime: "test",
						Executor: &bundle.Executor{
							Receipt: []string{"job_id", "  "},
						},
					},
					Body: "# Computation\n```sql\nSELECT 1\n```\n",
				},
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				b := bundle.NewBundle(t.TempDir())
				b.Concepts[tc.concept.ID] = tc.concept
				if _, err := FromBundle(b, tc.concept.ID); err == nil {
					t.Fatalf("FromBundle(%s) error = nil, want error", tc.name)
				}
			})
		}
	})
}

func TestLoadErrorsAndExternalFile(t *testing.T) {
	t.Run("nil context", func(t *testing.T) {
		//nolint:staticcheck // intentionally passing nil context to verify guard
		if _, err := Load(nil, t.TempDir(), "computations/revenue"); err == nil {
			t.Fatal("Load(nil) error = nil")
		}
	})

	t.Run("canceled context", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := Load(ctx, t.TempDir(), "computations/revenue"); !errors.Is(err, context.Canceled) {
			t.Fatalf("Load(canceled) error = %v, want context.Canceled", err)
		}
	})

	t.Run("missing bundle path", func(t *testing.T) {
		missing := filepath.Join(t.TempDir(), "does-not-exist")
		if _, err := Load(context.Background(), missing, "computations/revenue"); err == nil {
			t.Fatal("Load(missing bundle) error = nil")
		}
	})

	t.Run("loads external computation file", func(t *testing.T) {
		root := t.TempDir()
		conceptPath := filepath.Join(root, "computations", "revenue.md")
		queryPath := filepath.Join(root, "queries", "revenue.sql")
		if err := os.MkdirAll(filepath.Dir(conceptPath), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(queryPath), 0755); err != nil {
			t.Fatal(err)
		}
		conceptDoc := "---\ntype: Attested Computation\nruntime: bigquery\ncomputation: /queries/revenue.sql\n---\n"
		if err := os.WriteFile(conceptPath, []byte(conceptDoc), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(queryPath, []byte("SELECT 99"), 0600); err != nil {
			t.Fatal(err)
		}

		def, err := Load(context.Background(), root, "computations/revenue")
		if err != nil {
			t.Fatalf("Load(external) error = %v", err)
		}
		if got := string(def.Program()); got != "SELECT 99" {
			t.Fatalf("Program() = %q, want %q", got, "SELECT 99")
		}
	})
}

func TestSnapshotIsolationAndDeepCloning(t *testing.T) {
	type nestedStruct struct {
		When  time.Time
		Tags  []string
		Meta  map[string]any
		Child *nestedStruct
		Cycle *nestedStruct `json:"-"`
	}

	b := bundle.NewBundle(t.TempDir())
	b.Concepts["computations/iso"] = &bundle.Concept{
		ID: "computations/iso",
		Frontmatter: bundle.Frontmatter{
			Type:    bundle.AttestedComputationType,
			Runtime: "test",
			Parameters: []bundle.Parameter{
				{Name: "payload", Type: "object", Required: true, Extra: map[string]any{"x-tags": []string{"a"}}},
			},
			Executor: &bundle.Executor{
				Resource: "/exec/run.md",
				Receipt:  []string{"job_id"},
				Extra:    map[string]any{"x-opts": map[string]any{"retry": 1}},
			},
			Attester: &bundle.Attester{
				Resource: "/attesters/iso.go",
				Extra:    map[string]any{"x-mode": []string{"strict"}},
			},
		},
		Body: "# Computation\n```sql\nSELECT 1\n```\n",
	}

	def, err := FromBundle(b, "computations/iso")
	if err != nil {
		t.Fatalf("FromBundle() error = %v", err)
	}

	// Mutating accessor return values must not mutate Definition snapshots.
	params := def.Parameters()
	params[0].Extra["x-tags"].([]string)[0] = "mutated"
	if got := def.Parameters()[0].Extra["x-tags"].([]string)[0]; got != "a" {
		t.Fatalf("Parameters() Extra slice mutated: got %q, want a", got)
	}

	execSpec := def.ExecutorSpec()
	execSpec.Receipt[0] = "mutated"
	execSpec.Extra["x-opts"].(map[string]any)["retry"] = 999
	if got := def.ExecutorSpec().Receipt[0]; got != "job_id" {
		t.Fatalf("ExecutorSpec().Receipt mutated: got %q, want job_id", got)
	}
	if got := def.ExecutorSpec().Extra["x-opts"].(map[string]any)["retry"]; got != 1 {
		t.Fatalf("ExecutorSpec().Extra mutated: got %v, want 1", got)
	}

	attSpec := def.AttesterSpec()
	attSpec.Extra["x-mode"].([]string)[0] = "lenient"
	if got := def.AttesterSpec().Extra["x-mode"].([]string)[0]; got != "strict" {
		t.Fatalf("AttesterSpec().Extra mutated: got %q, want strict", got)
	}

	// Verify cloneAny preserves pointer cycle identity without recursing infinitely.
	cyclic := &nestedStruct{Tags: []string{"cycle"}}
	cyclic.Cycle = cyclic
	clonedCyclic := cloneAny(cyclic).(*nestedStruct)
	if clonedCyclic == cyclic || clonedCyclic.Cycle != clonedCyclic {
		t.Fatal("cloneAny did not preserve independent cyclic pointer identity")
	}
	clonedCyclic.Tags[0] = "changed"
	if cyclic.Tags[0] != "cycle" {
		t.Fatal("mutating clonedCyclic affected original slice")
	}

	var executorReceipt Receipt
	var attesterVerdict Verdict
	runner := NewRunner()
	if err := runner.RegisterExecutor("test", funcExecutor{
		fn: func(_ context.Context, req ExecutionRequest) (Receipt, error) {
			ns := req.Parameters["payload"].(*nestedStruct)
			if !ns.When.Equal(time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)) {
				return Receipt{}, fmt.Errorf("time.Time unexported fields lost: %v", ns.When)
			}
			if ns.Child == nil || len(ns.Child.Tags) != 1 || ns.Child.Tags[0] != "child" {
				return Receipt{}, fmt.Errorf("nested child struct not cloned properly: %+v", ns.Child)
			}
			ns.Tags[0] = "mutated-by-executor"
			ns.Child.Tags[0] = "mutated-child"
			ns.Meta["nested"].(map[string]any)["k"] = "mutated"
			executorReceipt = Receipt{Values: map[string]json.RawMessage{
				"job_id": json.RawMessage(`"j1"`),
			}}
			return executorReceipt, nil
		},
	}); err != nil {
		t.Fatal(err)
	}
	if err := runner.RegisterAttester("/attesters/iso.go", funcAttester{
		fn: func(_ context.Context, req AttestationRequest) (Verdict, error) {
			req.Receipt.Values["job_id"][0] = '['
			attesterVerdict = Verdict{
				OK:      true,
				Message: "verified",
				Details: map[string]json.RawMessage{"hash": json.RawMessage(`"abc"`)},
			}
			return attesterVerdict, nil
		},
	}); err != nil {
		t.Fatal(err)
	}

	input := &nestedStruct{
		When:  time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC),
		Tags:  []string{"original"},
		Meta:  map[string]any{"nested": map[string]any{"k": "v"}},
		Child: &nestedStruct{Tags: []string{"child"}},
	}

	receipt, err := runner.Execute(context.Background(), def, map[string]any{"payload": input})
	if err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if input.Tags[0] != "original" {
		t.Fatalf("caller struct slice mutated: got %q", input.Tags[0])
	}
	if input.Child.Tags[0] != "child" {
		t.Fatalf("caller nested pointer slice mutated: got %q", input.Child.Tags[0])
	}
	if input.Meta["nested"].(map[string]any)["k"] != "v" {
		t.Fatalf("caller nested map mutated: got %v", input.Meta["nested"].(map[string]any)["k"])
	}

	receipt.Values["job_id"][0] = '{'
	if string(executorReceipt.Values["job_id"]) != `"j1"` {
		t.Fatalf("executor internal receipt mutated: %s", executorReceipt.Values["job_id"])
	}
	receipt.Values["job_id"] = json.RawMessage(`"j1"`)

	verdict, err := runner.Attest(context.Background(), def, receipt)
	if err != nil {
		t.Fatalf("Attest() error = %v", err)
	}
	if string(receipt.Values["job_id"]) != `"j1"` {
		t.Fatalf("caller receipt mutated by attester: %s", receipt.Values["job_id"])
	}
	verdict.Details["hash"][0] = '{'
	if string(attesterVerdict.Details["hash"]) != `"abc"` {
		t.Fatalf("attester internal verdict mutated: %s", attesterVerdict.Details["hash"])
	}
}

func TestRunnerRegistrationEdgeCases(t *testing.T) {
	var nilRunner *Runner
	if err := nilRunner.RegisterExecutor("test", &testExecutor{}); err == nil {
		t.Fatal("nilRunner.RegisterExecutor() error = nil")
	}
	if err := nilRunner.RegisterAttester("/a", &testAttester{}); err == nil {
		t.Fatal("nilRunner.RegisterAttester() error = nil")
	}

	runner := NewRunner()
	if err := runner.RegisterExecutor("   ", &testExecutor{}); err == nil {
		t.Fatal("empty runtime error = nil")
	}
	if err := runner.RegisterAttester("   ", &testAttester{}); err == nil {
		t.Fatal("empty resource error = nil")
	}
	if err := runner.RegisterExecutor("test", nil); err == nil {
		t.Fatal("nil executor error = nil")
	}
	if err := runner.RegisterAttester("/a", nil); err == nil {
		t.Fatal("nil attester error = nil")
	}
	var typedNilExec *testExecutor
	var typedNilAtt *testAttester
	if err := runner.RegisterExecutor("test", typedNilExec); err == nil {
		t.Fatal("typed-nil executor error = nil")
	}
	if err := runner.RegisterAttester("/a", typedNilAtt); err == nil {
		t.Fatal("typed-nil attester error = nil")
	}

	if err := runner.RegisterExecutor("BigQuery", &testExecutor{}); err != nil {
		t.Fatalf("first RegisterExecutor() error = %v", err)
	}
	if err := runner.RegisterExecutor(" bigquery ", &testExecutor{}); err == nil {
		t.Fatal("duplicate case-insensitive runtime error = nil")
	}

	if err := runner.RegisterAttester("/attesters/a.go", &testAttester{}); err != nil {
		t.Fatalf("first RegisterAttester() error = %v", err)
	}
	if err := runner.RegisterAttester(" /attesters/a.go ", &testAttester{}); err == nil {
		t.Fatal("duplicate trimmed attester resource error = nil")
	}
}

func TestValidateParameterTypes(t *testing.T) {
	type customStr string
	type sampleObj struct {
		A int `json:"a"`
	}

	makeDef := func(paramType string, required bool) Definition {
		b := bundle.NewBundle(t.TempDir())
		b.Concepts["computations/param"] = &bundle.Concept{
			ID: "computations/param",
			Frontmatter: bundle.Frontmatter{
				Type:    bundle.AttestedComputationType,
				Runtime: "test",
				Parameters: []bundle.Parameter{
					{Name: "p", Type: paramType, Required: required},
				},
			},
			Body: "# Computation\n```sql\nSELECT 1\n```\n",
		}
		def, err := FromBundle(b, "computations/param")
		if err != nil {
			t.Fatalf("FromBundle(%s): %v", paramType, err)
		}
		return def
	}

	runner := NewRunner()
	if err := runner.RegisterExecutor("test", funcExecutor{
		fn: func(context.Context, ExecutionRequest) (Receipt, error) {
			return Receipt{}, nil
		},
	}); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name      string
		paramType string
		required  bool
		value     any
		wantErr   bool
	}{
		// string
		{name: "string valid", paramType: "string", required: true, value: "hello"},
		{name: "string named type", paramType: "string", required: true, value: customStr("hello")},
		{name: "string rejects int", paramType: "string", required: true, value: 123, wantErr: true},
		{name: "string rejects byte slice", paramType: "string", required: true, value: []byte("abc"), wantErr: true},
		{name: "string rejects json.RawMessage", paramType: "string", required: true, value: json.RawMessage(`"abc"`), wantErr: true},
		{name: "string rejects required nil", paramType: "string", required: true, value: nil, wantErr: true},

		// integer / int
		{name: "integer valid int", paramType: "integer", required: true, value: 42},
		{name: "int alias int64", paramType: "int", required: true, value: int64(-42)},
		{name: "integer uint64", paramType: "integer", required: true, value: uint64(42)},
		{name: "integer whole float64", paramType: "integer", required: true, value: float64(42.0)},
		{name: "integer scientific 1.5e1", paramType: "integer", required: true, value: json.Number("1.5e1")},
		{name: "integer scientific 100e-2", paramType: "integer", required: true, value: json.Number("100e-2")},
		{name: "integer zero 0.0e-50", paramType: "integer", required: true, value: json.Number("0.0e-50")},
		{name: "integer negative zero", paramType: "integer", required: true, value: json.Number("-0")},
		{name: "integer huge positive exponent without OOM", paramType: "integer", required: true, value: json.Number("1e100000000")},
		{name: "integer rejects fractional float", paramType: "integer", required: true, value: float64(42.5), wantErr: true},
		{name: "integer rejects 100e-3", paramType: "integer", required: true, value: json.Number("100e-3"), wantErr: true},
		{name: "integer rejects 1.25e1", paramType: "integer", required: true, value: json.Number("1.25e1"), wantErr: true},
		{name: "integer rejects MinInt64 negative exp", paramType: "integer", required: true, value: json.Number("1e-9223372036854775808"), wantErr: true},
		{name: "integer rejects overflow negative exp", paramType: "integer", required: true, value: json.Number("1e-9223372036854775809"), wantErr: true},
		{name: "integer rejects string", paramType: "integer", required: true, value: "42", wantErr: true},
		{name: "integer rejects bool", paramType: "integer", required: true, value: true, wantErr: true},
		{name: "integer rejects required nil", paramType: "integer", required: true, value: nil, wantErr: true},

		// number / float
		{name: "number int", paramType: "number", required: true, value: 7},
		{name: "float decimal", paramType: "float", required: true, value: 3.14},
		{name: "number json.Number", paramType: "number", required: true, value: json.Number("1.5e-2")},
		{name: "number rejects NaN", paramType: "number", required: true, value: math.NaN(), wantErr: true},
		{name: "number rejects Inf", paramType: "number", required: true, value: math.Inf(1), wantErr: true},
		{name: "number rejects string", paramType: "number", required: true, value: "3.14", wantErr: true},
		{name: "number rejects bool", paramType: "number", required: true, value: true, wantErr: true},

		// boolean / bool
		{name: "boolean true", paramType: "boolean", required: true, value: true},
		{name: "bool false", paramType: "bool", required: true, value: false},
		{name: "boolean rejects string", paramType: "boolean", required: true, value: "true", wantErr: true},
		{name: "boolean rejects int", paramType: "boolean", required: true, value: 1, wantErr: true},

		// date
		{name: "date valid", paramType: "date", required: true, value: "2026-12-12"},
		{name: "date rejects invalid calendar date", paramType: "date", required: true, value: "2026-02-30", wantErr: true},
		{name: "date rejects timestamp", paramType: "date", required: true, value: "2026-12-12T00:00:00Z", wantErr: true},
		{name: "date rejects byte slice", paramType: "date", required: true, value: []byte("2026-12-12"), wantErr: true},
		{name: "date rejects int", paramType: "date", required: true, value: 123, wantErr: true},

		// datetime / timestamp
		{name: "datetime RFC3339", paramType: "datetime", required: true, value: "2026-12-12T10:00:00Z"},
		{name: "timestamp RFC3339Nano", paramType: "timestamp", required: true, value: "2026-12-12T10:00:00.123456Z"},
		{name: "datetime time.Time", paramType: "datetime", required: true, value: time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)},
		{name: "datetime rejects date-only", paramType: "datetime", required: true, value: "2026-12-12", wantErr: true},
		{name: "datetime rejects byte slice", paramType: "datetime", required: true, value: []byte("2026-12-12T00:00:00Z"), wantErr: true},
		{name: "datetime rejects int", paramType: "datetime", required: true, value: 123, wantErr: true},

		// array
		{name: "array any slice", paramType: "array", required: true, value: []any{"a", 1}},
		{name: "array string slice", paramType: "array", required: true, value: []string{"a", "b"}},
		{name: "array int slice", paramType: "array", required: true, value: []int{1, 2}},
		{name: "array rejects map", paramType: "array", required: true, value: map[string]any{}, wantErr: true},
		{name: "array rejects string", paramType: "array", required: true, value: "[]", wantErr: true},
		{name: "array rejects byte slice", paramType: "array", required: true, value: []byte("abc"), wantErr: true},

		// object
		{name: "object map", paramType: "object", required: true, value: map[string]any{"k": "v"}},
		{name: "object struct", paramType: "object", required: true, value: sampleObj{A: 1}},
		{name: "object rejects array", paramType: "object", required: true, value: []any{}, wantErr: true},
		{name: "object rejects string", paramType: "object", required: true, value: "{}", wantErr: true},

		// extension type
		{name: "extension accepts JSON-serializable", paramType: "uuid", required: true, value: "550e8400-e29b-41d4-a716-446655440000"},
		{name: "extension rejects non-JSON-serializable", paramType: "uuid", required: true, value: make(chan int), wantErr: true},
		{name: "extension rejects required nil", paramType: "uuid", required: true, value: nil, wantErr: true},
		{name: "extension allows optional nil", paramType: "uuid", required: false, value: nil},

		// optional parameters
		{name: "optional string allows explicit nil", paramType: "string", required: false, value: nil},
		{name: "optional string allows typed nil pointer", paramType: "string", required: false, value: (*string)(nil)},
		{name: "optional string rejects wrong non-nil type", paramType: "string", required: false, value: 42, wantErr: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			def := makeDef(tc.paramType, tc.required)
			_, err := runner.Execute(context.Background(), def, map[string]any{"p": tc.value})
			if (err != nil) != tc.wantErr {
				t.Fatalf("Execute() error = %v, wantErr = %v", err, tc.wantErr)
			}
		})
	}

	t.Run("optional omitted parameter", func(t *testing.T) {
		def := makeDef("string", false)
		if _, err := runner.Execute(context.Background(), def, nil); err != nil {
			t.Fatalf("Execute(omitted optional) error = %v", err)
		}
	})
}

func TestExecuteAndAttestErrorPaths(t *testing.T) {
	def, err := FromBundle(testBundle(t, testAttestedComputation), "computations/revenue")
	if err != nil {
		t.Fatal(err)
	}

	t.Run("nil runner", func(t *testing.T) {
		var nilRunner *Runner
		if _, err := nilRunner.Execute(context.Background(), def, map[string]any{"year": 2026}); err == nil {
			t.Fatal("nilRunner.Execute() error = nil")
		}
		if _, err := nilRunner.Attest(context.Background(), def, Receipt{Values: map[string]json.RawMessage{"job_id": json.RawMessage(`"1"`)}}); err == nil {
			t.Fatal("nilRunner.Attest() error = nil")
		}
	})

	t.Run("zero definition", func(t *testing.T) {
		runner := NewRunner()
		var zero Definition
		if _, err := runner.Execute(context.Background(), zero, nil); err == nil {
			t.Fatal("Execute(zero) error = nil")
		}
		if _, err := runner.Attest(context.Background(), zero, Receipt{}); err == nil {
			t.Fatal("Attest(zero) error = nil")
		}
	})

	t.Run("nil and canceled context", func(t *testing.T) {
		runner := NewRunner()
		_ = runner.RegisterExecutor("test", &testExecutor{})
		_ = runner.RegisterAttester("/attesters/revenue.go", &testAttester{})
		validReceipt := Receipt{Values: map[string]json.RawMessage{"job_id": json.RawMessage(`"1"`)}}

		//nolint:staticcheck // intentionally passing nil context to verify guard
		if _, err := runner.Execute(nil, def, map[string]any{"year": 2026}); err == nil {
			t.Fatal("Execute(nil ctx) error = nil")
		}
		//nolint:staticcheck // intentionally passing nil context to verify guard
		if _, err := runner.Attest(nil, def, validReceipt); err == nil {
			t.Fatal("Attest(nil ctx) error = nil")
		}

		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := runner.Execute(ctx, def, map[string]any{"year": 2026}); !errors.Is(err, context.Canceled) {
			t.Fatalf("Execute(canceled) error = %v, want context.Canceled", err)
		}
		if _, err := runner.Attest(ctx, def, validReceipt); !errors.Is(err, context.Canceled) {
			t.Fatalf("Attest(canceled) error = %v, want context.Canceled", err)
		}
	})

	t.Run("unregistered executor and attester", func(t *testing.T) {
		runner := NewRunner()
		if _, err := runner.Execute(context.Background(), def, map[string]any{"year": 2026}); err == nil {
			t.Fatal("Execute(unregistered) error = nil")
		}
		validReceipt := Receipt{Values: map[string]json.RawMessage{"job_id": json.RawMessage(`"1"`)}}
		if _, err := runner.Attest(context.Background(), def, validReceipt); err == nil {
			t.Fatal("Attest(unregistered) error = nil")
		}
	})

	t.Run("executor error and invalid receipts", func(t *testing.T) {
		cases := []struct {
			name string
			fn   func(context.Context, ExecutionRequest) (Receipt, error)
		}{
			{
				name: "executor error",
				fn: func(context.Context, ExecutionRequest) (Receipt, error) {
					return Receipt{}, fmt.Errorf("db unavailable")
				},
			},
			{
				name: "invalid receipt JSON",
				fn: func(context.Context, ExecutionRequest) (Receipt, error) {
					return Receipt{Values: map[string]json.RawMessage{"job_id": json.RawMessage("{bad")}}, nil
				},
			},
			{
				name: "empty receipt key",
				fn: func(context.Context, ExecutionRequest) (Receipt, error) {
					return Receipt{Values: map[string]json.RawMessage{
						"job_id": json.RawMessage(`"j1"`),
						" ":      json.RawMessage(`true`),
					}}, nil
				},
			},
			{
				name: "missing required receipt field",
				fn: func(context.Context, ExecutionRequest) (Receipt, error) {
					return Receipt{Values: map[string]json.RawMessage{"other": json.RawMessage(`1`)}}, nil
				},
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				runner := NewRunner()
				_ = runner.RegisterExecutor("test", funcExecutor{fn: tc.fn})
				if _, err := runner.Execute(context.Background(), def, map[string]any{"year": 2026}); err == nil {
					t.Fatalf("Execute(%s) error = nil", tc.name)
				}
			})
		}
	})

	t.Run("attest error paths and positive verdict", func(t *testing.T) {
		bNoAtt := testBundle(t, "---\ntype: Attested Computation\nruntime: test\n---\n# Computation\n```sql\nSELECT 1\n```\n")
		defNoAtt, err := FromBundle(bNoAtt, "computations/revenue")
		if err != nil {
			t.Fatal(err)
		}
		runner := NewRunner()
		if _, err := runner.Attest(context.Background(), defNoAtt, Receipt{}); err == nil {
			t.Fatal("Attest(no attester resource) error = nil")
		}

		// Invalid caller receipts
		_ = runner.RegisterAttester("/attesters/revenue.go", funcAttester{
			fn: func(context.Context, AttestationRequest) (Verdict, error) {
				return Verdict{OK: true}, nil
			},
		})
		if _, err := runner.Attest(context.Background(), def, Receipt{Values: map[string]json.RawMessage{
			"job_id": json.RawMessage(`not-json`),
		}}); err == nil {
			t.Fatal("Attest(invalid receipt JSON) error = nil")
		}
		if _, err := runner.Attest(context.Background(), def, Receipt{Values: map[string]json.RawMessage{
			"job_id": json.RawMessage(`"j1"`),
			"":       json.RawMessage(`1`),
		}}); err == nil {
			t.Fatal("Attest(empty receipt key) error = nil")
		}

		// Positive verdict preserves details
		validReceipt := Receipt{Values: map[string]json.RawMessage{"job_id": json.RawMessage(`"j1"`)}}
		runnerOK := NewRunner()
		_ = runnerOK.RegisterAttester("/attesters/revenue.go", funcAttester{
			fn: func(context.Context, AttestationRequest) (Verdict, error) {
				return Verdict{
					OK:      true,
					Message: "matched",
					Details: map[string]json.RawMessage{"rows": json.RawMessage(`12`)},
				}, nil
			},
		})
		verdict, err := runnerOK.Attest(context.Background(), def, validReceipt)
		if err != nil {
			t.Fatalf("Attest(positive) error = %v", err)
		}
		if !verdict.OK || verdict.Message != "matched" || string(verdict.Details["rows"]) != "12" {
			t.Fatalf("unexpected positive verdict: %+v", verdict)
		}

		// Attester error & invalid verdicts
		attCases := []struct {
			name string
			fn   func(context.Context, AttestationRequest) (Verdict, error)
		}{
			{
				name: "attester error",
				fn: func(context.Context, AttestationRequest) (Verdict, error) {
					return Verdict{}, fmt.Errorf("attestation failed")
				},
			},
			{
				name: "invalid detail JSON",
				fn: func(context.Context, AttestationRequest) (Verdict, error) {
					return Verdict{OK: true, Details: map[string]json.RawMessage{"d": json.RawMessage("{")}}, nil
				},
			},
			{
				name: "empty detail key",
				fn: func(context.Context, AttestationRequest) (Verdict, error) {
					return Verdict{OK: true, Details: map[string]json.RawMessage{" ": json.RawMessage("1")}}, nil
				},
			},
		}
		for _, tc := range attCases {
			t.Run(tc.name, func(t *testing.T) {
				r := NewRunner()
				_ = r.RegisterAttester("/attesters/revenue.go", funcAttester{fn: tc.fn})
				if _, err := r.Attest(context.Background(), def, validReceipt); err == nil {
					t.Fatalf("Attest(%s) error = nil", tc.name)
				}
			})
		}
	})
}

func TestRunnerConcurrency(t *testing.T) {
	def, err := FromBundle(testBundle(t, testAttestedComputation), "computations/revenue")
	if err != nil {
		t.Fatal(err)
	}

	runner := NewRunner()
	if err := runner.RegisterExecutor("test", funcExecutor{
		fn: func(_ context.Context, req ExecutionRequest) (Receipt, error) {
			yearJSON, _ := json.Marshal(req.Parameters["year"])
			return Receipt{Values: map[string]json.RawMessage{
				"job_id": yearJSON,
			}}, nil
		},
	}); err != nil {
		t.Fatal(err)
	}
	if err := runner.RegisterAttester("/attesters/revenue.go", funcAttester{
		fn: func(_ context.Context, req AttestationRequest) (Verdict, error) {
			return Verdict{
				OK:      true,
				Details: map[string]json.RawMessage{"job_id": req.Receipt.Values["job_id"]},
			}, nil
		},
	}); err != nil {
		t.Fatal(err)
	}

	const workers = 16
	var wg sync.WaitGroup
	wg.Add(workers * 2)

	for i := 0; i < workers; i++ {
		i := i
		go func() {
			defer wg.Done()
			receipt, err := runner.Execute(context.Background(), def, map[string]any{"year": 2020 + i})
			if err != nil {
				t.Errorf("concurrent Execute(%d) error = %v", i, err)
				return
			}
			verdict, err := runner.Attest(context.Background(), def, receipt)
			if err != nil {
				t.Errorf("concurrent Attest(%d) error = %v", i, err)
				return
			}
			if !verdict.OK {
				t.Errorf("concurrent Attest(%d) OK = false", i)
			}
		}()

		go func() {
			defer wg.Done()
			runtimeName := fmt.Sprintf("runtime-%d", i)
			attName := fmt.Sprintf("/attesters/%d.go", i)
			if err := runner.RegisterExecutor(runtimeName, &testExecutor{}); err != nil {
				t.Errorf("concurrent RegisterExecutor(%s) error = %v", runtimeName, err)
			}
			if err := runner.RegisterAttester(attName, &testAttester{}); err != nil {
				t.Errorf("concurrent RegisterAttester(%s) error = %v", attName, err)
			}
		}()
	}
	wg.Wait()
}
