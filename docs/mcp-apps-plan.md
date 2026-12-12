# MCP Apps Interactive UI Extension — Implementation Plan

This document specifies and plans an **MCP Apps (`io.modelcontextprotocol/ui`) interactive UI extension** for the `okf` MCP server (`pkg/server/mcp`), enabling compatible MCP hosts to render interactive knowledge-graph, context-assembly, grounded Q&A, and agent-skill workflows directly alongside `okf`'s existing read-only MCP tools while preserving full backward compatibility for text-only MCP clients.

> **Status:** v1 Implemented. Rather than vendoring external `cytoscape.min.js` + `marked.min.js` (~400 KB), the shipped implementation in `okf/pkg/server/mcp/ui` uses zero-dependency embedded `graph.js` + `markdown.js` (~116 KiB across all 6 embedded UI assets). Note that the proposed architecture sections below retain their original planning labels.

---

## 1. Specification Grounding & Scope

### 1.1 Spec Provenance (Workspace Reality)

Exhaustive inspection of `/Users/abcubed3/okf-go/okf` (and the wider workspace) confirms that **no pre-existing `mcp-app`, `ext-apps`, or `ui://` specification document exists in `okf/`** (or in sibling workspace directories or git branches/tags). Rather than assuming an unstated specification, this plan formalizes the `okf` MCP Apps specification by combining three grounded sources:

1. **Official MCP Apps Extension (`@modelcontextprotocol/ext-apps` / `io.modelcontextprotocol/ui`)**: Defines `ui://` HTML resources (`text/html;profile=mcp-app`), tool `_meta.ui` linkage (`resourceUri`, `visibility`), sandboxed iframe CSP metadata (`_meta.ui.csp`), and the JSON-RPC `window.parent.postMessage` host-to-view bridge.
2. **Existing `okf/` Codebase Capabilities**:
   - MCP server (`pkg/server/mcp/mcp.go`, `pkg/server/mcp/remote_bridge.go`, `internal/cli/server.go`) built on `github.com/modelcontextprotocol/go-sdk v1.8.0` (`okf/go.mod`).
   - Interactive HTML portal (`pkg/generator/generator.go`, `pkg/generator/template.go`) implementing Cytoscape.js graph navigation, dark/light theming, OKF v0.3 trust/staleness badges, attested computation cards, citations, and backlinks.
   - Core domain, graph, assembly, validation, AI, skill, and asset-embedding packages (`pkg/bundle`, `pkg/assembly`, `pkg/validator`, `pkg/ai`, `pkg/skill`, `skills/embed.go`).
3. **Non-Normative Workspace Roadmap Context (Outside `okf/`)**: Concepts from `/Users/abcubed3/okf-go/ideas/roadmap.md` and `/Users/abcubed3/okf-go/ideas/hub/features.md` (Visual Graph Viewer, BFS Assembly Simulator, Token Budget Monitor) inform the user workflows, adapted to `okf/`'s read-only MCP tool invariants.

### 1.2 In-Scope (Read-Only v1) vs. Deferred Work

| Scope | Included in v1 Plan | Explicitly Deferred |
| --- | --- | --- |
| **Read-only exploration & simulation** | Graph explorer, concept/trust/provenance inspector, BFS context assembly & token budget simulator, grounded Q&A & attestation viewer, agent skill preview | Mutating/authoring UI (Concept Creator forms, bundle editing, `okf diff`/`merge`, `okf lint --migrate-v03` writes) |
| **Execution boundaries** | Inspecting `Attested Computation` metadata (`runtime`, `parameters`, `executor`, `attester`, `SanctionedQuery`) | Arbitrary SQL/script/executor execution from the MCP App UI |
| **Deployment targets** | Local `okf mcp --transport stdio` and `okf mcp --transport http` serving `ui://okf/*`; `RunRemoteBridge` (`pkg/server/mcp/remote_bridge.go`) is *relay-compatible* with `ui://` and `_meta.ui` JSON-RPC frames (no bridge code change needed, subject to `bridgeMaxMessageBytes = 10 MB`) | Hosted multi-tenant `hub/` MCP server parity (`hub/` is a separate Go module pinned to `go-sdk v0.4.0`, currently exposing `/api/mcp/sse` with no `/mcp/http` endpoint or `ui://` resources), which is required for live end-to-end `okf mcp --remote <org>/<bundle>` UI serving |
| **Build & packaging** | Pure Go `CGO_ENABLED=0` single binary with `//go:embed` static UI assets | Requiring Node.js/npm/Vite in `Taskfile.yml`, `.goreleaser.yaml`, or `.github/workflows/ci.yml` |

---

## 2. Protocol & Architecture Overview

### 2.1 SDK Readiness & Capability Negotiation (`go-sdk v1.8.0`)

`okf/go.mod` uses `github.com/modelcontextprotocol/go-sdk v1.8.0`. Direct inspection of `github.com/modelcontextprotocol/go-sdk/mcp` confirms native support for every primitive required by MCP Apps without upgrading or replacing the SDK:

- `sdk.ServerOptions.Capabilities` (`*sdk.ServerCapabilities`) exposes `Extensions map[string]any` (`json:"extensions,omitempty"`) and `(*ServerCapabilities).AddExtension(name string, settings map[string]any)`.
- `sdk.Tool`, `sdk.Resource`, `sdk.ResourceContents`, and `sdk.CallToolResult` all include `Meta` (`json:"_meta,omitempty"`).
- `(*sdk.Server).AddResource` accepts arbitrary scheme URIs such as `ui://okf/...`.

Currently, `NewMCPServer` in `pkg/server/mcp/mcp.go` passes `nil` as `ServerOptions` to `sdk.NewServer`. To advertise MCP Apps support:

```go
// Illustrative change in pkg/server/mcp/mcp.go (NewMCPServer)
caps := &sdk.ServerCapabilities{}
caps.AddExtension("io.modelcontextprotocol/ui", map[string]any{
    "mimeTypes": []string{"text/html;profile=mcp-app"},
})

sdkServer := sdk.NewServer(
    &sdk.Implementation{
        Name:    "okf-server",
        Version: "1.0.0",
    },
    &sdk.ServerOptions{
        Capabilities: caps,
        // Optional: if enabling (*sdk.Server).ResourceUpdated notifications for MCP hosts,
        // SubscribeHandler and UnsubscribeHandler must BOTH be set (or both nil; sdk.NewServer panics otherwise).
    },
)
```

