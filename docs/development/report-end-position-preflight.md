# JSON mutation endpoints: architecture preflight for issue 32

This note defines the contract for [issue 32](https://github.com/OpenRAE/go-rae-gremlins/issues/32).
It records design boundaries, not an implementation sequence.
The inspected revision is `2db726443f057413377985bf769772e4493b9f68`.
No runtime behavior changes in this preflight.

## Contract and coordinate meaning

Add integer `end_line` and `end_column` fields to each JSON mutation object.
Keep `line`, `column`, file grouping, type, status, counts, thresholds, and console output unchanged.
The canonical report structure remains `internal/report/internal/structure.go`.
The existing output reference is `docs/docs/usage/commands/unleash/index.md#output`.
Update that reference and the report fixture when the feature is implemented.

The endpoint is the exclusive end of the original source text that the mutant rewrites.
It describes the source before mutation, including mutations that never run.
Upstream go-gremlins defines the same fields in [go-gremlins/gremlins#327](https://github.com/go-gremlins/gremlins/pull/327).
The maintainer chose the upstream meaning for this fork, so one consumer can read both reports.

| Candidate | Endpoint |
| --- | --- |
| Binary, unary, assignment, `++`, or `--` operator | After the operator token, also for the structural `!x` to `!!x` mutation. |
| `break` or `continue` | After the keyword. The label is not part of the range. |
| `ast.FuncDecl` | After the closing brace, for all three extreme mutation types. |

For `a < b`, the range from `column` to `end_column` contains only `<`.
For an extreme mutant, the range starts at `func` and contains the full declaration.
Upstream has no extreme mutation types, so that row applies only to this fork.
All mutation types at one candidate have the same range; a range is not a unique mutant identity.
The range of the complete expression is outside this contract.

Use Go's one-based lines and byte columns, with an exclusive end.
Tabs count as source bytes; Unicode columns are not rune, display-cell, or UTF-16 counts.
Editor integrations must convert coordinates using the original source.
These rules follow [Go AST endpoints](https://pkg.go.dev/go/ast#Node) and [Go source positions](https://pkg.go.dev/go/token#Position).

### Line directives and unavailable endpoints

The report's existing `Position()` uses adjusted positions, so `//line` directives can change its filename, line, and column.
Resolve the endpoint through the same file set and adjustment mode.
Never combine an adjusted start with a physical endpoint.
Preserve Go's unknown column value of zero; do not invent a positive column.
See [FileSet.PositionFor](https://pkg.go.dev/go/token#FileSet.PositionFor).

One report file supplies only one filename for its mutations.
An operator is on one line, so this case applies only to a function.
A directive inside a function can map its endpoint to another filename or an earlier logical position.
Such an endpoint cannot describe a forward range within that filename.
Use the zero endpoint pair, `end_line: 0, end_column: 0`, for this unavailable case or an invalid source endpoint.

Always emit both fields; zero is an unavailable value, not a physical coordinate.
Do not change the legacy start, add an endpoint filename, or fail an otherwise valid run for this reporting limitation.

This check belongs with the engine's endpoint accessor, where source and display positions are available.
The report must only project its result into the canonical JSON structure.
Document and test the zero pair and unknown columns alongside ordinary coordinates.
Cross-file source maps and complete expression ranges remain outside this issue.

## Ownership and extension boundary

`NodeToken` already binds original syntax to each candidate.
Capture a compact original `token.Pos` endpoint during candidate construction, before the file's first mutant is dispatched.
Retain an immutable position value, not a second mutable AST or a second parsed source tree.
The factory in `registry.go` continues to bind candidates to the existing `mutant` implementation.

Extend the existing `mutator.Mutator` contract with `EndPosition() token.Position`.
Implement it on `engine.mutant` using the captured endpoint and its existing `parsedFile.set`.
Keep endpoint validity and display compatibility checks there.
Do not add an optional capability interface, type assertion fallback, report-side AST parser, or range service.
The compiler must identify every test double that needs the new method.

This candidate endpoint is the extension seam: another candidate shape supplies its original end at discovery.
It needs no reporter switch on mutation type, flag, or configuration setting.
The end of an operator is its position plus the length of its token, as in upstream.
All mutation types at one candidate share its endpoint.
The existing spec registry continues to own eligibility and edits, not report serialization.
Future whole-node start coordinates would need a separate additive contract, not a changed meaning for `Position()`.

```mermaid
flowchart LR
  source[Local source] --> parser[Existing parser and candidate discovery]
  parser --> metadata[Original anchor and immutable endpoint]
  metadata --> mutant[Existing mutant and execution paths]
  mutant --> results[Existing report.Results]
  results --> dto[Canonical report structure]
  dto --> output[Existing JSON encoder and configured local file]
```

`runOnFile` already collects all candidates before dispatch because workers edit the shared AST.
Do not read a live node or its token after dispatch, during `Apply`, or from snippets or formatted mutant source.
Preserve `parsedFile.mu`, immediate AST restoration, byte rollback, cancellation, and worker shutdown.
Both ordinary execution and schemata consume the same original metadata.
The kept schemata `index.json` is a separate diagnostic artifact; this issue does not extend its schema.

## Cross-cutting layers and canonical owners

| Layer | Canonical incumbent and required treatment |
| --- | --- |
| Source shape and parsing | `engine.parseFile`, `go/parser`, `go/ast`, and `go/token` own valid syntax and positions. Keep existing wrapped parse errors; add no parser or source repair. |
| Candidate policy | `registry.go`, `specs.go`, `internal/typeinfo`, and configuration enablement own eligibility. Endpoint metadata must neither admit nor remove candidates. |
| Annotation validation | `directive.go`, `equivalent.go`, and `ignore.go` bind physical operator positions and type names. Do not rebind them to node starts or ends. |
| Coverage and test selection | `coverPos`, `clausecoverage.go`, and `selection.go` own observability and covering tests. An endpoint is not another coverage requirement. |
| Diff and target selection | `NodeToken.span`, `mutationStatus`, `internal/diff`, and `targets.go` own selection. Preserve point selection for operators and declaration selection for extreme mutants. |
| Configuration and environment shapes | Cobra flags, `cmd/internal/flags`, Viper, and `configuration.Validate` remain authoritative. There is no new input, key, environment binding, or validation branch. |
| Schema ownership | `structure.go` owns report fields. `docs/docs/schema/configuration.json` describes configuration, not results; do not add report coordinates there or create a duplicate report schema. |
| OS and worker access | `parsedFile.name`, `PositionFor(..., false)`, and `os.Root` own physical file access. Display filenames, including `../` from directives, must never become read or write paths. |
| Process exposure and authentication | Reuse existing execution and `internal/process` unchanged. No added command, argv value, environment value, authentication surface, credential access, or network destination is needed. |
| Persistence | `report.fileReport`, `encoding/json`, and `UnleashOutputKey` own the optional local file. Preserve path resolution, permissions, create/write/close checks, and empty-results behavior. No cache or migration is needed. |
| Errors and observability | Wrapped Go errors flow through `report.Do`, `cmd/unleash.go`, and `cmd/gremlins/main.go`. `internal/log` owns output; `execution.ExitError` owns threshold exits. Add no error hierarchy, envelope, source dump, or per-mutant log. |
| Architecture and workflow | `.architecture/model.json`, `architecture/model.yaml`, and `scripts/check-design.sh` own package and contract checks. Reuse Make targets, hooks, regression proof, and existing CI. No model expansion or reserved structural design number is needed. |

Source positions remain data, never authority to access a path or start a command.
The added fields disclose only numbers derived from source already parsed for the existing report.
They must not add source text, absolute physical filenames, environment contents, or child-process output to JSON or errors.
The worker copy remains isolation for mutations, not a sandbox for the target tests.
This feature adds no external transfer or provider.

## Evidence obligations and gotchas

Use the [Go test standard](test-standard.md) and existing package fixtures and configuration isolation helpers.
Endpoint expectations must come from concrete source bytes, not another call to the production endpoint algorithm.
Cover all candidate shapes, labels, tabs, Unicode, and differing token widths.
Include extreme functions and structural negation.
Check unchanged legacy starts, candidate counts, statuses, annotations, diff selection, and report metrics.

Endpoints must exist before `Apply`, survive `Apply` and `Rollback`, and agree across dry-run, ordinary execution, and schemata.
Include uncovered, skipped, and equivalent mutants; their tests do not run.
Test adjusted columns, unknown columns, alternate display paths, filename switches, and backward line mappings.
Keep the physical-file confinement regression in `linedirective_test.go` effective.

Preserve byte-exact test inputs unless the fixture itself changes.

`report_test.go` uses `newPosition(filename, col, line)`, with column before line.
Avoid silently reversing these arguments in endpoint fixtures.
Assert the serialized field names and values, including zero fields, through the existing report path.
A typed round trip alone can miss misspelled or omitted JSON keys.
The existing report fixture compares files without depending on map iteration order; keep that property.
Do not introduce a report ordering promise.

Use targeted race tests for the changed behavior and the existing regression-proof convention.
Run `make policy`, `make lint`, and relevant documentation and architecture checks for the eventual implementation.
CI owns full test, coverage, platform, and mutation runs through the existing workflows and `.gremlins.yaml`.
Use mutation evidence to check endpoint selection and off-by-one assertions where practical; do not count compilation failures as assertion evidence.
Preflight runs only design and documentation validation, not target tests or mutation execution.

## Non-goals and anti-patterns

No new mutation type, execution path, source rewriter, parser pass, package, dependency, persistent store, or reporting framework.
No CLI or configuration option, schema version, changed start coordinate, changed exit code, or console range format.
No change to eligibility, annotations, coverage semantics, diff spans, test selection, or the kept schemata index.
No report-side source reads, and no endpoint from mutated snippets or formatted source.
No generic range abstraction shared with coverage or diff: their coordinate meanings differ.
No changes to hooks, workflow permissions, maintainer tooling, architecture models, or baselines for this additive report feature.

## Preflight validation evidence

The model digest is SHA-256 `1a9183e8776d9ddcdf78c496041d116108d25bcbe256b90f73883f4a8c254eaf`.
The affected rules are ARCH001 ownership, ARCH002 imports, ARCH003 report compatibility, and ARCH004 trust boundaries.
The design keeps existing packages and dependencies and declares a compatible report addition.
The models and baselines remain unchanged.

`make architecture-design` passed for this design.
