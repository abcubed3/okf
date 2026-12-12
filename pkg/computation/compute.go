// Package computation loads OKF attested computations and runs them through
// explicitly registered executors and attesters.
package computation

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math/big"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/abcubed3/okf/pkg/bundle"
	"github.com/abcubed3/okf/pkg/parser"
)

// Executor runs the program in a definition using caller-supplied parameters.
type Executor interface {
	Execute(context.Context, ExecutionRequest) (Receipt, error)
}

// Attester verifies an execution receipt against its definition.
type Attester interface {
	Attest(context.Context, AttestationRequest) (Verdict, error)
}

// Definition is an immutable snapshot of an OKF Attested Computation.
// Its accessors return copies of mutable data.
type Definition struct {
	id         string
	runtime    string
	program    []byte
	parameters []bundle.Parameter
	executor   *bundle.Executor
	attester   *bundle.Attester
}

// ID returns the concept ID within its bundle.
func (d Definition) ID() string {
	return d.id
}

// Runtime returns the declared execution runtime.
func (d Definition) Runtime() string {
	return d.runtime
}

// Program returns a copy of the sanctioned computation text.
func (d Definition) Program() []byte {
	return append([]byte(nil), d.program...)
}

// Parameters returns a copy of the declared parameter metadata.
func (d Definition) Parameters() []bundle.Parameter {
	parameters := make([]bundle.Parameter, len(d.parameters))
	for i, parameter := range d.parameters {
		parameters[i] = parameter
		parameters[i].Extra = cloneStringAnyMap(parameter.Extra)
	}
	return parameters
}

// ExecutorSpec returns a copy of the executor metadata, if declared.
func (d Definition) ExecutorSpec() *bundle.Executor {
	if d.executor == nil {
		return nil
	}
	executor := *d.executor
	executor.Receipt = append([]string(nil), d.executor.Receipt...)
	executor.Extra = cloneStringAnyMap(d.executor.Extra)
	return &executor
}

// AttesterSpec returns a copy of the attester metadata, if declared.
func (d Definition) AttesterSpec() *bundle.Attester {
	if d.attester == nil {
		return nil
	}
	attester := *d.attester
	attester.Extra = cloneStringAnyMap(d.attester.Extra)
	return &attester
}

// ExecutionRequest contains the immutable definition and parameter values for a run.
type ExecutionRequest struct {
	Definition Definition
	Parameters map[string]any
}

// AttestationRequest contains the definition and receipt being verified.
type AttestationRequest struct {
	Definition Definition
	Receipt    Receipt
}

// Receipt carries executor-defined evidence as JSON fields.
type Receipt struct {
	Values map[string]json.RawMessage `json:"values,omitempty"`
}

// Verdict is the attester's result. A false OK is a completed, failed
// attestation and is not an execution error.
type Verdict struct {
	OK      bool                       `json:"ok"`
	Message string                     `json:"message,omitempty"`
	Details map[string]json.RawMessage `json:"details,omitempty"`
}

// Load parses a bundle and returns the identified Attested Computation.
func Load(ctx context.Context, bundlePath, conceptID string) (Definition, error) {
	if ctx == nil {
		return Definition{}, fmt.Errorf("context is nil")
	}
	b, err := parser.ParseBundle(ctx, bundlePath)
	if err != nil {
		return Definition{}, fmt.Errorf("parse computation bundle: %w", err)
	}
	return FromBundle(b, conceptID)
}

