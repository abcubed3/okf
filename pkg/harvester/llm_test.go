package harvester

import (
	"context"
	"testing"

	"google.golang.org/genai"
)

func TestNewLLMClassifierAndClose(t *testing.T) {
	classifier, err := NewLLMClassifier(context.Background(), "test-api-key")
	if err != nil {
		t.Fatalf("NewLLMClassifier() error = %v", err)
	}
	if classifier.client == nil {
		t.Fatal("expected non-nil genai.Client")
	}
	if classifier.model != "gemini-1.5-flash" {
		t.Errorf("model = %q, want %q", classifier.model, "gemini-1.5-flash")
	}
	if classifier.config == nil {
		t.Fatal("expected non-nil GenerateContentConfig")
	}
	if classifier.config.ResponseMIMEType != "application/json" {
		t.Errorf("ResponseMIMEType = %q, want %q", classifier.config.ResponseMIMEType, "application/json")
	}
	schema := classifier.config.ResponseSchema
	if schema == nil || schema.Type != genai.TypeObject {
		t.Fatalf("expected TypeObject ResponseSchema, got %#v", schema)
	}
	for _, prop := range []string{"type", "title", "description", "tags"} {
		if _, ok := schema.Properties[prop]; !ok {
			t.Errorf("missing ResponseSchema property %q", prop)
		}
	}
	if err := classifier.Close(); err != nil {
		t.Errorf("Close() error = %v, want nil", err)
	}
}
