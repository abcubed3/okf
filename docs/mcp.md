# Model Context Protocol (MCP)

The `okf` MCP server lets compatible AI clients inspect and query an OKF bundle at runtime. It exposes read-only tools, Markdown resources, and a prompt for exploring concepts and their relationships.

## Quick Agent Setup

Use `okf agent setup` to install the official OKF Agent Skill and merge the `okf-knowledge` MCP server entry into your client config without editing JSON by hand:

```bash
# Workspace onboarding for Claude Code and Cursor
okf agent setup --agent claude,cursor --bundle ./okf-bundle

# Global MCP registration for Claude Desktop
okf agent setup --agent claude-desktop --bundle ./okf-bundle

# Preview planned file changes without writing to disk
okf agent setup --agent auto --bundle ./okf-bundle --dry-run

# Connect to a hosted OKF Hub bundle via the remote stdio bridge
okf agent setup --agent claude --remote --bundle acme/core
```

Existing `mcpServers` entries and unrelated keys are preserved, a `.bak` backup is written before updating existing files (disable with `--no-backup`), and malformed JSON files are never overwritten.

## Running the MCP Server Manually

Start the server over Standard I/O:

```bash
okf mcp --transport stdio --bundle ./okf-bundle
```

For MCP clients that support Streamable HTTP, start the server on port `8080`:

```bash
okf mcp --transport http --port 8080 --bundle ./okf-bundle
```

The HTTP transport binds `127.0.0.1` by default (`--bind 127.0.0.1`) and defaults to port `8080`, so `--port` can be omitted to use that default. The local server is available at `http://127.0.0.1:8080` and validates the HTTP `Host` header against loopback hosts to prevent DNS rebinding.

To expose the HTTP server on a non-loopback interface (such as inside a container or shared network), specify `--bind` and configure a bearer token via the `OKF_MCP_TOKEN` environment variable (recommended over `--token` to avoid exposing secrets in process lists):

```bash
OKF_MCP_TOKEN=<secret> okf mcp --transport http --bind 0.0.0.0 --port 8080 --bundle ./okf-bundle
```

Non-loopback bindings refuse to start unless a bearer token is configured. Clients must authenticate using the `Authorization: Bearer <secret>` HTTP header.

## Capabilities

The MCP server registers the following tools, resources, and prompts.

### Tools

All tools are annotated as read-only, idempotent, and non-destructive.

| Tool                 | Arguments                                                                                            | Purpose and result                                                                                                                                                                                                                                                                                                                                                          |
| -------------------- | ---------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `list_concepts`      | `exclude_deprecated` (optional boolean; default `false`)                                             | Lists valid concepts with their IDs, types, titles, descriptions, tags, lifecycle status, trust tier, and `superseded_by` value.                                                                                                                                                                                                                                            |
| `search_concepts`    | `query`, `type`, `tag`, `exclude_deprecated` (all optional; last is a boolean defaulting to `false`) | Searches by query (ID, title, description, or tags) and/or filters by type or tag. Returns matching concept summaries. Supplied filters are combined.                                                                                                                                                                                                                       |
| `get_concept`        | `id` (required string)                                                                               | Returns a concept's frontmatter and body, along with its ID and path.                                                                                                                                                                                                                                                                                                       |
| `assemble_context`   | `id` (required string); `depth`, `direction`, `max_chars`, `format` (optional)                       | Assembles a graph neighborhood and returns its context, character/token totals, and included nodes. Defaults: depth `2`, direction `bidirectional`, character budget `16000`, format `xml`. Direction may be `outbound`, `inbound`, or `bidirectional`; format may be `xml` or `markdown`. Depth is clamped to `0`–`10`; a supplied `max_chars` is clamped to `1`–`200000`. |
| `export_agent_skill` | `name`, `description`, `tag`, `type`, `include_attestations` (all optional)                          | Compiles the bundle, optionally filtered by tag or type, into an Agent Skill document. The default name is `okf-domain-knowledge`; `include_attestations` defaults to `true`.                                                                                                                                                                                               |
| `ask_knowledge_base` | `query` (required string); `seed_concept`, `depth` (optional)                                        | Answers a natural-language question grounded in bundle concepts and attested computations. Depth defaults to `2` (`<= 0` uses the default; positive values are clamped to `1`–`10`). Returns the answer, chosen seed concept, referenced concepts, and attestations. |
| `get_bundle_graph`   | `exclude_deprecated` (optional boolean; default `false`)                                             | **App-only (`_meta.ui.visibility: ["app"]`)**. Returns bundle metadata, sorted concept nodes with trust/staleness signals, directed edges, type/tag facets, and `log.md` content for interactive UI views.                                                              |
| `validate_bundle`    | *(none)*                                                                                             | **App-only (`_meta.ui.visibility: ["app"]`)**. Runs offline `validator.ValidateBundle` conformance checks against the loaded bundle and returns issues with severity counts for the Governance UI tab.                                                                 |