// FromBundle builds a computation definition from a concept already parsed
// into a bundle.
func FromBundle(b *bundle.Bundle, conceptID string) (Definition, error) {
	if b == nil {
		return Definition{}, fmt.Errorf("bundle is nil")
	}
	c, ok := b.GetConcept(conceptID)
	if !ok {
		return Definition{}, fmt.Errorf("concept %q not found in bundle", conceptID)
	}
	if c == nil {
		return Definition{}, fmt.Errorf("concept %q is nil", conceptID)
	}
	if c.ParseError != "" {
		return Definition{}, fmt.Errorf("parse concept %q: %s", conceptID, c.ParseError)
	}
	if !strings.EqualFold(strings.TrimSpace(c.Type()), bundle.AttestedComputationType) {
		return Definition{}, fmt.Errorf("concept %q is not an Attested Computation", conceptID)
	}

	runtime := strings.TrimSpace(c.Frontmatter.Runtime)
	if runtime == "" {
		return Definition{}, fmt.Errorf("attested computation %q has no runtime", conceptID)
	}

	program, err := c.ResolveComputation(b.Path)
	if err != nil {
		return Definition{}, fmt.Errorf("resolve computation %q: %w", conceptID, err)
	}
	if strings.TrimSpace(program) == "" {
		return Definition{}, fmt.Errorf("attested computation %q has no computation . This concept is not attestable.", conceptID)
	}

	// TODO: Reuse validator for bundle.Parameter
	parameters := append([]bundle.Parameter(nil), c.Frontmatter.Parameters...)
	seen := make(map[string]struct{}, len(parameters))
	for i, parameter := range parameters {
		name := strings.TrimSpace(parameter.Name)
		if name == "" {
			return Definition{}, fmt.Errorf("attested computation %q parameter %d has no name", conceptID, i)
		}
		if strings.TrimSpace(parameter.Type) == "" {
			return Definition{}, fmt.Errorf("attested computation %q parameter %q has no type", conceptID, name)
		}
		if _, exists := seen[name]; exists {
			return Definition{}, fmt.Errorf("attested computation %q has duplicate parameter %q", conceptID, name)
		}
		seen[name] = struct{}{}
		parameters[i].Name = name
	}

	definition := Definition{
		id:         c.ID,
		runtime:    runtime,
		program:    []byte(program),
		parameters: parameters,
	}
	if definition.id == "" {
		definition.id = conceptID
	}
	if c.Frontmatter.Executor != nil {
		executor := *c.Frontmatter.Executor
		executor.Receipt = append([]string(nil), executor.Receipt...)
		executor.Extra = cloneStringAnyMap(executor.Extra)
		definition.executor = &executor
	}
	if c.Frontmatter.Attester != nil {
		attester := *c.Frontmatter.Attester
		attester.Extra = cloneStringAnyMap(attester.Extra)
		definition.attester = &attester
	}
	for i := range definition.parameters {
		definition.parameters[i].Extra = cloneStringAnyMap(definition.parameters[i].Extra)
	}
	return definition, nil
}

// Runner dispatches computations to explicitly registered trusted
// implementations. Executors are selected by runtime; attesters by the
// attester resource string declared in the concept.
type Runner struct {
	mu        sync.RWMutex
	executors map[string]Executor
	attesters map[string]Attester
}

// NewRunner creates an empty runner.
func NewRunner() *Runner {
	return &Runner{
		executors: make(map[string]Executor),
		attesters: make(map[string]Attester),
	}
}