> **SDK Behavior Note:** In `go-sdk v1.8.0`, when `ServerOptions.Capabilities` is non-nil, leaving `Tools`, `Resources`, and `Prompts` nil allows the SDK to infer them automatically as tools, resources, and prompts are registered, while overriding the default historical `{"logging":{}}` capability if `Logging` is nil (preserve `Logging: &sdk.LoggingCapabilities{}` only if existing clients expect it; current `TestMCPServer` does not depend on logging capability). In addition, `Server.capabilities()` enables `Capabilities.Resources.Subscribe = true` **only** when `ServerOptions.SubscribeHandler` is non-nil, and `sdk.NewServer` requires `SubscribeHandler` and `UnsubscribeHandler` to **both** be set (or **both** nil—setting only one panics); when both are nil, `resources/subscribe` is rejected and `(*sdk.Server).ResourceUpdated` delivers to zero sessions. `go-sdk v1.8.0` has no `(*sdk.Server).ResourceListChanged` method (`notifications/resources/list_changed` is emitted internally only by `AddResource`/`RemoveResources`/`AddResourceTemplate`/`RemoveResourceTemplates`).

### 2.2 `ui://` Resources, Tool `_meta.ui`, and Host-View Bridge

```
┌──────────────────────────────────────────────────────────────────────┐
│ MCP Host (Claude Desktop / VS Code / Cursor / Antigravity)           │
│                                                                      │
│  1. initialize  <──►  Capabilities.Extensions["io.modelcontextprotocol/ui"]
│  2. tools/list  <──►  Tool._meta.ui = { resourceUri, visibility }    │
│  3. resources/read("ui://okf/<view>")                                │
│         └──► returns text/html;profile=mcp-app + _meta.ui.csp        │
│                                                                      │
│  ┌────────────────────────────────────────────────────────────────┐  │
│  │ Sandboxed <iframe> (deny-by-default network/CDN CSP)           │  │
│  │                                                                │  │
│  │  • ui/initialize ─────────────────────────► Host               │  │
│  │  • ui/notifications/initialized ──────────► Host               │  │
│  │  • Host ──► ui/notifications/tool-input / tool-result          │  │
│  │  • Host ──► ui/notifications/host-context-changed (theme/size) │  │
│  │  • View ──► tools/call (e.g. get_concept, assemble_context)    │  │
│  │  • View ──► resources/read (e.g. okf://concept/{+id})          │  │
│  │  • View ──► ui/update-model-context (sync selected concept)    │  │
│  │  • View ──► ui/message / ui/open-link (prompt / external link) │  │
│  └────────────────────────────────────────────────────────────────┘  │
└───────────────────────────────────┬──────────────────────────────────┘
                                    │ MCP JSON-RPC (stdio / HTTP / remote bridge)
                                    ▼
┌──────────────────────────────────────────────────────────────────────┐
│ okf MCP Server (pkg/server/mcp)                                      │
│  • s.mu.RLock() reads s.bundle, s.graph, s.searchTexts               │
│  • StartWatcher (fsnotify) atomically swaps state on .md changes     │
│  • All tools preserve TextContent + StructuredContent + ReadOnlyHint │
└──────────────────────────────────────────────────────────────────────┘
```

#### Protocol Message Contract (`window.parent.postMessage` JSON-RPC 2.0)

1. **Initialization Handshake**:
   - View sends `ui/initialize` with app identity (`name`, `version`) and supported protocol version.
   - Host responds with host context (`theme`, container dimensions/viewport, `styles`, host capabilities).
   - View emits `ui/notifications/initialized` once listeners are ready; host holds `tool-input`/`tool-result` notifications until this notification arrives.
2. **Host-to-View Notifications**:
   - `ui/notifications/tool-input`: Full arguments when a linked tool is invoked.
   - `ui/notifications/tool-input-partial`: Optional streaming partial tool arguments; UI renders a non-destructive loading/pending badge until full `tool-result` arrives.
   - `ui/notifications/tool-result`: Receives the `CallToolResult` (`content` and `structuredContent`), hydrating the view immediately without an extra round-trip.
   - `ui/notifications/host-context-changed`: Updates theme (`light`/`dark`), CSS variables, or available viewport dimensions dynamically.
3. **View-to-Host Requests**:
   - `tools/call`: Invokes `okf` tools interactively (e.g., clicking a node calls `get_concept`; adjusting assembly sliders calls `assemble_context`).
   - `resources/read`: Reads `okf://index` or `okf://concept/{+id}` when raw Markdown/frontmatter inspection is requested.
   - `ui/update-model-context`: Syncs the user's currently focused concept ID, trust tier, or assembled context summary into the LLM's conversation context for follow-up turns.
   - `ui/message`: Sends an explicit user-triggered follow-up prompt (e.g., "Explain `tables/users` lineage" or "Run `ask_knowledge_base` about this concept").
   - `ui/open-link`: Delegates opening external `https://` citation or `resource` URLs to the host (subject to host confirmation; never opens arbitrary local/script schemes).

### 2.3 Graceful Fallback for Text-Only MCP Hosts

Clients that do **not** advertise `io.modelcontextprotocol/ui` in `ClientCapabilities.Extensions`—or CLI/headless MCP agents—continue working with zero behavioral regression:

- Every tool continues returning its existing `sdk.TextContent` (`Content`) and typed Go output struct (`StructuredContent`) unchanged.
- Non-UI clients ignore `Tool.Meta["ui"]` and do not need to read `ui://` resources.
- `okf://index`, `okf://concept/{+id}`, and `okf_concept_context` remain identical (`text/markdown` and `PromptMessage`).

### 2.4 Transport Parity & `fsnotify` Live Reload

