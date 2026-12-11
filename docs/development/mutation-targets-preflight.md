# Mutation target boundaries for issue #29

Status: proposed design for [issue #29](https://github.com/OpenRAE/go-rae-gremlins/issues/29).
Review basis: revision `a695585a353f66788d19e6381d711eaf9a42ea5b` and the issue body and comments read on 2026-12-11.
This note defines behavior and boundaries, not implementation steps.

The migrated request needs adaptation: directories already work through `unleash [path]`, including `<dir>/...`.
The missing capability is explicit file and function inclusion, independent of Git changes.
Retain the directory argument and add optional filters within that directory.
ADRs 0004, 0008, 0009 (ignore directives), 0011, 0012, and 0013 cover the affected boundaries.
No new ADR, package, dependency, architecture model change, or design-number reservation is needed.

## Selection contract

Use repeatable `--include-files` and `--include-functions` flags, with `unleash.include-files` and `unleash.include-functions` configuration keys.
Both have an empty string-array default, consistent with `--exclude-files`.
Use Go regular expressions, not globs, import patterns, source text searches, or shell expressions.
Match semantics are the existing `regexp.MatchString` semantics: unanchored unless the operator supplies anchors.
Compile once before coverage, type loading, test mapping, or mutant execution.
Malformed expressions and explicit empty list entries are errors; an omitted or empty list disables its filter.

| Input | Meaning |
| --- | --- |
| File expression | Match the engine's physical, slash-separated filename, relative to the selected directory. No leading `./`. |
| Folder selection | Use the existing directory argument, or a file expression such as `^internal/engine/`. No separate folder flag. |
| Function expression | Match a named function as `Name`, or a method as `Type.Name`. Names are case-sensitive. |
| Method receiver | Use its declared base type name. Pointer, value, and generic receivers use the same name, such as `Cache.Get`. |
| Repeated expressions | OR within each list. Duplicate matches create no additional mutant. |
| Combined lists | AND between file and function filters. Existing file exclusions always win. |
| No match | A valid empty mutation selection. Never fall back to all files or functions. |

For example, `--include-files '^store/cache\.go$' --include-functions '^Cache\.Get$'` selects one method in one file.
`--include-functions '^Get$'` selects free functions named `Get`; methods need their receiver-qualified name.
The same function name in different packages matches in each; the file filter supplies path qualification.
Repeated `init` declarations all match `^init$`; file filtering can narrow them.
Do not silently remove pointer or generic syntax from the user expression: normalize the AST receiver identity instead.

A selected named declaration includes its body, nested function literals, and its own function-level mutation candidates.
Declarations without bodies have no selected candidates.
With a function filter, package-level initializers and their anonymous functions are outside the selection.
There is no standalone closure name or synthetic compiler name in this contract.

Body candidates use physical token containment; the function-level candidate uses the owning declaration.
Do not confuse its `func` position, coverage position, snippet position, and diff span; `NodeToken` already separates them.
Without filters, retain all existing discovery behavior, including package-level candidates.

Out-of-target candidates produce no mutants, as with excluded files and ignored source.
Within the selected population, retain enabled-type, ignore, diff, build, coverage, and equivalent-annotation rules.
In particular, `--diff` still gives `SKIPPED` outside changed ranges; selection does not turn a changed line into its whole function.
`EQUIVALENT` must not override `SKIPPED`.
Keep the current JSON report shape, status vocabulary, positions, ordering, threshold formulae, and exit codes.

Scores describe the selected population; they are not whole-module scores.
An empty result retains `report.Do` behavior: information output, no threshold assessment, and no new JSON report.
An existing output file can therefore remain from a previous run; do not describe empty selection as a fresh successful score.

## Owners and data flow

```mermaid
flowchart LR
  input[Flags, environment, YAML] --> config[Existing binding and configuration.Validate]
  config --> targets[Engine-owned compiled target predicates]
  targets --> discovery[Existing discovery and AST candidates]
  exclusions[Existing exclusions and module scope] --> discovery
  directives[Whole-file directive validation] --> discovery
  discovery --> status[Existing registry, diff, coverage and status rules]
  status --> execution[Existing executors and schemata]
  execution --> report[Existing logger and report]
```

`cmd` owns composition and supplies effective values to a small engine-owned compiled target value through `CodeData`.
Keep matching pure after construction; workers must not read mutable selector state.
Use the existing parser and `inspectTokens`, rather than a second AST traversal with different candidate eligibility rules.
AST containment metadata can come from the already parsed file; do not parse source again to identify functions.
Resolve selection before creating or streaming mutants, and before workers can edit the shared AST.
Do not change `inspectTokens`'s callback cancellation meaning to mean "skip this function".

`internal/exclusion/rules.go` remains the canonical negative file filter and the precedent for Go regex semantics.
Reuse the standard regex compiler, but do not reverse `IsFileExcluded` or make `exclusion.Rules` also mean function selection.
Small predicate code is sufficient; a generic selector framework or a new pattern language is not justified.
Do not import `engine` into `configuration` or `exclusion`, or import the development parser in `tools/lintcontext` into runtime code.

File filtering can avoid `runOnFile` for nonmatching files.
For each retained file, preserve `parser.ParseComments` and `bindDirectives` over the complete file before function filtering.
Invalid directives in an unselected function of that file remain errors, just as disabled types do not hide invalid annotations.
Keep `packageNames`, `fileNames`, and `typeinfo.Load` complete for their existing scopes.
An unselected sibling file can shadow a builtin or declare a type needed by a selected function.
Do not prune directories merely because a directory name fails a filename regex; a descendant can still match.

The extension seam is the explicit pair of file and function expression lists and the existing module context.
Multiple files, folders, methods, and functions require data changes, not more canonical flags or configuration inventories.
Keep receiver-name normalization separate from eligibility and reporting.
Any future independently named closures or package-qualified functions need an explicit contract extension, not guessed names.

## Cross-cutting gates

| Layer and canonical incumbent | Required behavior |
| --- | --- |
| CLI parsing: `cmd/unleash.go`, `cmd/internal/flags/flags.go` | Reuse `unleashFlags` and `StringArray`. Repeat flags for multiple expressions; do not introduce comma splitting, which breaks regex quantifiers. Preserve aliases, flag normalization, and one directory argument. |
| Configuration shape: `configuration.Init`, `Get`, `Validate`, `typedKeys` | Register both list keys in the existing shape checks. Flags override environment, then YAML and defaults. Preserve existing scalar coercion; do not tighten unrelated settings. |
| Environment shape: Viper and `GREMLINS_*` replacement | Use `GREMLINS_UNLEASH_INCLUDE_FILES` and `GREMLINS_UNLEASH_INCLUDE_FUNCTIONS`. `GetStringSlice` splits environment strings on whitespace, not commas. JSON array text remains one expression. Empty environment values do not override the file or default. Use YAML or repeated flags for expressions with whitespace. |
| Editor schema: `docs/docs/schema/configuration.json` | Add optional arrays of strings, item `minLength: 1`, and empty-array defaults in the existing Draft-07 schema. The schema is not loaded at runtime. Do not use `format: regex` to validate Go regex syntax or add a runtime schema engine. |
| Semantic parsing: standard `regexp.Compile` | One semantic compilation owner for both new lists. Return key and item context for failures. `Validate` owns value shapes; the engine constructor owns expression syntax. Do not duplicate regex parsing in both layers or use `MustCompile` on configuration. Keep the standard compiler and matching guarantees. |
| Module and filesystem: `targetDir`, `gomodule.Init`, `discover`, `skipDir` | Filter names already found under the selected directory. Do not open expressions as paths, expand globs, reinterpret import paths, or broaden scope. Keep test, vendor, testdata, hidden-name, nested-module, and build rules. |
| Physical identity: `parsedFile.name`, `PositionFor(..., false)` | Match physical paths and token ranges, including with `//line` directives. Native `filepath` operations belong at the OS boundary; matching uses slashes. Preserve report positions. |
| Writes and isolation: `parsedFile.inWork`, `workdir.CachedDealer` | Keep `os.Root` confinement, whole-module copies, reversible edits, cleanup, and regular-file copy rules. Filters do not define a smaller buildable module or a filesystem security boundary. |
| Auth, secrets, and OS execution | No application auth gate or credential is needed. Match in process; never pass selector expressions to a shell, Git, `go test -run`, or a generated test binary. Tests still execute with the operator's permissions, including in dry-run coverage. |
| Bounded host runner: `scripts/run-bounded.sh` | Its existing `GREMLINS_*` forwarding covers the new keys. Preserve its clean environment, URL-userinfo rejection, argument escaping, cgroup checks, and cleanup. Environment values become `env` argv in this wrapper: selectors are not secret storage. |
| Errors and observability: ordinary Go errors, `internal/log`, `execution.ExitError` | Wrap failures with `%w`; retain discovery error propagation and cancellation. Quote input-derived diagnostics, including regex error text that can contain controls. Add no source, environment, or config dumps. Invalid selectors exit 1; threshold exits remain 10 and 11. No exception hierarchy or HTTP envelope. |
| Test scope: coverage, `selectionOptions`, `engine/selection.go`, `deps` | Preserve baseline coverage, test-map completeness, conservative whole-suite fallback, dependent-package testing, and integration mode. Mutation selection must not become test selection. Filtering does not promise faster baseline coverage or fewer mapped tests. |
| Schemata: `prepareSchemata`, `mutant.candidate` | Supply only retained mutants through the existing stream. Keep candidate identities, placement, null runs, and `go test` fallback. Do not add a separate function filter in rewritten source or execution. |
| Persistence: `coverage/testmapcache.go`, run build cache, `internal/report` | Keep complete test maps and their existing cache identity. Discovery-only selectors do not change map meaning or need a cache schema change. Preserve supplied-profile checks, `GOCACHE`, report serialization, and optional schemata retention. No new store or output destination. |
| Contract drift: `cmd/schema_test.go`, `schema_regression_test.go` | Existing tests compare bound keys, schema types/defaults, and the complete configuration example. Update the schema and usage reference together; do not add another settings inventory. |
| Architecture and workflow | Declare `cmd`, `internal/configuration`, and `internal/engine` in `.architecture/designs/29.json`. Preserve both architecture models, import directions, strict design validation, shrink-only baselines, hooks, and secret scans. PRs target `dev`; the user owns merges. |

The usage owners are `docs/docs/usage/configuration.md` and `docs/docs/usage/commands/unleash/index.md`.
They must explain expression syntax, path base, combination rules, function identity, partial scores, and empty results.
No schema, report DTO, controller, service, repository layer, or workflow outside these existing owners is required.
The optional retained schemata source remains an operator-requested artifact; selectors add no automatic retention or upload.

## Evidence required of the implementation

Use the repository's [test standard](test-standard.md) and existing configuration cleanup, `fstest.MapFS`, engine doubles, and temporary-module fixtures.
Assert the exact retained mutant set, not just fewer mutants or a successful exit.
Cover disabled filters, OR and AND behavior, exclusions, no matches, empty entries, invalid expressions, commas, and all configuration sources.
Include subdirectory targets, another process working directory, duplicate basenames, Windows separators, `//line`, and nested-module exclusions.
Exercise methods, pointer and generic receivers, repeated `init`, closures, bodyless declarations, and package initializers.

Include token and Descartes mutations, neighboring functions on one line, diff intersections, ignore directives, and equivalent precedence.
Prove that a sibling declaration still affects eligibility and that invalid directives in a retained file still fail.
Keep test scope complete with test selection, cross-package mode, integration mode, supplied profiles, and schemata or its fallback.
Check selected-population thresholds and empty-result behavior through existing report contracts.

New capability tests use `TestFeature...`; a claimed regression needs an assertion failure on base production code.
An unknown-flag or missing-symbol failure alone does not demonstrate incorrect selection.
Run targeted race tests for changed behavior; tag tests that build and run Go programs with `integration`.
Use mutation testing where practical to challenge OR/AND, disabled-filter, containment, and exclusion-precedence assertions.
CI owns full test, coverage, platform, regression-proof, security, and mutation runs.
Reuse `make policy`, `make lint`, `make architecture-design`, and the explicit-path documentation check; do not bypass hooks or grow baselines.

## Non-goals

No multiple positional targets, file positional argument, new folder flag, glob language, call-graph selection, or automatic changed-function mode.
No independently named anonymous functions, overload IDs, signature matching, or new mutant identity/report fields.
No coverage narrowing, test-map narrowing, dependency-graph narrowing, smaller module copies, or execution-policy changes.
No new credential, network transfer, service, database, cache format, dependency, workflow, or hosting destination.
No unrelated configuration-discovery, symlink-policy, Git-process, resource-enforcement, release, or delivery-policy repairs.
This preflight does not implement the feature, publish repository metadata, commit, or merge.

## Preflight verification

`make architecture-design` passed ARCH001, ARCH002, ARCH003, and ARCH004 with the pinned toolchain and module network access disabled.
The model SHA-256 was `1a9183e8776d9ddcdf78c496041d116108d25bcbe256b90f73883f4a8c254eaf`.
This verifies declarations and modeled boundaries, not selector behavior or the compatibility assertions.
The explicit-path documentation check, JSON and secret hooks for both new files, `make policy`, and `git diff --check` passed.

A temporary probe of the pinned Viper dependency confirmed whitespace list splitting, literal commas and JSON text, and empty environment behavior.
The probe used synthetic values and was removed; it implemented no selector behavior.
No implementation tests or mutation runs apply to this documentation-only preflight.
