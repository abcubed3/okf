package computation

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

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
