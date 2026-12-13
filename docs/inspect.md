# Inspecting OKF Bundles (`okf inspect`)

`okf inspect` provides read-only bundle summary metrics and metadata filtering over a parsed OKF bundle, emitting JSON output.

## Usage

```bash
okf inspect [flags] [path]
```

- `path`: Optional path (or Git URL) to the OKF bundle directory. Defaults to `.` (current working directory).

### Flags

| Flag       | Type     | Repeatable | Description                                                                                         |
| :--------- | :------- | :--------- | :-------------------------------------------------------------------------------------------------- |
| `--filter` | `string` | Yes        | Filter concepts by metadata predicate. Multiple `--filter` flags are combined with logical **AND**. |

When no `--filter` flags are supplied, `okf inspect` runs in **summary mode**. When one or more `--filter` flags are supplied, it runs in **filter mode**. Flags may be placed before or after `[path]`.

---

## Supported Filters

### Parameterized Filters (`name=value`)

| Filter                | Valid Values                                        | Description                                                                                                          |
| :-------------------- | :-------------------------------------------------- | :------------------------------------------------------------------------------------------------------------------- |
| `type=<value>`        | Any non-empty string                                | Matches concepts whose `type` equals `<value>`.                                                                      |
| `status=<value>`      | `stable`, `draft`, `deprecated`                     | Matches concepts with the given lifecycle status. Omitted `status` is treated as `stable` per the OKF specification. |
| `trust_tier=<value>`  | `unverified`, `machine-confirmed`, `human-reviewed` | Matches concepts with the derived current trust tier (OKF v0.3 §5.3).                                                |
| `extension_key=<key>` | Any `x-*` key (e.g. `x-team-owner`)                 | Matches concepts containing `<key>` in their top-level frontmatter mapping.                                          |

### Bare-Name Boolean Filters (`name`)

| Filter                 | Description                                                                                        |
| :--------------------- | :------------------------------------------------------------------------------------------------- |
| `stable`               | Shorthand for `status=stable` (includes concepts with omitted `status`).                           |
| `draft`                | Shorthand for `status=draft`.                                                                      |
| `deprecated`           | Shorthand for `status=deprecated`.                                                                 |
| `unverified`           | Shorthand for `trust_tier=unverified`.                                                             |
| `superseded`           | Matches concepts with a non-empty `superseded_by` field.                                           |
| `stale`                | Matches concepts that are already stale at `as_of` (`as_of >= stale_after`).                       |
| `stale_within_30_days` | Matches concepts whose `stale_after` falls within the inclusive window `[as_of, as_of + 30 days]`. |

Unknown filter names, missing required values, invalid enum values, or unexpected `=value` arguments on bare filters return an error.

---

## Output Format

`okf inspect` always writes a single JSON envelope with `mode` and `as_of` (UTC RFC3339 timestamp captured once per run). Empty arrays and objects serialize as `[]` and `{}` rather than `null`.

### Output Shapes

#### `inspectEnvelope`

```go
type inspectEnvelope struct {
	Mode       inspectMode        `json:"mode"`                  // "summary" | "filter"
	AsOf       string             `json:"as_of"`                 // RFC3339 UTC timestamp
	Summary    *inspectSummary    `json:"summary,omitzero"`      // present in summary mode
	Filters    []filterDescriptor `json:"filters,omitzero"`      // present in filter mode
	MatchCount *int               `json:"match_count,omitzero"`  // present in filter mode
	Concepts   []conceptMatch     `json:"concepts,omitzero"`     // present in filter mode
}

type filterDescriptor struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

type conceptMatch struct {
	ID   string `json:"id"`
	Path string `json:"path"`
}
```

#### `inspectSummary`

```go
type inspectSummary struct {
	TotalConcepts     int               `json:"total_concepts"`
	Types             map[string]int    `json:"types"`
	Draft             int               `json:"draft"`
	Deprecated        int               `json:"deprecated"`
	Unverified        int               `json:"unverified"`
	ExtensionKeys     []string          `json:"extension_keys"`
	Superseded        int               `json:"superseded"`
	StaleWithin30Days int               `json:"stale_within_30_days"`
	Stale             int               `json:"stale"`
	UnableToParse     []parseErrorEntry `json:"unable_to_parse"`
}

type parseErrorEntry struct {
	ID    string `json:"id"`
	Path  string `json:"path"`
	Error string `json:"error"`
}
```

### Summary Mode

Each metric is calculated independently across all successfully parsed concepts (concepts with parse errors are excluded from `total_concepts` and all metric counts, and listed separately under `unable_to_parse`).

```bash
okf inspect ./testdata/bundles/v0_3-example
```

```json
{
  "mode": "summary",
  "as_of": "2026-11-30T19:55:54Z",
  "summary": {
    "total_concepts": 3,
    "types": {
      "Attested Computation": 1,
      "Metric": 1,
      "Reference": 1
    },
    "draft": 0,
    "deprecated": 0,
    "unverified": 1,
    "extension_keys": ["x-acme-owner"],
    "superseded": 0,
    "stale_within_30_days": 0,
    "stale": 0,
    "unable_to_parse": []
  }
}
```

### Filter Mode

Returns the applied filter descriptors (`name` and `description`), `match_count`, and matching concept `id` and `path` values sorted deterministically by `id`. Concepts with parse errors are excluded from filter results.

```bash
okf inspect --filter type=Metric --filter stable ./testdata/bundles/v0_3-example
```

```json
{
  "mode": "filter",
  "as_of": "2026-11-30T19:57:51Z",
  "filters": [
    {
      "name": "type",
      "description": "concept type equals \"Metric\""
    },
    {
      "name": "status",
      "description": "concept lifecycle status is stable"
    }
  ],
  "match_count": 1,
  "concepts": [
    {
      "id": "metrics/mrr",
      "path": "metrics/mrr.md"
    }
  ]
}
```

---

## Semantics & Notes

- **Freshness window**: Both endpoints of `[as_of, as_of + 30 days]` are inclusive. A concept with `stale_after == as_of` is counted in both `stale` and `stale_within_30_days`.
- **Top-level extensions**: `extension_keys` and `--filter extension_key=...` inspect only top-level `x-*` frontmatter keys, not nested extension keys inside `sources` or other sub-objects.
- **No graph build**: `okf inspect` operates directly on parsed frontmatter metadata and does not scan concept bodies or build the assembly graph.
