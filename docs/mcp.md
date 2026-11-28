# Model Context Protocol (MCP)

The `okf` MCP server lets compatible AI clients inspect and query an OKF bundle at runtime. It exposes read-only tools, Markdown resources, and a prompt for exploring concepts and their relationships.

## Running the MCP Server

Start the server over Standard I/O:

```bash
okf mcp --transport stdio --bundle ./okf-bundle
```

For MCP clients that support Streamable HTTP, start the server on port `8080`:

```bash
okf mcp --transport http --port 8080 --bundle ./okf-bundle
```

The HTTP transport defaults to port `8080`, so `--port` can be omitted to use that default. The local server is available at `http://127.0.0.1:8080/mcp`.

## Capabilities

The following capabilities will be added to the MCP server.

### Tools

All tools are annotated as read-only, idempotent, and non-destructive.

| Tool                 | Arguments                                                                                            | Purpose and result                                                                                                                                                                                                                                                                                                                                                          |
| -------------------- | ---------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `list_concepts`      | `exclude_deprecated` (optional boolean; default `false`)                                             | Lists valid concepts with their IDs, types, titles, descriptions, tags, lifecycle status, trust tier, and `superseded_by` value.                                                                                                                                                                                                                                            |
| `search_concepts`    | `query`, `type`, `tag`, `exclude_deprecated` (all optional; last is a boolean defaulting to `false`) | Searches by query (ID, title, description, or tags) and/or filters by type or tag. Returns matching concept summaries. Supplied filters are combined.                                                                                                                                                                                                                       |
| `get_concept`        | `id` (required string)                                                                               | Returns a concept's frontmatter and body, along with its ID and path.                                                                                                                                                                                                                                                                                                       |
| `assemble_context`   | `id` (required string); `depth`, `direction`, `max_chars`, `format` (optional)                       | Assembles a graph neighborhood and returns its context, character/token totals, and included nodes. Defaults: depth `2`, direction `bidirectional`, character budget `16000`, format `xml`. Direction may be `outbound`, `inbound`, or `bidirectional`; format may be `xml` or `markdown`. Depth is clamped to `0`–`10`; a supplied `max_chars` is clamped to `1`–`200000`. |
| `export_agent_skill` | `name`, `description`, `tag`, `type`, `include_attestations` (all optional)                          | Compiles the bundle, optionally filtered by tag or type, into an Agent Skill document. The default name is `okf-domain-knowledge`; `include_attestations` defaults to `true`.                                                                                                                                                                                               |
| `ask_knowledge_base` | `query` (required string); `seed_concept`, `depth` (optional)                                        | Answers a natural-language question grounded in bundle concepts and attested computations. Depth defaults to `2` and is clamped to `0`–`10`. Returns the answer, chosen seed concept, referenced concepts, and attestations.                                                                                                                                                |

For `assemble_context`, the server starts from the requested concept and traverses the graph using the selected direction and depth. `max_chars` also determines the estimated token budget at roughly one token per four characters. A `max_chars` value of zero is clamped to one; it does not disable the budget through this tool.

### Resources

| URI                   | MIME type       | Contents                                                                                                                                    |
| --------------------- | --------------- | ------------------------------------------------------------------------------------------------------------------------------------------- |
| `okf://index`         | `text/markdown` | Bundle title and description, available OKF version and license, and a sorted list of valid concepts with links to their concept resources. |
| `okf://concept/{+id}` | `text/markdown` | The raw concept document, including frontmatter and body. For example: `okf://concept/tables/users`.                                        |

Reading a concept resource for an unknown ID returns an error.

### Prompt

The server provides the `okf_concept_context` prompt:

| Argument | Required | Default | Description                                  |
| -------- | -------- | ------- | -------------------------------------------- |
| `id`     | Yes      | —       | Starting concept ID, such as `tables/users`. |
| `depth`  | No       | `2`     | Maximum graph-link depth to assemble.        |

The prompt assembles context from the graph around the requested concept, then returns a user message asking the model to summarize the concept, its metadata, and its relationships to other concepts.