Note: MCP clients that do not implement `_meta.ui.visibility` filtering will see all 8 tools in `tools/list`, including `get_bundle_graph` and `validate_bundle`.

For `assemble_context`, the server starts from the requested concept and traverses the graph using the selected direction and depth. `max_chars` also determines the estimated token budget at roughly one token per four characters. A `max_chars` value of zero is clamped to one; it does not disable the budget through this tool.

### Resources

| URI                   | MIME type                     | Contents                                                                                                                                    |
| --------------------- | ----------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------- |
| `okf://index`         | `text/markdown`               | Bundle title and description, available OKF version and license, and a sorted list of valid concepts with links to their concept resources. |
| `okf://concept/{+id}` | `text/markdown`               | The raw concept document, including frontmatter and body. For example: `okf://concept/tables/users`.                                        |
| `okf://graph.json`    | `application/json`            | Bundle metadata, sorted valid concept nodes (with trust tier and staleness signals), directed edges, type/tag facets, and `log.md` content. |
| `ui://okf/explorer`   | `text/html;profile=mcp-app`   | Interactive Knowledge Graph Explorer & Concept Inspector UI shell.                                                                          |
| `ui://okf/assembler`  | `text/html;profile=mcp-app`   | Interactive BFS Context Assembly Playground & Token Budget Simulator UI shell.                                                              |
| `ui://okf/qa`         | `text/html;profile=mcp-app`   | Grounded Q&A & Read-Only Attested Computation Inspector UI shell.                                                                           |
| `ui://okf/skill`      | `text/html;profile=mcp-app`   | Interactive Agent Skill (`SKILL.md`) filter and export workbench UI shell.                                                                  |

Reading a concept resource for an unknown ID returns an error.

### MCP Apps Interactive UI (`io.modelcontextprotocol/ui`)

When connected to an MCP Apps-capable host, `okf` advertises the `io.modelcontextprotocol/ui` server extension capability (`mimeTypes: ["text/html;profile=mcp-app"]`) and attaches `_meta.ui` only to the discovery tools so multi-step agent workflows do not render repeated iframes:

- **Discovery Tools with UI Metadata (`visibility: ["model", "app"]`)**: `list_concepts` and `search_concepts` point to `ui://okf/explorer` via `_meta.ui.resourceUri`.
- **Non-Triggering Model Tools**: `get_concept`, `assemble_context`, `export_agent_skill`, and `ask_knowledge_base` omit `_meta.ui` so calling them during multi-step workflows does not launch additional UI frames. Once the interactive shell is open, its tabs still invoke these tools over `bridge.callTool`, and all four `ui://okf/*` view resources remain available.
- **Antigravity Entrypoints (`com.google.antigravity/ui`)**: `list_concepts` also declares `_meta["com.google.antigravity/ui"].entrypoints` with `aux_pane` and `global` entrypoints (`title: "OKF Explorer"`), allowing Antigravity users to open the Knowledge Explorer directly from the side pane or sidebar.
- **App-Only Helper Tools (`visibility: ["app"]`)**: `get_bundle_graph` (returns the bundle graph, facets, and trust/staleness signals) and `validate_bundle` (runs offline `validator.ValidateBundle` checks for the Governance tab) are hidden from the LLM's model-facing tool list and marked read-only, idempotent, non-destructive, and closed-world.
- **Security & CSP**: Every `ui://okf/*` resource is self-contained (zero external CDNs, zero Node build steps) and declares `_meta.ui.csp` with empty `resourceDomains`, `connectDomains`, and `frameDomains` so all iframe communication runs exclusively over the `postMessage` JSON-RPC bridge. Attested Computations are inspected strictly read-only with parameter preview; queries are never executed from the UI.
- **Text-Only Client Fallback**: Text-only and CLI MCP clients ignore `_meta.ui` and continue receiving unchanged `TextContent` and `StructuredContent` payloads without any HTML leakage.

### Prompt

The server provides the `okf_concept_context` prompt:

| Argument | Required | Default | Description                                  |
| -------- | -------- | ------- | -------------------------------------------- |
| `id`     | Yes      | —       | Starting concept ID, such as `tables/users`. |
| `depth`  | No       | `2`     | Maximum graph-link depth to assemble.        |

The prompt assembles context from the graph around the requested concept, then returns a user message asking the model to summarize the concept, its metadata, and its relationships to other concepts.
