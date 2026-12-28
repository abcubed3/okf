package harvester

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/abcubed3/okf/pkg/bundle"
)

func TestProtobufHarvester(t *testing.T) {
	protoContent := `
syntax = "proto3";

package test.v1;

// User represents a system user account.
message User {
  // Unique database identifier.
  string id = 1;
  string email = 2; // User email address
  
  /* Multiline comment
     representing age. */
  int32 age = 3;
}

// UserService coordinates user updates.
service UserService {
  // CreateUser registers a new user.
  rpc CreateUser(CreateUserRequest) returns (CreateUserResponse);
}

message CreateUserRequest {
  string email = 1;
}

message CreateUserResponse {
  User user = 1;
}
`

	tmpDir := t.TempDir()
	protoFile := filepath.Join(tmpDir, "test.proto")
	if err := os.WriteFile(protoFile, []byte(protoContent), 0644); err != nil {
		t.Fatalf("failed to write mock proto: %v", err)
	}

	h := NewProtobufHarvester(protoFile)
	concepts, err := h.Harvest(context.Background())
	if err != nil {
		t.Fatalf("Harvest failed: %v", err)
	}

	// We expect 4 concepts:
	// 1. Message test.v1.User
	// 2. Service test.v1.UserService
	// 3. Message test.v1.CreateUserRequest
	// 4. Message test.v1.CreateUserResponse
	if len(concepts) != 4 {
		t.Fatalf("expected 4 concepts, got %d", len(concepts))
	}

	var userMsg *bundle.Concept
	var userService *bundle.Concept
	for _, c := range concepts {
		switch c.ID {
		case "protobuf/test.v1.user":
			userMsg = c
		case "protobuf/test.v1.userservice":
			userService = c
		}
	}

	if userMsg == nil {
		t.Fatal("user message concept not found")
	}
	if userService == nil {
		t.Fatal("user service concept not found")
	}

	// Verify Message User Details
	if userMsg.Frontmatter.Type != "Protobuf Message" {
		t.Errorf("expected type 'Protobuf Message', got %q", userMsg.Frontmatter.Type)
	}
	if userMsg.Frontmatter.Desc != "User represents a system user account." {
		t.Errorf("expected desc 'User represents a system user account.', got %q", userMsg.Frontmatter.Desc)
	}
	if !strings.Contains(userMsg.Body, "id | string | 1 | Unique database identifier.") {
		t.Errorf("expected field id description details, got: %s", userMsg.Body)
	}
	if !strings.Contains(userMsg.Body, "email | string | 2 | User email address") {
		t.Errorf("expected field email inline description details, got: %s", userMsg.Body)
	}
	if !strings.Contains(userMsg.Body, "age | int32 | 3 |") || !strings.Contains(userMsg.Body, "representing age.") {
		t.Errorf("expected field age multiline comment details, got: %s", userMsg.Body)
	}

	// Verify Service UserService Details
	if userService.Frontmatter.Type != "Protobuf Service" {
		t.Errorf("expected type 'Protobuf Service', got %q", userService.Frontmatter.Type)
	}
	if userService.Frontmatter.Desc != "UserService coordinates user updates." {
		t.Errorf("expected desc 'UserService coordinates user updates.', got %q", userService.Frontmatter.Desc)
	}
	if !strings.Contains(userService.Body, "CreateUser") || !strings.Contains(userService.Body, "CreateUser registers a new user.") {
		t.Errorf("expected RPC CreateUser row, got: %s", userService.Body)
	}
}

