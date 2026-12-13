# Package `mcp` (`pkg/server/mcp`)

## Overview

Package `mcp` (`github.com/abcubed3/okf/pkg/server/mcp`) implements the Model Context Protocol (MCP) server adapter (`okf-server` v1.0.0) for Open Knowledge Format bundles using `github.com/modelcontextprotocol/go-sdk/mcp`. It loads an OKF bundle from disk (`pkg/parser`), builds an in-memory relationship graph (`pkg/assembly`) and lowercase search index, watches non-hidden bundle directories via `fsnotify` for live hot-reloads on `.md` file changes, advertises the MCP Apps (`io.modelcontextprotocol/ui`) extension with embedded zero-CDN HTML views (`pkg/server/mcp/ui`), and serves MCP resources, prompts, and tools over standard I/O (`StartStdio`), streamable HTTP (`StartHTTP`), or remote relay (`RunRemoteBridge`).

## Interface

- `[mcp.go:Server]` — MCP server struct wrapping `*sdk.Server`, `bundlePath`, optional HTTP bearer/query `Token string`, an `atomic.Pointer[bundleSnapshot]` publishing immutable `*bundle.Bundle`, `*assembly.ConceptGraph`, and `searchTexts` snapshots for lock-free reads, and a writer-only `reloadMu sync.Mutex`.
- `[mcp.go:NewMCPServer]` — `func NewMCPServer(bundlePath string) (*Server, error)` resolving and parsing `bundlePath`, building the concept graph and search index, negotiating `io.modelcontextprotocol/ui` (`mimeTypes: ["text/html;profile=mcp-app"]`), and registering MCP capabilities:
  - Resources: `okf://index`, `okf://graph.json`, `ui://okf/explorer`, `ui://okf/assembler`, `ui://okf/qa`, `ui://okf/skill`, and resource template `okf://concept/{+id}`
  - Prompt `okf_concept_context` (arguments: `id`, optional `depth`)
  - Discovery Tools with UI Metadata (`_meta.ui.resourceUri: "ui://okf/explorer"`, `_meta.ui.visibility: ["model", "app"]`): `list_concepts` and `search_concepts` (`list_concepts` also declares `_meta["com.google.antigravity/ui"].entrypoints` for `aux_pane` and `global` launch surfaces)
  - Model Tools (no `_meta.ui`): `get_concept`, `assemble_context`, `export_agent_skill`, and `ask_knowledge_base`
  - App-Only Tools (`_meta.ui.visibility: ["app"]`): `get_bundle_graph` and `validate_bundle`
- `[ui_apps.go:GetBundleGraphArgs]` / `[ui_apps.go:GetBundleGraphResult]` — Input (`ExcludeDeprecated`) and output (`Title`, `Description`, `OKFVersion`, `License`, `Nodes`, `Edges`, `Types`, `Tags`, `LogMarkdown`) structs for the `get_bundle_graph` app-only tool and `okf://graph.json` resource.
- `[ui_apps.go:ValidateBundleArgs]` / `[ui_apps.go:ValidateBundleResult]` — Input and output (`Issues`, `ErrorCount`, `WarningCount`, `Valid`) structs for the `validate_bundle` app-only tool wrapping `validator.ValidateBundle`.
- `[ui/embed.go:RenderViewHTML]` — `func RenderViewHTML(view string) (string, error)` rendering self-contained HTML for `"explorer"`, `"assembler"`, `"qa"`, `"skill"`, or `"governance"` from embedded static assets (`index.html`, `app.css`, `bridge.js`, `markdown.js`, `graph.js`, `app.js`).
- `[mcp.go:Server.StartStdio]` — `func (s *Server) StartStdio(ctx context.Context) error` starting the `fsnotify` watcher and serving MCP over `sdk.StdioTransport`.
- `[mcp.go:Server.StartHTTP]` — `func (s *Server) StartHTTP(addr string) error` starting the `fsnotify` watcher and serving streamable HTTP (`sdk.NewStreamableHTTPHandler`) with localhost `Origin` validation and optional `Token` authentication.
- `[mcp.go:Server.StartWatcher]` — `func (s *Server) StartWatcher(ctx context.Context) error` watching non-hidden subdirectories under `bundlePath` and hot-reloading bundle state when `.md` files are created, modified, or removed.
- `[mcp.go:ListConceptsArgs]` / `[mcp.go:ListConceptsResult]` — Input (`ExcludeDeprecated`) and output structs for the `list_concepts` MCP tool.
- `[mcp.go:ConceptSummary]` — Summary DTO (`ID`, `Type`, `Title`, `Description`, `Tags`, `Status`, `TrustTier`, `SupersededBy`) returned by `list_concepts` and `search_concepts`.
- `[mcp.go:SearchConceptsArgs]` / `[mcp.go:SearchConceptsResult]` — Input (`Query`, `Type`, `Tag`, `ExcludeDeprecated`) and output structs for the `search_concepts` MCP tool.
- `[mcp.go:GetConceptArgs]` / `[mcp.go:GetConceptResult]` — Input (`ID`) and output (`ID`, `Path`, `Frontmatter`, `Body`, optional `TrustTier`, `ResolvedQuery`, `Citations`) structs for the `get_concept` MCP tool.
- `[mcp.go:AssembleContextArgs]` / `[mcp.go:AssembleContextResult]` — Input (`ID`, `Depth`, `Direction`, `MaxChars`, `Format`) and output (`Context`, `TotalTokens`, `TotalCharacters`, `Nodes`) structs for the `assemble_context` MCP tool.
- `[mcp.go:ExportAgentSkillArgs]` / `[mcp.go:ExportAgentSkillResult]` — Input (`Name`, `Description`, `Tag`, `Type`, `IncludeAttestations`) and output (`Name`, `SkillMarkdown`) structs for the `export_agent_skill` MCP tool.
- `[mcp.go:AskKnowledgeBaseArgs]` / `[mcp.go:AskKnowledgeBaseResult]` — Input (`Query`, `SeedConcept`, `Depth`) and output (`Query`, `Answer`, `SeedConcept`, `ReferencedConcepts`, `Attestations`, optional `Offline`) structs for the `ask_knowledge_base` MCP tool.