// RegisterExecutor registers an executor for a runtime name.
func (r *Runner) RegisterExecutor(runtime string, executor Executor) error {
	if r == nil {
		return fmt.Errorf("runner is nil")
	}
	runtime = normalizeRuntime(runtime)
	if runtime == "" {
		return fmt.Errorf("executor runtime is empty")
	}
	if isNil(executor) {
		return fmt.Errorf("executor for runtime %q is nil", runtime)
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.executors == nil {
		r.executors = make(map[string]Executor)
	}
	if _, exists := r.executors[runtime]; exists {
		return fmt.Errorf("executor for runtime %q is already registered", runtime)
	}
	r.executors[runtime] = executor
	return nil
}

// RegisterAttester registers an attester for an exact resource reference.
// The resource is treated as an identifier and is never fetched or executed.
func (r *Runner) RegisterAttester(resource string, attester Attester) error {
	if r == nil {
		return fmt.Errorf("runner is nil")
	}
	resource = strings.TrimSpace(resource)
	if resource == "" {
		return fmt.Errorf("attester resource is empty")
	}
	if isNil(attester) {
		return fmt.Errorf("attester for resource %q is nil", resource)
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.attesters == nil {
		r.attesters = make(map[string]Attester)
	}
	if _, exists := r.attesters[resource]; exists {
		return fmt.Errorf("attester for resource %q is already registered", resource)
	}
	r.attesters[resource] = attester
	return nil
}

// Execute validates parameters, selects the registered executor for the
// definition's runtime, and returns its receipt.
func (r *Runner) Execute(ctx context.Context, definition Definition, parameters map[string]any) (Receipt, error) {
	if err := validateDefinition(definition); err != nil {
		return Receipt{}, err
	}
	if err := validateParameters(definition, parameters); err != nil {
		return Receipt{}, err
	}
	if err := contextError(ctx); err != nil {
		return Receipt{}, err
	}

	executor, err := r.executorFor(definition.runtime)
	if err != nil {
		return Receipt{}, err
	}
	receipt, err := executor.Execute(ctx, ExecutionRequest{
		Definition: definition,
		Parameters: cloneParameters(parameters),
	})
	if err != nil {
		return Receipt{}, fmt.Errorf("execute computation %q: %w", definition.id, err)
	}
	if err := validateReceipt(definition, receipt); err != nil {
		return Receipt{}, fmt.Errorf("executor returned invalid receipt for %q: %w", definition.id, err)
	}
	return cloneReceipt(receipt), nil
}

// Attest sends a receipt to the explicitly registered attester declared by
// the definition. A negative verdict is returned without converting it to an
// error.
func (r *Runner) Attest(ctx context.Context, definition Definition, receipt Receipt) (Verdict, error) {
	if err := validateDefinition(definition); err != nil {
		return Verdict{}, err
	}
	if err := validateReceipt(definition, receipt); err != nil {
		return Verdict{}, fmt.Errorf("invalid receipt for computation %q: %w", definition.id, err)
	}
	if err := contextError(ctx); err != nil {
		return Verdict{}, err
	}
	if definition.attester == nil || strings.TrimSpace(definition.attester.Resource) == "" {
		return Verdict{}, fmt.Errorf("attested computation %q has no attester resource", definition.id)
	}

	attester, err := r.attesterFor(definition.attester.Resource)
	if err != nil {
		return Verdict{}, err
	}
	verdict, err := attester.Attest(ctx, AttestationRequest{
		Definition: definition,
		Receipt:    cloneReceipt(receipt),
	})
	if err != nil {
		return Verdict{}, fmt.Errorf("attest computation %q: %w", definition.id, err)
	}
	if err := validateVerdict(verdict); err != nil {
		return Verdict{}, fmt.Errorf("attester returned invalid verdict for %q: %w", definition.id, err)
	}
	return cloneVerdict(verdict), nil
}

func (r *Runner) executorFor(runtime string) (Executor, error) {
	if r == nil {
		return nil, fmt.Errorf("runner is nil")
	}
	r.mu.RLock()
	executor := r.executors[normalizeRuntime(runtime)]
	r.mu.RUnlock()
	if executor == nil {
		return nil, fmt.Errorf("no executor registered for runtime %q", runtime)
	}
	return executor, nil
}

func (r *Runner) attesterFor(resource string) (Attester, error) {
	if r == nil {
		return nil, fmt.Errorf("runner is nil")
	}
	resource = strings.TrimSpace(resource)
	r.mu.RLock()
	attester := r.attesters[resource]
	r.mu.RUnlock()
	if attester == nil {
		return nil, fmt.Errorf("no attester registered for resource %q", resource)
	}
	return attester, nil
}

func validateDefinition(definition Definition) error {
	if strings.TrimSpace(definition.id) == "" {
		return fmt.Errorf("computation definition has no concept ID")
	}
	if normalizeRuntime(definition.runtime) == "" {
		return fmt.Errorf("computation %q has no runtime", definition.id)
	}
	if len(bytes.TrimSpace(definition.program)) == 0 {
		return fmt.Errorf("computation %q has no program", definition.id)
	}
	return nil
}

func validateParameters(definition Definition, parameters map[string]any) error {
	declared := make(map[string]bundle.Parameter, len(definition.parameters))
	for _, parameter := range definition.parameters {
		declared[parameter.Name] = parameter
	}

	for name := range parameters {
		if _, ok := declared[name]; !ok {
			return fmt.Errorf("parameter %q is not declared by computation %q", name, definition.id)
		}
	}
	for _, parameter := range definition.parameters {
		name := parameter.Name
		value, supplied := parameters[name]
		if !supplied {
			if parameter.Required {
				return fmt.Errorf("required parameter %q is missing for computation %q", name, definition.id)
			}
			continue
		}
		if err := validateParameterValue(parameter.Type, value); err != nil {
			return fmt.Errorf("invalid parameter %q for computation %q: %w", name, definition.id, err)
		}
	}
	return nil
}

func validateParameterValue(parameterType string, value any) error {
	encoded, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("value is not JSON-serializable: %w", err)
	}
	decoder := json.NewDecoder(bytes.NewReader(encoded))
	decoder.UseNumber()
	var normalized any
	if err := decoder.Decode(&normalized); err != nil {
		return fmt.Errorf("decode JSON value: %w", err)
	}

	mismatch := func(expected string) error {
		return fmt.Errorf("expected %s, got %T", expected, value)
	}
	switch strings.ToLower(strings.TrimSpace(parameterType)) {
	case "string":
		if _, ok := normalized.(string); !ok {
			return mismatch("string")
		}
	case "integer", "int":
		number, ok := normalized.(json.Number)
		if !ok {
			return mismatch("integer")
		}
		rational, ok := new(big.Rat).SetString(number.String())
		if !ok || !rational.IsInt() {
			return mismatch("integer")
		}
	case "number", "float":
		if _, ok := normalized.(json.Number); !ok {
			return mismatch("number")
		}
	case "boolean", "bool":
		if _, ok := normalized.(bool); !ok {
			return mismatch("boolean")
		}
	case "date":
		date, ok := normalized.(string)
		if !ok {
			return mismatch("date string (YYYY-MM-DD)")
		}
		if _, err := time.Parse("2006-01-02", date); err != nil {
			return fmt.Errorf("expected date string (YYYY-MM-DD), got %q", date)
		}
	case "datetime", "timestamp":
		timestamp, ok := normalized.(string)
		if !ok {
			return mismatch("RFC3339 timestamp")
		}
		if _, err := time.Parse(time.RFC3339Nano, timestamp); err != nil {
			return fmt.Errorf("expected RFC3339 timestamp, got %q", timestamp)
		}
	case "array":
		if _, ok := normalized.([]any); !ok {
			return mismatch("array")
		}
	case "object":
		if _, ok := normalized.(map[string]any); !ok {
			return mismatch("object")
		}
	}
	return nil
}

func validateReceipt(definition Definition, receipt Receipt) error {
	for key, value := range receipt.Values {
		if strings.TrimSpace(key) == "" {
			return fmt.Errorf("receipt contains an empty field name")
		}
		if !json.Valid(value) {
			return fmt.Errorf("receipt field %q is not valid JSON", key)
		}
	}
	if definition.executor != nil {
		for _, required := range definition.executor.Receipt {
			if _, ok := receipt.Values[required]; !ok {
				return fmt.Errorf("required receipt field %q is missing", required)
			}
		}
	}
	return nil
}

func validateVerdict(verdict Verdict) error {
	for key, value := range verdict.Details {
		if strings.TrimSpace(key) == "" {
			return fmt.Errorf("verdict contains an empty detail name")
		}
		if !json.Valid(value) {
			return fmt.Errorf("verdict detail %q is not valid JSON", key)
		}
	}
	return nil
}

func contextError(ctx context.Context) error {
	if ctx == nil {
		return fmt.Errorf("context is nil")
	}
	return ctx.Err()
}

func normalizeRuntime(runtime string) string {
	return strings.ToLower(strings.TrimSpace(runtime))
}

func cloneParameters(parameters map[string]any) map[string]any {
	if parameters == nil {
		return nil
	}
	cloned := make(map[string]any, len(parameters))
	for key, value := range parameters {
		cloned[key] = cloneAny(value)
	}
	return cloned
}

func cloneValue(value reflect.Value) reflect.Value {
	if !value.IsValid() {
		return value
	}
	switch value.Kind() {
	case reflect.Interface:
		if value.IsNil() {
			return reflect.Zero(value.Type())
		}
		cloned := reflect.New(value.Type()).Elem()
		cloned.Set(cloneValue(value.Elem()))
		return cloned
	case reflect.Map:
		if value.IsNil() {
			return reflect.Zero(value.Type())
		}
		cloned := reflect.MakeMapWithSize(value.Type(), value.Len())
		iter := value.MapRange()
		for iter.Next() {
			cloned.SetMapIndex(iter.Key(), cloneValue(iter.Value()))
		}
		return cloned
	case reflect.Slice:
		if value.IsNil() {
			return reflect.Zero(value.Type())
		}
		cloned := reflect.MakeSlice(value.Type(), value.Len(), value.Len())
		for i := 0; i < value.Len(); i++ {
			cloned.Index(i).Set(cloneValue(value.Index(i)))
		}
		return cloned
	case reflect.Array:
		cloned := reflect.New(value.Type()).Elem()
		for i := 0; i < value.Len(); i++ {
			cloned.Index(i).Set(cloneValue(value.Index(i)))
		}
		return cloned
	default:
		return value
	}
}

func cloneReceipt(receipt Receipt) Receipt {
	cloned := Receipt{Values: make(map[string]json.RawMessage, len(receipt.Values))}
	for key, value := range receipt.Values {
		cloned.Values[key] = append(json.RawMessage(nil), value...)
	}
	if receipt.Values == nil {
		cloned.Values = nil
	}
	return cloned
}

func cloneVerdict(verdict Verdict) Verdict {
	cloned := Verdict{
		OK:      verdict.OK,
		Message: verdict.Message,
		Details: make(map[string]json.RawMessage, len(verdict.Details)),
	}
	for key, value := range verdict.Details {
		cloned.Details[key] = append(json.RawMessage(nil), value...)
	}
	if verdict.Details == nil {
		cloned.Details = nil
	}
	return cloned
}

func cloneStringAnyMap(values map[string]any) map[string]any {
	if values == nil {
		return nil
	}
	cloned := make(map[string]any, len(values))
	for key, value := range values {
		cloned[key] = cloneAny(value)
	}
	return cloned
}

func cloneAny(value any) any {
	if value == nil {
		return nil
	}
	return cloneValue(reflect.ValueOf(value)).Interface()
}

func isNil(value any) bool {
	if value == nil {
		return true
	}
	reflected := reflect.ValueOf(value)
	switch reflected.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return reflected.IsNil()
	default:
		return false
	}
}