| Entrypoint / Transport | Implementation Anchor | Compatibility Notes |
| --- | --- | --- |
| `okf mcp --transport stdio` | `internal/cli/server.go`, `Server.StartStdio` (`pkg/server/mcp/mcp.go`) | Shares the same `s.sdkServer`; `ui://` resources and `_meta.ui` metadata work identically. |
| `okf mcp --transport http` | `Server.StartHTTP` + `secureHandler` (`pkg/server/mcp/mcp.go`) | Preserves localhost/127.0.0.1 `Origin` CORS allowlist (`403` otherwise) and optional `s.Token` Bearer/`?token=` auth (`401` otherwise). Host reads `ui://` over Streamable HTTP MCP, not direct iframe HTTP fetches. |
| `okf mcp --remote <org>/<bundle>` | `RunRemoteBridge` (`pkg/server/mcp/remote_bridge.go`) | Relay-compatible as-is: transparently relays newline-delimited JSON-RPC (including `ui://` and `_meta.ui` frames) over HTTPS with `Mcp-Session-Id` and automatic `404` re-init, enforcing `bridgeMaxMessageBytes = 10 * 1024 * 1024` (10 MB; target embedded `ui://` HTML payloads <= 1.5 MB uncompressed). However, `--remote` targets `<host>/mcp/http?bundle=<bundleID>` on OKF Hub (`hub/`), whose MCP server upgrade (`go-sdk v0.4.0`, `/api/mcp/sse`, no `/mcp/http` or `ui://`) is explicitly deferred out of v1; live `--remote` UI serving awaits Hub MCP parity. |
| Live Reload (`fsnotify`) | `Server.StartWatcher` & `Server.reloadBundle` (`pkg/server/mcp/mcp.go`) | Watches non-hidden directories for `.md` `Write\|Create\|Remove` events and atomically swaps `s.bundle`, `s.graph`, and `s.searchTexts` under `s.mu.Lock()`. Parse errors preserve the last valid bundle. Because MCP hosts do not forward `notifications/resources/updated` directly into the `<iframe>` bridge (and `go-sdk v1.8.0` has no `(*sdk.Server).ResourceListChanged` method—`notifications/resources/list_changed` is only emitted internally on `AddResource`/`RemoveResources`/`AddResourceTemplate`/`RemoveResourceTemplates`), the UI's manual **Refresh** action (re-calling `list_concepts`, `get_concept`, and `okf://graph.json`) is the primary stale-data mechanism. Optionally calling `(*sdk.Server).ResourceUpdated` from `reloadBundle()` requires configuring `ServerOptions.SubscribeHandler` (and `UnsubscribeHandler`) so `Capabilities.Resources.Subscribe` is enabled, and notifies subscribed MCP *hosts* only. |

---

## 3. Concrete User Workflows Mapped to Existing `okf` Capabilities

All four core workflows below map directly onto existing `okf` MCP tools, resources, and `pkg/` services. Where an optional app-only helper tool enhances UX (such as graph edges or lint diagnostics), it is explicitly separated in Section 4.3.

### 3.1 Workflow 1: Knowledge Graph Explorer & Concept Inspector (`ui://okf/explorer`)

- **Bound Tools**: `list_concepts`, `search_concepts`, `get_concept`
- **Readable Resources**: `okf://index`, `okf://concept/{+id}`
- **Existing Domain & UI Anchors**: `pkg/bundle/concept.go` (`Frontmatter`, `TrustTier()`, `IsStale()`, `IsDeprecated()`, `CurrentVerifications()`, `Citations`), `pkg/assembly/graph.go` (`BuildGraph`), `pkg/generator/template.go` (3-pane layout, Cytoscape graph, search/type filter, detail panel, backlinks, citations).

**User Journey**:
1. User asks the host AI to *"list concepts"* or *"search for revenue concepts"* (`list_concepts` / `search_concepts`).
2. Host receives tool output with `_meta.ui.resourceUri = "ui://okf/explorer"` and opens the interactive Explorer view hydrated with `ui/notifications/tool-result`.
3. User filters interactively by:
   - Keyword query (`query`), concept `type`, `tag`, and `exclude_deprecated` (invoking `search_concepts` via `tools/call`).
   - Trust tier (`human-reviewed`, `machine-confirmed`, `unverified`), lifecycle `status` (`draft`, `stable`, `deprecated`), and staleness (`stale_after`).
