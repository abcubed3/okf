# Context Assembly

After harvesting metadata into an OKF bundle, you can assemble related concepts into context for large language models (LLMs) and AI agents. The OKF-go builds a graph from the bundle, then during ask or assemble, that graph picks a starting point and finds related concepts and returns them in a deterministic way.

## How the Graph Is Built

OKF concepts are connected via markdown links (e.g., a Database Table links to its Database Schema, which links to its Project). When an LLM asks a question about a specific concept, it often needs the surrounding context.

`assembly.BuildGraph` creates one node for each concept in the bundle. For concepts without parse errors, it extracts internal links from Markdown bodies using Goldmark's AST parser, and also reads each concept's `superseded_by` frontmatter value as a link. A resolved link becomes a directed edge from the source concept to its target.

External URLs and URI schemes, fragment-only links, links that escape the bundle, links to concepts not in the bundle, and self-links are excluded. Duplicate links from the same concept are recorded once. Each accepted outbound edge is also represented as an inbound edge on its target, so assembly can traverse outbound, inbound, or both directions.

## Traversal and Defaults

Assembly uses breadth-first search (BFS), starting with the selected concept at depth zero. The default `MaxDepth` is `2`, meaning it can include concepts up to two graph edges away. The default direction is bidirectional. Since `superseded_by` is included as an ordinary graph edge, it is traversed according to this same direction and `MaxDepth`.

The default options from `assembly.DefaultOptions()` are:

| Option          |         Default | Meaning                                                                          |
| --------------- | --------------: | -------------------------------------------------------------------------------- |
| `MaxDepth`      |               2 | Maximum graph-edge distance from the start concept                               |
| `MaxHops`       |               8 | Maximum `superseded_by` links followed when resolving an AI query's seed concept |
| `MaxCharacters` |          16,000 | Maximum assembled character budget                                               |
| `MaxTokens`     |           4,000 | Estimated token budget                                                           |
| `Direction`     | `bidirectional` | Follow inbound and outbound graph edges                                          |
| `Format`        |           `xml` | Serialize the assembled concepts as XML                                          |

`MaxHops` and `MaxDepth` are separate limits. In AI query flows, a deprecated seed concept is followed through up to eight `superseded_by` links before graph assembly; this does not increase or replace the graph traversal depth. The validator uses the same default hop count but expands its cycle-detection walk to cover the bundle's concept count, so eight is not a hard cap for validator cycle checks. The `okf assemble` command starts from the requested concept ID directly and uses `--depth` for graph traversal.

Budgets are checked against each formatted concept payload; the outer XML `<context>` wrapper is not counted. Tokens are estimated at roughly one token per four characters. Assembly stops when adding the next concept would exceed either active budget; it does not skip that concept and continue looking for smaller ones. Set `MaxCharacters` or `MaxTokens` to `0` to disable that respective budget. The CLI's `--max-chars` default is `16000`, and its token budget is derived as `max-chars / 4`.

## Example

Assemble context for a specific table up to 10,000 characters:

```bash
# Assemble context for a specific table up to 10,000 characters
okf assemble tables/users \
  --bundle ./okf-bundle \
  --max-chars 10000 \
  --format xml
```