## Invariants

- `[mcp.go:Server]` — Publishes immutable `bundleSnapshot` values via `atomic.Pointer[bundleSnapshot]` so all resource, prompt, and tool read handlers execute lock-free while `reloadBundle` serializes background reloads with `reloadMu`.
- `[mcp.go:Server.reloadBundle]` — Preserves the last valid in-memory `bundleSnapshot` unchanged if `parser.ParseBundle` returns an error during hot-reload.
- `[mcp.go:Server.StartHTTP]` — Rejects HTTP requests carrying a non-empty `Origin` header with `403 Forbidden` unless `isAllowedLocalOrigin` parses a valid `http`/`https` origin with no userinfo/path/query/fragment and hostname `localhost`, `127.0.0.1`, or `::1`.
- `[mcp.go:Server.StartHTTP]` — When `s.Token` is non-empty, requires non-`OPTIONS` requests to supply a matching `?token=` query parameter or `Authorization: Bearer <token>` header, returning `401 Unauthorized` otherwise.
- `[mcp.go:Server.StartWatcher]` — Skips hidden directories (prefixed with `.` other than `.`) during `filepath.Walk` registration, debounces `Write`, `Create`, or `Remove` events for `.md` files (default `150ms`), and dispatches coalesced reloads to a single background worker via a 1-buffered notification channel.
- `[mcp.go:NewMCPServer]` — Prompt `okf_concept_context` requires a non-empty `"id"` argument (defaulting `depth` to `2`); resource `okf://concept/{+id}` and `get_concept` return an error if the requested concept ID is absent from `s.bundle`.
- `[mcp.go:Server.handleSearchConcepts]` — Applies case-insensitive exact matching on non-empty `Type` and `Tag` filters and requires all lowercase alphanumeric tokens from `Query` to match as substrings of `s.searchTexts[id]`.
- `[mcp.go:Server.handleAssembleContext]` — Clamps `Depth` to `[0, 10]` and `MaxChars` to `[1, 200000]`, deriving `opts.MaxTokens = opts.MaxCharacters / 4` whenever `MaxChars` is provided.
- `[mcp.go:Server.handleExportAgentSkill]` — Defaults skill `Name` to `"okf-domain-knowledge"` when nil/empty and `IncludeAttestations` to `true` when nil.
- `[mcp.go:Server.handleAskKnowledgeBase]` — Defaults traversal `Depth` to `2` when `args.Depth` is nil.
- `[ui_apps.go:uiResourceMeta]` — Enforces deny-by-default sandbox CSP on all `ui://okf/*` resources (`resourceDomains: []`, `connectDomains: []`, `frameDomains: []`) with zero external network dependencies.
- `[ui_apps.go:registerAppOnlyTools]` — Keeps `get_bundle_graph` and `validate_bundle` strictly read-only, idempotent, non-destructive, closed-world (`OpenWorldHint: false`), and restricted to `_meta.ui.visibility: ["app"]`.

## Side Effects

- `[mcp.go:NewMCPServer]` — Resolves `bundlePath` via `filepath.Abs` and reads/parses bundle files from disk via `parser.ParseBundle`.
- `[mcp.go:Server.StartWatcher]` — Walks `bundlePath` on disk, registers OS `fsnotify` descriptors, spawns a background watcher goroutine that mutates in-memory server state via `reloadBundle`, and writes status/error logs to `os.Stderr`.
- `[mcp.go:Server.reloadBundle]` — Re-reads and parses the OKF bundle directory from disk and logs reload outcomes to `os.Stderr`.
- `[mcp.go:Server.StartStdio]` — Starts the filesystem watcher, logs warnings to `os.Stderr`, and performs blocking JSON-RPC I/O over standard I/O (`sdk.StdioTransport`).
- `[mcp.go:Server.StartHTTP]` — Starts the filesystem watcher, logs warnings to `os.Stderr`, and binds a TCP listener at `addr` via `http.Server.ListenAndServe`.
- `[mcp.go:Server.handleAskKnowledgeBase]` — Invokes `ai.AskBundle`, issuing external Google Gemini API network requests when an API key is configured.
- `[ui_apps.go:Server.handleValidateBundle]` — Runs offline `validator.ValidateBundle(s.bundle, validator.Options{})` in memory without issuing remote Hub HTTP requests.

## Verification

- Run: `go test ./...` and `go test -race ./pkg/server/mcp/...` (includes `pkg/server/mcp/ui` Go tests and `node --test ui_test.cjs` JS unit tests when Node is available)