func TestProtobufHarvesterStandardImportsAndMaps(t *testing.T) {
	protoContent := `
syntax = "proto3";

package acme.v1;

import "google/protobuf/empty.proto";
import "google/protobuf/timestamp.proto";

// Order represents a customer order.
message Order {
  string id = 1;
  google.protobuf.Timestamp created_at = 2;
  // Arbitrary key-value labels.
  map<string, string> labels = 3;
  // Line items keyed by SKU.
  map<string, LineItem> items = 4;

  // LineItem is a real nested message that should still be harvested.
  message LineItem {
    string sku = 1;
    int32 quantity = 2;
    map<string, google.protobuf.Timestamp> milestones = 3;
  }
}

service OrderService {
  rpc Ping(google.protobuf.Empty) returns (google.protobuf.Empty);
}
`

	tmpDir := t.TempDir()
	protoFile := filepath.Join(tmpDir, "order.proto")
	if err := os.WriteFile(protoFile, []byte(protoContent), 0644); err != nil {
		t.Fatalf("failed to write mock proto: %v", err)
	}

	h := NewProtobufHarvester(protoFile)
	concepts, err := h.Harvest(context.Background())
	if err != nil {
		t.Fatalf("Harvest failed: %v", err)
	}

	// Expect exactly 3 concepts:
	// 1. Message acme.v1.Order
	// 2. Message acme.v1.Order.LineItem (real nested message)
	// 3. Service acme.v1.OrderService
	// Synthetic map entries (LabelsEntry, ItemsEntry, MilestonesEntry) and imported
	// google.protobuf.* messages must NOT be emitted.
	if len(concepts) != 3 {
		var ids []string
		for _, c := range concepts {
			ids = append(ids, c.ID)
		}
		t.Fatalf("expected 3 concepts, got %d: %v", len(concepts), ids)
	}

	byID := make(map[string]*bundle.Concept, len(concepts))
	for _, c := range concepts {
		byID[c.ID] = c
	}

	orderMsg := byID["protobuf/acme.v1.order"]
	if orderMsg == nil {
		t.Fatal("expected concept protobuf/acme.v1.order")
	}
	if !strings.Contains(orderMsg.Body, "| created_at | google.protobuf.Timestamp | 2 |") {
		t.Errorf("expected created_at field with google.protobuf.Timestamp type, got:\n%s", orderMsg.Body)
	}
	if !strings.Contains(orderMsg.Body, "| labels | map<string, string> | 3 | Arbitrary key-value labels. |") {
		t.Errorf("expected scalar map field row, got:\n%s", orderMsg.Body)
	}
	if !strings.Contains(orderMsg.Body, "| items | map<string, acme.v1.Order.LineItem> | 4 | Line items keyed by SKU. |") {
		t.Errorf("expected message-value map field row, got:\n%s", orderMsg.Body)
	}

	lineItemMsg := byID["protobuf/acme.v1.order.lineitem"]
	if lineItemMsg == nil {
		t.Fatal("expected real nested message concept protobuf/acme.v1.order.lineitem")
	}
	if !strings.Contains(lineItemMsg.Body, "| milestones | map<string, google.protobuf.Timestamp> | 3 |") {
		t.Errorf("expected nested message map field row, got:\n%s", lineItemMsg.Body)
	}

	orderSvc := byID["protobuf/acme.v1.orderservice"]
	if orderSvc == nil {
		t.Fatal("expected service concept protobuf/acme.v1.orderservice")
	}
	if !strings.Contains(orderSvc.Body, "| Ping | [google.protobuf.Empty](google.protobuf.empty.md) | [google.protobuf.Empty](google.protobuf.empty.md) |") {
		t.Errorf("expected Ping RPC using google.protobuf.Empty, got:\n%s", orderSvc.Body)
	}
}

func TestProtobufHarvesterNonStandardMissingImportErrors(t *testing.T) {
	protoContent := `
syntax = "proto3";

package acme.v1;

import "third_party/missing.proto";

message Broken {
  string id = 1;
}
`

	tmpDir := t.TempDir()
	protoFile := filepath.Join(tmpDir, "broken.proto")
	if err := os.WriteFile(protoFile, []byte(protoContent), 0644); err != nil {
		t.Fatalf("failed to write mock proto: %v", err)
	}

	h := NewProtobufHarvester(protoFile)
	_, err := h.Harvest(context.Background())
	if err == nil {
		t.Fatal("expected compilation error for missing non-standard import, got nil")
	}
}

func TestProtobufHarvesterLocalImportPrecedence(t *testing.T) {
	tmpDir := t.TempDir()

	// Create a local override for google/protobuf/timestamp.proto containing a custom message.
	localStdDir := filepath.Join(tmpDir, "google", "protobuf")
	if err := os.MkdirAll(localStdDir, 0755); err != nil {
		t.Fatalf("failed to create local google/protobuf dir: %v", err)
	}
	localTimestamp := `
syntax = "proto3";
package google.protobuf;
message CustomLocalTimestamp {
  int64 epoch = 1;
}
`
	if err := os.WriteFile(filepath.Join(localStdDir, "timestamp.proto"), []byte(localTimestamp), 0644); err != nil {
		t.Fatalf("failed to write local timestamp.proto: %v", err)
	}

	mainProto := `
syntax = "proto3";
package acme.v1;
import "google/protobuf/timestamp.proto";
message Event {
  google.protobuf.CustomLocalTimestamp occurred_at = 1;
}
`
	mainFile := filepath.Join(tmpDir, "event.proto")
	if err := os.WriteFile(mainFile, []byte(mainProto), 0644); err != nil {
		t.Fatalf("failed to write event.proto: %v", err)
	}

	h := NewProtobufHarvester(mainFile)
	concepts, err := h.Harvest(context.Background())
	if err != nil {
		t.Fatalf("expected local import to take precedence over standard import, got error: %v", err)
	}
	if len(concepts) != 1 || concepts[0].ID != "protobuf/acme.v1.event" {
		t.Fatalf("unexpected concepts: %+v", concepts)
	}
	if !strings.Contains(concepts[0].Body, "| occurred_at | google.protobuf.CustomLocalTimestamp | 1 |") {
		t.Errorf("expected field referencing local override type, got:\n%s", concepts[0].Body)
	}
}