4. Clicking a node or sidebar item invokes `get_concept` (`id`) and renders:
   - Type badge, title, ID, `resource`, `tags`, and normalized frontmatter metadata (normalizing `bundle.Frontmatter`'s `snake_case` JSON fields such as `stale_after`, `superseded_by`, and `usage_window` to the `camelCase` UI model from `pkg/generator/template.go`, and joining `trust_tier` from `list_concepts` or deriving it from `verified[]`/`generated.at`).
   - **OKF v0.3 Trust & Lifecycle Strip**: `status` pill, `superseded_by` jump link, `trust_tier` shield, and `stale_after` freshness indicator. Because `get_concept` performs an exact `s.bundle.GetConcept(args.ID)` lookup while `superseded_by` may hold a relative or bundle-root `.md` path (e.g., `/metrics/mrr_v2.md`, `../tables/users_v2.md`) or an external URL, callers must strip any `#fragment` and trailing `.md` suffix (matching `pkg/generator/template.go:1308`: `href.split('#')[0].replace(/\.md$/, '')`) **before** invoking `resolveConceptId()` (`pkg/generator/template.go:1383-1411`) when normalizing `superseded_by` or Markdown links for `get_concept`, and `http://`/`https://` targets must route through `ui/open-link`.
   - **Markdown Body, Backlinks & Provenance**: Rendered Markdown with internal relative `.md` links (normalized by stripping `#fragment` and trailing `.md` before `resolveConceptId()`) rewritten to in-app `get_concept` navigation, **Cited by** backlinks (from `okf://graph.json` or `get_bundle_graph`), and provenance from `frontmatter.sources[]` and `[^id]` footnotes. Note that current `GetConceptResult` omits legacy `c.Citations` (`[]bundle.Citation`) and returns external `frontmatter.computation` paths without resolving file contents via `c.ResolvedQuery(s.bundle.Path)`—see Section 4.4 for the v1 display vs. optional non-breaking field options.
5. Clicking **"Pin to Chat Context"** calls `ui/update-model-context` with the selected concept ID, trust tier, and summary so subsequent LLM turns stay anchored on what the user is inspecting.

### 3.2 Workflow 2: Context Assembly Playground & Token Budget Simulator (`ui://okf/assembler`)

- **Bound Tool**: `assemble_context` (complements prompt `okf_concept_context`)
- **Existing Domain & CLI Anchors**: `pkg/assembly/assembler.go` (`AssembleContext`, `AssemblyOptions`, `AssemblyResult`, `NodeStat`), `pkg/assembly/graph.go` (`ConceptGraph`), `internal/cli/assemble.go` (`renderTokenMonitor`).

**User Journey**:
1. Model or user invokes `assemble_context` for a seed concept (e.g., `id: "tables/users"`).
2. Host opens `ui://okf/assembler` hydrated with `AssemblyResult` (`context`, `totalTokens`, `totalCharacters`, `nodes[]`).
3. The view displays three coordinated panels:
   - **Traversal Controls**:
     - `id` selector (populated/searchable from `list_concepts`)
     - `depth` slider (`0..10`, matching `maxServerDepth = 10` in `mcp.go`)
     - `direction` segmented toggle (`outbound` | `inbound` | `bidirectional`)
     - `max_chars` slider/input (`1..200000`, matching `maxServerChars = 200000` in `mcp.go`; displays derived `maxTokens = max_chars / 4`)
     - `format` toggle (`xml` | `markdown`)
   - **Token Budget Monitor** (UI adaptation of `internal/cli/assemble.go:renderTokenMonitor`):
     - Overall progress bar (`totalTokens` / `derivedMaxTokens` and `totalCharacters` / `max_chars`).
     - Per-node breakdown table/bars from `nodes []assembly.NodeStat` (`id`, `tokens`, `characters`, `% of budget`), ordered by BFS inclusion; clicking any node opens it in the inspector or sets it as the new start ID.
   - **Assembled Output Preview**:
     - Syntax-highlighted XML (`<context>...</context>`) or Markdown preview with copy button and **"Send to Model Context"** (`ui/update-model-context`) or **"Ask AI about Assembled Context"** (`ui/message`).

### 3.3 Workflow 3: Grounded Q&A & Attested Computation Inspector (`ui://okf/qa`)

- **Bound Tool**: `ask_knowledge_base`
- **Existing Domain Anchors**: `pkg/ai/ask.go` (`AskBundle`, `AskOptions`, `AskResult`), `pkg/bundle/concept.go` (`SanctionedQuery()`, `ResolvedQuery()`, `Frontmatter.Runtime`, `Parameters`, `Executor`, `Attester`, legacy `Attestation`).

**User Journey**:
1. Model invokes `ask_knowledge_base` (`query`, optional `seed_concept`, `depth`).
2. `ui://okf/qa` receives `AskKnowledgeBaseResult` (`query`, `answer`, `seedConcept`, `referencedConcepts`, `attestations`) via `ui/notifications/tool-result`. Because `AskKnowledgeBaseResult.Attestations` (`pkg/server/mcp/mcp.go`) is `[]string` (resolved query strings only, without `runtime`, `parameters`, `executor`, `attester`, or concept IDs), `ui://okf/qa` hydrates full attestation metadata cards by issuing follow-up `get_concept` calls for `referencedConcepts` (and `seedConcept`).
3. The view renders:
   - **Synthesized Answer** (cleanly distinguishing Gemini-synthesized responses from `pkg/ai/ask.go`'s deterministic offline summary when `GEMINI_API_KEY` is unset).
   - **Grounding Trail**: Clickable `SeedConcept` chip (showing if `superseded_by` resolution redirected from a deprecated seed) and `ReferencedConcepts` chips that fetch `get_concept` inline or transition to `ui://okf/explorer`.
   - **Attested Computation Cards (Strictly Read-Only)**: Pairs `AskKnowledgeBaseResult.Attestations` (`[]string`, already resolved via `c.ResolvedQuery(b.Path)` by `pkg/ai.AskBundle`) with hydrated `get_concept` metadata for `referencedConcepts` (`type: Attested Computation` / `Attestation`) to display `runtime`, typed `parameters` schema (`name`, `type`, `required`), `executor.resource`, `attester.resource`, and the sanctioned SQL/computation block in read-only syntax highlighting with a parameter-preview builder (never executing queries from the UI; see Section 4.4 regarding external `computation:` file paths on direct `get_concept` inspection). Because `AskKnowledgeBaseResult.Attestations` (`[]string`) omits concept IDs while `get_concept` does not resolve external `computation:` files, when `referencedConcepts` contains `>= 2` external-file `Attested Computation` concepts (or an omitted `ResolvedQuery`), `ui://okf/qa` cannot unambiguously pair `Attestations[i]` to a specific concept card without optional `resolved_query` on `GetConceptResult`—so v1 renders unmatched resolved SQL strings in a fallback **"Verified Queries"** list alongside concept-level `get_concept` metadata cards (unless optional `resolved_query` is added per Section 4.4).
   - **Follow-up Input**: Allows refining `seed_concept` and `depth` (`0..10`) and re-running `ask_knowledge_base` via `tools/call`.

### 3.4 Workflow 4: Agent Skill Workbench (`ui://okf/skill`)

- **Bound Tool**: `export_agent_skill`
- **Existing Domain Anchors**: `pkg/skill/skill.go` (`ExportBundleToSkill`, `ExportOptions`), `pkg/server/mcp/mcp.go` (`handleExportAgentSkill`).

**User Journey**:
1. Model invokes `export_agent_skill` (`name`, `description`, `tag`, `type`, `include_attestations`).
2. `ui://okf/skill` renders the compiled `SKILL.md` (`ExportAgentSkillResult.SkillMarkdown`) with live filter controls:
   - `name` (defaults to `"okf-domain-knowledge"`), `description`
   - `tag` & `type` selectors (populated from concept summaries)
   - `include_attestations` toggle (defaults to `true`)
3. Toggling filters calls `export_agent_skill` via `tools/call`, shows resulting `SKILL.md` size/line count and rendered Markdown/raw preview, and surfaces clear inline feedback if a filter combination matches zero concepts (mirroring `ExportBundleToSkill` error behavior).

---

## 4. MCP Server & Data Contract Changes (`pkg/server/mcp`)

### 4.1 Server Initialization & File Layout

All server-side MCP changes live inside `pkg/server/mcp`:

| File | Status | Responsibility |
| --- | --- | --- |
| `pkg/server/mcp/mcp.go` | Existing (modify) | Initialize `ServerOptions.Capabilities` with `io.modelcontextprotocol/ui`; attach `_meta.ui` to tools; call `registerUIResources()` from `registerCapabilities()`; optionally configure `ServerOptions.SubscribeHandler`/`UnsubscribeHandler` if calling `(*sdk.Server).ResourceUpdated` from `reloadBundle()` (host-only notification). |
| `pkg/server/mcp/ui_apps.go` | **Proposed (to be created)** | Define UI constants (`uiExtensionID`, `uiMIMEType`, `ui://okf/*` URIs), CSP metadata helper, `registerUIResources()`, and any proposed app-only helper handlers (`get_bundle_graph`, `validate_bundle`). |
| `pkg/server/mcp/ui/embed.go` | **Proposed (to be created)** | `//go:embed` static UI shell and vendored JS/CSS assets (mirroring `skills/embed.go`). |
| `pkg/server/mcp/ui/*` | **Proposed (to be created)** | Self-contained HTML/CSS/JS application, MCP `postMessage` bridge client, and vendored libraries (no external CDN URLs). |
| `pkg/server/mcp/mcp_test.go` | Existing (modify) | Preserve existing tool/resource/prompt assertions; add assertions for `_meta.ui` and capability negotiation. |
| `pkg/server/mcp/ui_apps_test.go` | **Proposed (to be created)** | Unit/integration tests for `ui://` resources, CSP metadata, no-CDN invariant, app-only tools (if added), and non-UI client fallback. |

### 4.2 Existing Tools & Proposed `ui://` Resource Mapping

Existing tool names, input schemas, `commonToolAnnotation` (`ReadOnlyHint: true`, `IdempotentHint: true`, `DestructiveHint: false`, `OpenWorldHint: false`), `TextContent`, and `StructuredContent` remain **unchanged**. Only `sdk.Tool.Meta` is added:

| Resource / Tool | Type | `ui://` Resource URI | `_meta.ui.visibility` | Notes |
| --- | --- | --- | --- | --- |
| `list_concepts` | Existing Tool | `ui://okf/explorer` | `["model", "app"]` | Hydrates full concept list & type/tag facets. |
| `search_concepts` | Existing Tool | `ui://okf/explorer` | `["model", "app"]` | Hydrates filtered search results in explorer. |
| `get_concept` | Existing Tool | `ui://okf/explorer` | `["model", "app"]` | Opens explorer focused directly on `id` detail pane. |
| `assemble_context` | Existing Tool | `ui://okf/assembler` | `["model", "app"]` | Hydrates BFS node stats, token budget monitor, and XML/Markdown preview. |
| `ask_knowledge_base` | Existing Tool | `ui://okf/qa` | `["model", "app"]` | Hydrates answer, seed/referenced concept chips, and attestation cards. |
| `export_agent_skill` | Existing Tool | `ui://okf/skill` | `["model", "app"]` | Hydrates `SKILL.md` preview and filter workbench. |
| `ui://okf/explorer` | **Proposed Resource** | — | — | `MIMEType: "text/html;profile=mcp-app"`, `_meta.ui.csp` |
| `ui://okf/assembler` | **Proposed Resource** | — | — | `MIMEType: "text/html;profile=mcp-app"`, `_meta.ui.csp` |
| `ui://okf/qa` | **Proposed Resource** | — | — | `MIMEType: "text/html;profile=mcp-app"`, `_meta.ui.csp` |
| `ui://okf/skill` | **Proposed Resource** | — | — | `MIMEType: "text/html;profile=mcp-app"`, `_meta.ui.csp` |

> **Shared Shell Optimization:** Rather than maintaining four duplicate HTML apps, `ui://okf/explorer`, `ui://okf/assembler`, `ui://okf/qa`, and `ui://okf/skill` can all be served from one unified embedded HTML shell (`pkg/server/mcp/ui/index.html`) parameterized only by an injected initial view (`data-initial-view="explorer|assembler|qa|skill"`), allowing users to switch tabs seamlessly inside one mounted iframe while still giving each MCP tool its own dedicated `ui://` entry URI.

### 4.3 Optional Proposed Extensions (Strictly Separated from Existing 6 Tools)

Using only the existing 6 tools, the Explorer cannot render full graph edges (`OutLinks`/`InLinks` from `assembly.ConceptGraph`) without calling `get_concept` for every concept, and cannot display `pkg/validator.ValidateBundle` lint issues. Two optional **app-visibility** (`_meta.ui.visibility: ["app"]`) extensions solve this cleanly without cluttering the LLM's model-facing tool list:

1. **`get_bundle_graph` (Proposed Tool, visibility `["app"]`)**:
   - **Annotation**: `commonToolAnnotation` (`ReadOnlyHint: true`, `IdempotentHint: true`, `DestructiveHint: false`, `OpenWorldHint: false`).
   - **Input**: `exclude_deprecated *bool`
   - **Output (`GetBundleGraphResult`, Proposed)**:
     - `Title`, `Description`, `OKFVersion`, `License` (from `s.bundle`)
     - `Nodes []ConceptSummary` (extended or paired with `Stale bool`, `StaleAfter string`, `Runtime string`)
     - `Edges []GraphEdge` (`From`, `To` derived from `s.graph.Nodes[*].OutLinks` under `s.mu.RLock()`)
     - `Types []string`, `Tags []string`
     - `LogMarkdown string` (optional `s.bundle.LogFiles["log.md"].Body` if present, matching `pkg/generator/generator.go` update-log drawer)
   - **Alternative if strict 6-tool list invariant is preferred**: Serve the exact same JSON graph payload as an application-read MCP resource `okf://graph.json` (`MIMEType: "application/json"`, **Proposed**) via `resources/read`, keeping `ListTools` at exactly 6 tools and requiring zero changes to `TestMCPServer`'s `len(tools.Tools) != 6` assertion (`pkg/server/mcp/mcp_test.go:70`).

2. **`validate_bundle` (Proposed Tool, visibility `["app"]` — Phase 5 / Optional)**:
   - **Annotation**: `commonToolAnnotation` (`ReadOnlyHint: true`).
   - **Input**: Empty struct (local bundle already in `s.bundle`; offline/no remote Hub network call by default so `OpenWorldHint: false` stays true).
   - **Output**: Wraps `validator.ValidateBundle(s.bundle, validator.Options{})` returning `[]Issue` (`ConceptID`, `Path`, `Severity`, `Message`) and error/warning counts for a Governance & Lint Health panel.

**Recommendation on `TestMCPServer` (`mcp_test.go:70`)**: Start Phase 1–3 with `okf://graph.json` (**Proposed Resource**) so the existing 6-tool contract (`len(tools.Tools) == 6`) remains untouched during core UI delivery; promote `get_bundle_graph` / `validate_bundle` as `visibility: ["app"]` tools in Phase 5 with an explicit update to `TestMCPServer` asserting model-visible vs. app-only tool counts and annotations.

### 4.4 `ConceptSummary` & `GetConceptResult` Compatibility

Existing `ConceptSummary` (`mcp.go:454-463`) returns `ID`, `Type`, `Title`, `Description`, `Tags`, `Status`, `TrustTier`, and `SupersededBy`, while `GetConceptResult` (`mcp.go:605-610,630-635`) has `ID`, `Path`, `Frontmatter` (typed `interface{}` and populated with the value `c.Frontmatter` of type `bundle.Frontmatter`, not `*bundle.Frontmatter`), and `Body`. Implementers must account for three concrete contract details:

1. **`snake_case` vs. `camelCase` Normalization & `trust_tier`**: `bundle.Frontmatter` (`pkg/bundle/concept.go`) serializes JSON keys in `snake_case` (`stale_after`, `superseded_by`, `usage_window`, `okf_version`), whereas `pkg/generator/generator.go` (`ConceptJSON`) and `pkg/generator/template.go` expect `camelCase` (`staleAfter`, `supersededBy`, `usageWindow`, `trustTier`, `sanctionedQuery`). The MCP App UI adapter must normalize `get_concept` `frontmatter` fields from `snake_case` to its view model, and either join `trust_tier` from `list_concepts` (`ConceptSummary.TrustTier`) / `okf://graph.json` or derive it client-side from `verified[]` and `generated.at` (matching `Concept.TrustTier()` / `CurrentVerifications()`).
2. **External `frontmatter.computation` & Legacy `c.Citations`**: Current `GetConceptResult` omits legacy v0.1 `c.Citations` (`[]bundle.Citation` on `bundle.Concept`, whereas `frontmatter.sources[]` is present) and does **not** resolve external `frontmatter.computation` file paths via `c.ResolvedQuery(s.bundle.Path)`. For v1, either render external `frontmatter.computation` paths as read-only file references (while extracting inline `# Computation` fenced/indented blocks from `body` or legacy `frontmatter.attestation.query`) and source provenance from `frontmatter.sources[]`, **or** add optional non-breaking fields (e.g., `resolved_query`, `citations`, `trust_tier` with `omitempty`) to `GetConceptResult` / an app-only helper without modifying any existing JSON fields.
3. **`AskKnowledgeBaseResult.Attestations` Hydration (`mcp.go:792`)**: `AskKnowledgeBaseResult.Attestations` is `[]string` (resolved query strings only, omitting concept IDs), so `ui://okf/qa` must call `get_concept` for `referencedConcepts` (and `seedConcept`) to hydrate full `Attested Computation` metadata (`runtime`, `parameters`, `executor`, `attester`). Moreover, because `get_concept` does not resolve external `computation:` files, when `referencedConcepts` contains `>= 2` external-file `Attested Computation` concepts (or when a concept's `ResolvedQuery` returns empty and is omitted from `Attestations`), `ui://okf/qa` cannot unambiguously pair `Attestations[i]` to a specific concept card without optional `resolved_query` on `GetConceptResult`; unless optional `resolved_query` is added, v1 renders unmatched resolved SQL strings in a fallback **"Verified Queries"** list alongside concept-level `get_concept` metadata cards.

---

## 5. Frontend Bundle & Asset Strategy

### 5.1 Reusing `pkg/generator/template.go` Without Its Iframe Blockers

`pkg/generator/template.go` already proves the visual language for OKF bundles, but it cannot be loaded verbatim inside an MCP App iframe due to two architectural incompatibilities:

| Concern | Current `pkg/generator/template.go` | MCP App Strategy (`pkg/server/mcp/ui/`) |
| --- | --- | --- |
| **External CDNs** | Loads Google Fonts (`Inter`, `Fira Code`), `cytoscape@3.28.1`, and `marked@4.3.0` from `fonts.googleapis.com` / `cdn.jsdelivr.net`. | **Zero external network dependencies.** Vendor minified `cytoscape.min.js` and `marked.min.js` (or lightweight self-contained equivalents) directly inside `pkg/server/mcp/ui/` and inline/embed them via `//go:embed`. System UI / monospace font stacks (`ui-sans-serif`, `ui-monospace`) replace Google Fonts. |
| **Data Fetching** | Embeds `BundleJSONData` into `#okf-bundle-data` and calls `fetch('concepts/' + id + '.json')`. | Replaces `fetch()` with an **MCP App `postMessage` JSON-RPC bridge** (`callTool`, `readResource`, `updateModelContext`, `sendMessage`) + hydration from `ui/notifications/tool-result`. |
| **Theming & Layout** | Standalone full-viewport header + `html.dark` toggle + `history.replaceState` hash routing. | Preserves the CSS design tokens (`--bg`, `--surface`, `--border`, `--text`, `--muted`, `--accent`, `--c-dataset`, `--c-table`, `--c-metric`, `--c-playbook`) while binding `host-context-changed` theme/CSS vars and omitting `history.replaceState` mutations incompatible with `srcdoc` iframes. |

### 5.2 Embedding & Build Pipeline Compatibility

- **Pattern**: Mirror `skills/embed.go` using `pkg/server/mcp/ui/embed.go` (**Proposed**):
  - `//go:embed all:dist` (or `index.html`, `app.js`, `app.css`, `vendor/*.js`) exposing a Go `embed.FS` or helper `RenderViewHTML(view string) (string, error)` that injects the vendored scripts/styles cleanly into a single self-contained HTML string returned in `ResourceContents.Text`.
- **Single-Binary & CI Guarantees**:
  - Preserves `CGO_ENABLED=0` in `.goreleaser.yaml`, `Containerfile` (`gcr.io/distroless/static-debian13:nonroot`), `Taskfile.yml` (`task build`, `task test`, `task lint`, `task cross-compile`), and `.github/workflows/ci.yml`.
  - Requires **zero** Node.js or npm toolchain step in Go builds or CI. (If TypeScript or a JS bundler is ever used by contributors to refresh vendored assets, the compiled static bundle is committed under `pkg/server/mcp/ui/` and standard `go build` / `go test` only consumes the embedded static files.)
- **Payload Size Budget**:
  - Cytoscape (~320 KB min / ~105 KB gz) + marked (~35 KB min) + OKF app CSS/JS (~40 KB) totals ~400 KB uncompressed HTML, staying comfortably below `bridgeMaxMessageBytes` (`10 MB` in `pkg/server/mcp/remote_bridge.go`) and keeping `resources/read` fast over stdio and Streamable HTTP.

---

## 6. Security, CSP & Invariants

### 6.1 Deny-by-Default Sandbox CSP (`_meta.ui.csp`)

When registering `ui://okf/*` resources (and returning `ResourceContents`), set `_meta.ui` on `sdk.Resource` and `sdk.ResourceContents`:

```json
{
  "ui": {
    "prefersBorder": true,
    "csp": {
      "resourceDomains": [],
      "connectDomains": [],
      "frameDomains": []
    }
  }
}
```

- Empty `resourceDomains`, `connectDomains`, and `frameDomains` enforce **zero outbound network requests** from the sandboxed iframe; all communication flows exclusively through the host-mediated `postMessage` JSON-RPC bridge.
- Works reliably in strict enterprise, air-gapped, and offline MCP hosts.

### 6.2 XSS, Sanitization & Safe Link Handling

1. **HTML Escaping**: Retain the `esc()` DOM text-encoding helper from `pkg/generator/template.go` for all frontmatter fields, concept IDs, tags, attestation parameters, and validator messages.
2. **Markdown Rendering Hardening**: Because OKF bundle files can originate from untrusted repositories or `okf harvest web`, configure `marked` with raw HTML disabled/escaped (or sanitize rendered HTML with an explicit element/attribute allowlist removing `<script>`, `<iframe>`, `on*` attributes, and `javascript:`/`data:` URLs) before assigning `innerHTML`.
3. **Link & Citation Routing**:
   - Relative `.md` links resolve inside the app via `get_concept` / `okf://concept/{+id}`.
   - External links allow only `http://` and `https://` schemes and delegate navigation through `ui/open-link` rather than unfiltered `<a href>`.
4. **JSON Injection Safety**: Avoid interpolating untrusted strings directly into inline `<script>` tags; pass initial state via `ui/notifications/tool-result` or HTML `data-*` attributes / JSON-escaped `<script type="application/json">` with `</script>` sequence escaping (`html/template` or `json.Marshal` escaping `<`, `>`, `&`).

### 6.3 Read-Only & Transport Invariants

- **Read-Only Guarantee**: All existing tools and proposed Phase 5 helper tools (`get_bundle_graph`, `validate_bundle`) must keep `commonToolAnnotation` (`ReadOnlyHint: true`, `IdempotentHint: true`, `DestructiveHint: false`, `OpenWorldHint: false`).
- **Attested Computation Non-Execution**: `ui://okf/qa` and `ui://okf/explorer` inspect `Runtime`, `Parameters`, `Executor`, `Attester`, and `SanctionedQuery` read-only. They must never invoke shells, BigQuery/Spanner drivers, or Python attesters.
- **HTTP & Bridge Security**: `StartHTTP`'s localhost `Origin` check and `s.Token` auth in `pkg/server/mcp/mcp.go`, and `RunRemoteBridge`'s HTTPS enforcement for non-loopback hosts in `pkg/server/mcp/remote_bridge.go`, remain unchanged and protect all `ui://` and `tools/call` traffic.

---

## 7. Phased Execution Plan & Task Breakdown

### Dependency Order

```
Phase 1: Server Capabilities & ui:// Plumbing (pkg/server/mcp)
   │
   ▼
Phase 2: Embedded UI Shell, Vendored Assets & postMessage Bridge
   │
   ├──────────────────────────────┐
   ▼                              ▼
Phase 3: Graph Explorer &     Phase 4: Grounded Q&A &
Assembly Playground Views      Skill Workbench Views
   │                              │
   └──────────────┬───────────────┘
                  ▼
Phase 5: Optional App-Only Graph/Lint Tools & Docs Sync
```

### Phase 1: MCP Apps Capability Negotiation & `ui://` Resource Plumbing

- **Goal**: Enable `io.modelcontextprotocol/ui` extension negotiation, register `ui://okf/*` resources (with placeholder/minimal HTML initially or hooked to embedded UI), and attach `_meta.ui.resourceUri` to existing tools without breaking any existing test.
- **Target Files**:
  - `pkg/server/mcp/mcp.go` (modify `NewMCPServer`, `registerCapabilities`)
  - `pkg/server/mcp/ui_apps.go` (**Proposed**)
  - `pkg/server/mcp/mcp_test.go` (add capability & `_meta.ui` checks)
- **Acceptance Criteria**:
  - `InitializeResult.Capabilities.Extensions["io.modelcontextprotocol/ui"]` is advertised when negotiated.
  - `ListTools` still returns the 6 existing tools with `commonToolAnnotation` intact plus `_meta.ui.resourceUri`.
  - `ListResources` includes `ui://okf/explorer`, `ui://okf/assembler`, `ui://okf/qa`, and `ui://okf/skill` with `MIMEType: "text/html;profile=mcp-app"`.
  - Existing text-only `CallTool` tests pass unchanged.
- **Rollback**: Guard registration behind a small helper in `ui_apps.go`; reverting removes `ServerOptions.Capabilities` and `Tool.Meta`.

### Phase 2: Self-Contained Embedded UI Shell & `postMessage` JSON-RPC Bridge

- **Goal**: Build `pkg/server/mcp/ui/` with `//go:embed`, vendored `cytoscape.min.js` + `marked.min.js` (zero CDNs), CSS design tokens from `pkg/generator/template.go`, a `snake_case`-to-view-model frontmatter adapter (plus `resolveConceptId()` path normalization after stripping any `#fragment` and trailing `.md` suffix per `pkg/generator/template.go:1308`), host theme/viewport listeners, and the `postMessage` bridge (`ui/initialize`, `ui/notifications/initialized`, `tool-input`, `tool-result`, `host-context-changed`, `tools/call`, `resources/read`, `ui/update-model-context`, `ui/message`, `ui/open-link`). Also expose `okf://graph.json` (**Proposed Resource**) for single-shot graph edge hydration.
- **Target Files**:
  - `pkg/server/mcp/ui/embed.go` (**Proposed**)
  - `pkg/server/mcp/ui/index.html`, `app.js`, `app.css`, `vendor/` (**Proposed**)
  - `pkg/server/mcp/ui_apps.go` (**Proposed**)
  - `pkg/server/mcp/ui_apps_test.go` (**Proposed**)
- **Acceptance Criteria**:
  - `ReadResource("ui://okf/explorer")` returns valid self-contained HTML with `_meta.ui.csp` empty domain arrays and zero `https://` CDN `<script>`/`<link>` tags.
  - Payload size stays well under `bridgeMaxMessageBytes` (`10 MB`).
  - `go build` / `CGO_ENABLED=0` succeeds with no Node.js dependency.

### Phase 3: Workflow 1 (Explorer) & Workflow 2 (Context Assembly Playground)

- **Goal**: Implement the interactive Graph Explorer + Concept Inspector (`ui://okf/explorer`) and BFS Assembly Playground + Token Budget Simulator (`ui://okf/assembler`) backed by `okf://graph.json`, `list_concepts`, `search_concepts`, `get_concept`, and `assemble_context`.
- **Target Files**:
  - `pkg/server/mcp/ui/app.js`, `app.css` (**Proposed**)
  - `pkg/server/mcp/ui_apps_test.go` (**Proposed**)
- **Acceptance Criteria**:
  - Explorer renders Cytoscape graph layouts (`cose`, `concentric`, `breadthfirst`, `circle`, `grid`), search/type/tag/status/trust filters, v0.3 trust/staleness/`superseded_by` badges (stripping `#fragment` and trailing `.md` per `pkg/generator/template.go:1308` before calling `resolveConceptId()` for local `superseded_by` and Markdown link targets, and routing `http(s)` targets via `ui/open-link`), sanitized Markdown, backlinks, `frontmatter.sources[]` provenance (plus legacy `citations` if surfaced per §4.4), and `ui/update-model-context` pin button.
  - Assembler exposes `depth` (`0..10`), `direction`, `max_chars` (`1..200000`), and `format` (`xml`|`markdown`), renders per-node `NodeStat` token/character budget bars, and previews formatted XML/Markdown output.

### Phase 4: Workflow 3 (Grounded Q&A & Attestations) & Workflow 4 (Skill Workbench)

- **Goal**: Implement `ui://okf/qa` (bound to `ask_knowledge_base`, hydrating concept metadata via `get_concept`) and `ui://okf/skill` (bound to `export_agent_skill`).
- **Target Files**:
  - `pkg/server/mcp/ui/app.js`, `app.css` (**Proposed**)
  - `pkg/server/mcp/ui_apps_test.go` (**Proposed**)
- **Acceptance Criteria**:
  - Q&A view renders grounded answers, offline-mode notice when applicable, clickable `SeedConcept` and `ReferencedConcepts`, and read-only `Attested Computation` cards (`runtime`, `parameters`, `executor`, `attester`, and resolved query text from `AskKnowledgeBaseResult.Attestations` paired with `get_concept` hydration on `referencedConcepts`, falling back to a **"Verified Queries"** list for unmatched resolved SQL strings when `>= 2` external-file `Attested Computation` concepts or omitted `ResolvedQuery` results prevent unambiguous pairing without optional `resolved_query` on `GetConceptResult`).
  - Skill Workbench lets users adjust `name`, `description`, `tag`, `type`, `include_attestations`, calls `export_agent_skill`, previews `SKILL.md`, and handles 0-match errors cleanly.

### Phase 5: Optional App-Only Validation Tool & Documentation Sync

- **Goal**: Optionally add `validate_bundle` (**Proposed Tool**, `_meta.ui.visibility: ["app"]`) wrapping `pkg/validator.ValidateBundle(s.bundle, validator.Options{})` (and optionally promote `get_bundle_graph`), add a Governance/Lint tab in the UI, and update repository documentation.
- **Target Files**:
  - `pkg/server/mcp/ui_apps.go` (**Proposed**), `pkg/server/mcp/mcp_test.go`, `pkg/server/mcp/ui_apps_test.go` (**Proposed**)
  - `docs/mcp.md` (document `ui://` resources, extension capability, and fallback behavior)
  - `pkg/server/mcp/README.md` (update `Overview`, `Interface`, `Invariants`, `Side Effects` per 6-section contract)
- **Acceptance Criteria**:
  - All `go test ./...`, `go vet ./...`, `task lint`, and `task build` checks pass.
  - `docs/mcp.md` and `pkg/server/mcp/README.md` accurately reflect implemented symbols and invariants.

---

## 8. Testing & Verification Plan

### 8.1 Automated Go Tests (`pkg/server/mcp`)

Use the existing `newTestSession(t)` in-memory transport harness (`pkg/server/mcp/mcp_test.go:13-36`) plus HTTP/bridge checks:

1. **Capability Negotiation**: Connect with `ClientOptions{Capabilities: ...}` advertising `io.modelcontextprotocol/ui`; verify `session.InitializeResult().Capabilities.Extensions["io.modelcontextprotocol/ui"]` contains `mimeTypes: ["text/html;profile=mcp-app"]`.
2. **UI Resource Listing & Content**: Verify `ListResources` includes `ui://okf/{explorer,assembler,qa,skill}` (and `okf://graph.json` if added), `MIMEType == "text/html;profile=mcp-app"`, `_meta.ui.csp` has empty external domain lists, HTML contains zero external `https://` `<script>`/`<link>` tags, and payload size is `< 2 MB` (well below `bridgeMaxMessageBytes`).
3. **Tool Metadata & Backward Compatibility**:
   - Verify `ListTools` tools retain `ReadOnlyHint: true`, `IdempotentHint: true`, `DestructiveHint: false`, `OpenWorldHint: false`, and carry `_meta.ui.resourceUri`.
   - Connect a plain client without extension capabilities (`sdk.NewClient(..., nil)`) and verify all 6 tools return valid `TextContent` and `StructuredContent` (`TestMCPServer*` suite passes without regression).
4. **Live Reload (`fsnotify`) & Concurrency**: Run `go test -race ./pkg/server/mcp/...` while triggering `reloadBundle()` concurrent with `ReadResource("ui://okf/explorer")` and `ReadResource("okf://graph.json")`.

### 8.2 Verification Commands

Run from `/Users/abcubed3/okf-go/okf`:

```bash
# Unit & integration tests (with race detector on MCP server)
go test ./...
go test -race ./pkg/server/mcp/...

# Static analysis & formatting
go vet ./...
gofmt -l .

# Single-binary & cross-platform static builds (CGO_ENABLED=0)
task lint
task build
CGO_ENABLED=0 go build ./cmd/okf
```

### 8.3 Manual End-to-End MCP Host Smoke Checklist

1. **Stdio Host**: Configure an MCP Apps-capable host (e.g., VS Code / Claude Desktop / Cursor) with `okf mcp --transport stdio --bundle ./testdata/bundles/v0_3-example`; call `list_concepts`, `assemble_context`, `ask_knowledge_base`, and `export_agent_skill`, confirming interactive iframe rendering, dark/light theme sync, node navigation, and `ui/update-model-context`.
2. **HTTP Transport**: Start `okf mcp --transport http --port 8080 --bundle ./testdata/bundles/v0_3-example`, verify localhost CORS and Bearer token enforcement, and confirm `ui://` rendering works with zero browser console CSP errors.
3. **Remote Bridge**: Verify `RunRemoteBridge` (`pkg/server/mcp/remote_bridge.go`) relays `resources/read` (`ui://okf/*`) and `tools/call` cleanly against a local/mock `/mcp/http` Streamable HTTP test server within the `bridgeMaxMessageBytes` (`10 MB`) frame limit in v1 (deferring live OKF Hub `okf mcp --remote <org>/<bundle>` end-to-end smoke testing until Hub MCP parity).
4. **Text-Only Client Fallback**: Connect a non-UI MCP client (e.g., `mcp` CLI or text-only agent) and verify every tool response remains clean, complete Markdown/XML/JSON without HTML leakage.
