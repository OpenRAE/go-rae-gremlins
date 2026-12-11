# Offline HTML report: architecture preflight for issue 10

This note defines the boundaries for [issue 10](https://github.com/OpenRAE/go-rae-gremlins/issues/10).
The [approved scope](https://github.com/OpenRAE/go-rae-gremlins/issues/10#issuecomment-7630833610) requires mutation-testing-elements, an embedded viewer, and unchanged JSON, defaults, and exit codes.
The inspected repository revision is `1f7a9c01dcf161cbf383b27c9796cfb86766379b`.
This preflight changes no runtime behavior.

## Public contract and ownership

Add the string flag `--html-report` and configuration key `unleash.html-report`, with an empty default.
An empty value disables HTML output and source retention.
A nonempty value names one local HTML file, relative to the process working directory, as with `--output`.
Keep `--output` as the existing JSON destination; both outputs can be requested together.
Do not select a format from a filename extension or replace JSON with the external schema.

Use the existing `unleashFlags` table and `cmd/internal/flags` binding.
Register the key in `configuration.typedKeys` with `checkString`.
Reuse Viper precedence: explicit flag, environment, configuration file, then default.
The environment name is `GREMLINS_UNLEASH_HTML_REPORT`; do not add another environment parser.

Update `docs/docs/schema/configuration.json`, the reference YAML example, and the command output reference together.
The schema is editor guidance, not the runtime validator.
Existing `cmd/schema*_test.go` checks require matching keys, types, defaults, and reference examples.

Keep HTML serialization inside `internal/report`, with its private data shapes in the existing report package boundary.
The external schema owns the viewer payload; `internal/report/internal/structure.go` continues to own the Gremlins JSON contract.
Small Go projections of the external schema are necessary serialization types, not a second domain model or a new result store.
Do not add a renderer framework, provider interface, command, package, controller, service, or repository layer.
There is no structural architecture-model change.

`report.Do`, `newReport`, and `reportStatus` remain the single aggregation and threshold path.
HTML receives the same completed mutants and Gremlins metrics as JSON and console output.
Console status and diff filters do not filter either artifact.
Preserve the current no-mutants behavior: no artifact and no threshold assessment.
Dry runs show pending mutants and a clear dry-run label, not a measured efficacy claim.

All-skipped and all-equivalent runs retain their current threshold exemption.
Cancellation or engine failure must not produce an apparently successful HTML report from partial results.

## Original source and coordinate boundary

The current report DTO cannot supply a correct viewer payload by itself.
`Mutator.Position` and `EndPosition` use adjusted Go positions, including `//line` mappings and unavailable endpoints.
They describe the legacy report contract, not authority to read a file.
`OrigSnippet` is only nearby context, and workers release `origFile` during rollback.
Worker copies are also removed before `report.Do` runs.

Retain the original bytes already read by `Engine.parseFile`, once per reported physical file, only when HTML is enabled.
Keep that immutable snapshot with `parsedFile` and expose one narrow original-source descriptor through the existing `mutator.Mutator` contract.
The descriptor carries the physical relative filename, shared original text, and original start/end byte offsets.
Use `NodeToken.TokPos`, `TokEnd`, and the existing file set to obtain the offsets before dispatch.
Use a typed contract, not optional interface assertions or a second collection of mutable mutant results.
Update the existing test doubles through the compiler.

The report groups by `parsedFile.name`, relative to the selected scan directory, with slash-separated paths.
This remains correct for a target outside the process working directory and for a module subdirectory.
Carry that physical scan root in `report.Results` only for local destination checks; never serialize the absolute root.
Do not reconstruct physical names from module import paths or adjusted display names.
Do not reopen files in the reporter, walk the module again, or read paths named by directives.

No additional source outside files with reported mutants belongs in the artifact.
Keep legacy JSON coordinates and filenames unchanged.
Reject collisions introduced by the pinned viewer's filename normalization instead of merging unrelated files.
The viewer splits a name at slashes and backslashes and drops empty parts.

Convert physical byte offsets against the retained text at the viewer boundary.
The viewer uses one-based positions and an exclusive end; its JavaScript string indexing uses UTF-16 code units.
Go byte columns are not JavaScript columns, Unicode rune counts, or tab-expanded display columns.

Use the line rule of the viewer source display, `transformHighlightedLines`: only a line feed starts a line, and a carriage return has no column.
The viewer drawer uses `computeLineStarts`, which also breaks lines at a lone carriage return, U+2028, and U+2029.
Go starts a line only at a line feed, so the source display and the Go lines agree.
A lone carriage return, U+2028, or U+2029 before a mutant can move the drawer lines of that mutant. The source display stays correct.
Convert from offsets, rather than assuming Go and JavaScript have identical line counts.

Validate ranges against the snapshot, including UTF-8 boundaries, before serialization.
Do not clamp an invalid range, invent column one, drop a mutant silently, or substitute an adjusted endpoint.
An inconsistent descriptor is a report error through the existing error path.

All mutation types at one candidate can share a range; that range is not an ID.
Assign unique, deterministic report IDs from physical file, offsets, and mutation type, independent of worker completion order.
Do not promise compatibility with schemata's binary-local IDs or IDs across source edits.
The existing token range and full extreme-function range remain the source-selection meaning.

The upstream schema makes `replacement` optional.
The initial contract guarantees original source, location, mutation type, and final status; omit replacement when exact text is unavailable.
Do not present `MutatedSnippet` as replacement text for a token-sized range.
Do not call `Apply` while reporting or infer replacement tokens from a second mutation table.
If exact replacements are added, their seam belongs with existing `spec.edit` and the registry, before workers mutate the AST.
Keep schemata edit types out of the report contract.

```mermaid
flowchart LR
  source[Selected local Go source] --> discovery[Existing parser and candidate discovery]
  discovery --> snapshot[Opt-in immutable source and physical offsets]
  discovery --> workers[Existing mutation execution and rollback]
  snapshot --> results[Existing mutants and Results]
  workers --> results
  results --> aggregate[Existing report aggregation and thresholds]
  aggregate --> legacy[Unchanged console and JSON]
  aggregate --> adapter[External schema projection and safe HTML encoding]
  bundle[Pinned embedded upstream viewer] --> adapter
  adapter --> artifact[One local HTML file]
  artifact --> browser[Local browser with no network fetch]
```

## External schema, statuses, and metrics

The upstream sources inspected at commit `c5e66095dec8e35e238a7934fa0bce38f391eab7` declare package version `3.9.0`.
Their report schema accepts schema major versions 1 and 2; package version 3 does not mean `schemaVersion: "3"`.
Pin a matching published viewer and schema together and use the schema's supported version value.
Required top-level fields are `schemaVersion`, `thresholds`, and `files`.
Each file requires `language`, original `source`, and `mutants`; each mutant requires `id`, `mutatorName`, `location`, and `status`.

Use `language: "go"`; verify the pinned bundle's fallback because the inspected viewer has no Go-specific language mapping.
Readable plain source is sufficient; do not introduce a highlighter.

| Gremlins status | Viewer status | Additional meaning |
| --- | --- | --- |
| `Killed` | `Killed` | Tests detected the mutant. |
| `Lived` | `Survived` | Tests did not detect the mutant. |
| `NotCovered` | `NoCoverage` | No test coverage. |
| `NotViable` | `CompileError` | Mutant did not build. |
| `TimedOut` | `Timeout` | Test time limit. |
| `MemoryError` | `RuntimeError` | State explicitly that Gremlins classified a memory limit failure. |
| `Skipped` | `Ignored` | Preserve the Gremlins status in the explanation. |
| `Equivalent` | `Ignored` | Preserve the equivalent reason and distinguish it from skipped. |
| `Runnable` | `Pending` | Discovered but not executed, including dry runs. |

Keep this mapping exhaustive over `mutator.Status`.
Never add external status strings to the engine enum or turn equivalent mutants into killed mutants.
Do not invent covered tests, killing tests, timings, or failure messages from `TestsRun`.
That list records executed tests, not proof of coverage or which test killed a mutant.

Show **Gremlins test efficacy** and **Gremlins mutations coverage** outside the upstream component, using existing `tEfficacy` and `mCovered`.
Efficacy uses killed divided by killed plus lived.
Normal coverage uses killed plus lived divided by killed plus lived plus not covered.
Dry-run coverage uses runnable divided by runnable plus not covered.
Preserve existing zero-denominator behavior and exclusions of timeout, memory error, nonviable, skipped, and equivalent mutants.

The viewer counts timeouts among detected mutants and includes uncovered mutants in its mutation score.
Explain this difference on the page and in the output reference.
Its required `thresholds.high` and `thresholds.low` are integer display bands, not the existing fractional Gremlins exit thresholds.

Use fixed viewer display bands, such as 80 and 60, and label their meaning; add no configuration keys for them.
Only `reportStatus.assess` decides threshold exits.

## Security, persistence, and whole-repository gates

| Layer and canonical incumbent | Required treatment |
| --- | --- |
| CLI/configuration shape: `unleashFlags`, `flags.Set`, Viper, `configuration.Validate`, and `typedKeys` | One optional string key with the existing binding, type validation, and precedence. Do not bind a credential or accept viewer URLs. |
| Editor schema and references: `docs/docs/schema/configuration.json` and `cmd/schema*_test.go` | Add the same optional string and empty default; update the reference YAML. Do not mix the result schema into configuration. |
| Discovery policy: `registry.go`, `specs.go`, `typeinfo`, `targets.go`, directives, coverage, and diff | Retain their eligibility and selection decisions. Source retention must not change candidate counts, statuses, annotations, or execution. |
| Source access: `Engine.parseFile`, `parsedFile.name`, original token offsets, and existing `os.Root` worker access | Reuse the already-read physical source. No reads through display filenames, source-map paths, worker paths, or user-provided HTML. |
| External payload shape: the pinned upstream report schema | Emit required fields and legal statuses, unique IDs, and valid positive ranges. Validate fixtures against that exact schema without a runtime schema engine or remote schema lookup. |
| HTML parser and JavaScript boundary: standard `encoding/json`, `html/template`, and a fixed bootstrap | Treat source, filenames, reasons, and module names as untrusted text. Keep JSON HTML escaping enabled, including `<`, `>`, `&`, and script terminators. No input-derived `template.HTML` or `template.JS`. |
| Browser boundary: upstream `mutation-test-report-app` property binding | Bind embedded data through the component's `report` property. Do not use its `src` fetch, CDN script, live reporting, telemetry, external fonts, branding URLs, or automatic browser launch. |
| Local output: one writer, `writeReportFile`, for both reports | Write a temporary file in the destination directory and rename it to the destination. Never write through a link. Reject a destination that is a symbolic link or not a regular file. The HTML file gets mode `0600` and the JSON file mode `0666`, both before the umask. Windows access follows inherited ACLs. Do not create parent directories. |
| Destination collision: existing output setting plus the HTML path | Check destinations once in `report.Do`, before either writer. Reject identical destinations, same-file aliases, aliases through linked directories, and HTML aliases of reported source. Anchor source checks at the physical scan root, not the process directory. |
| Destination authority: the project configuration file | The project configuration can set both report paths to any location. The maintainer chose to trust it, as Gremlins trusts the tests of the project that it runs. The user guide states this. |
| Error and log boundary: wrapped Go errors, `report.Do`, `cmd/unleash.go`, `main`, and `internal/log` | Return contextual errors, not source text, embedded JSON, environment values, or subprocess output. Keep ordinary failures at exit 1 and existing threshold exits at 10 and 11. |
| Auth, secrets, argv, and environment | No new auth surface, credential access, process, or child environment. The flag carries only a path. The opt-in report contains full source and annotation reasons; document its sensitivity before CI artifact publication. |
| Architecture and Go lint: both architecture models, `scripts/check-design.sh`, `.golangci.yml`, and baselines | Keep existing package directions and approved standard-library imports. Do not grow baselines or import engine/schemata into report. |
| Build and distribution: `Makefile`, `go.mod`, `mise.toml`, GoReleaser, and Docker | Embed assets with the standard library. Normal builds and runtime need no Node, package manager, network fetch, or source checkout at report-view time. |
| Commit and hosted gates: `.pre-commit-config.yaml`, shared hook dispatch, `ci.yml`, and `gremlins.yml` | Preserve file hygiene, secret scanning, regression proof, race tests, mutation tests, and existing workflow permissions. Do not publish the source-bearing HTML automatically. |

Serialize report data independently from the fixed trusted viewer script.
An inert JSON data block parsed with `JSON.parse` is suitable only when HTML escaping prevents a literal closing script tag.
Do not unmarshal JSON with JavaScript evaluation or concatenate source into executable code.
The trusted vendored script needs its own closing-script-tag check before inline embedding.
Verify the component's handling of hostile source, reasons, filenames, and URL fragments in a local browser.
A JSON round trip alone does not establish browser safety.

Use a restrictive document content security policy that blocks network connections and external resources, and test it with the pinned bundle.
Do not allow `unsafe-eval`; accommodate required inline styles and trusted scripts only as narrowly as the bundle needs.
The pinned viewer sets inline styles, so the policy allows `style-src 'unsafe-inline'`.
That allowance permits no script, network connection, or remote resource. The payload never enters the page as markup.

This adds a source-bearing local artifact, not approval to upload it.
Source comments and literals can contain confidential material even when repository secret scanning passes.
Do not include effective configuration, host information, absolute project roots, test source, or child-process diagnostics in the external payload.
HTML escaping prevents execution; it does not redact secrets.
Temporary worker copies remain mutation isolation, not a sandbox for target tests.

Output generation completes before threshold assessment, so failed quality thresholds can still leave useful artifacts.
An artifact write failure follows the existing ordinary error path; it must not be hidden by a threshold result.
Keep JSON and HTML separate file writes; do not promise a transaction across both files.
Reject collisions before writing and prepare the HTML payload before the replacement.
Use the existing path/error patterns without a generic persistence abstraction.

The replacement gives a new file, so the HTML report never keeps the broader access of an old file.
POSIX mode bits do not establish private Windows ACLs.
Document those access limits; do not introduce a cross-platform permission framework.
Source storage must scale with unique reported files, not file size multiplied by mutant count.

## Viewer provenance and upgrade seam

Vendor the upstream standalone browser bundle unchanged, with the matching schema and distribution notices.
The bundle is `dist/mutation-test-elements.js` of the npm package `mutation-testing-elements` 3.9.0, 238,114 bytes.
The bundle has no final line feed. The trailing-whitespace and end-of-file hooks exclude the vendored viewer directory, as they exclude `testdata`, so its bytes stay equal to the published file.
The notices file holds the license texts of the upstream package and of its bundled build dependencies.

Record its exact release, immutable source revision, original download URL, SHA-256 digest, and license information beside the assets.
Preserve bundled dependency licenses. The binary embeds the notices file, and each HTML report shows it.
Do not assume the top-level Apache-2.0 declaration covers every bundled dependency notice.
No asset is downloaded or updated when building Gremlins or generating a report.

The asset record and one schema adapter form the upgrade seam.
A viewer update changes these together, with schema, offline, browser-safety, and notice checks.
Do not scatter viewer version strings or status conversions across command and engine code.
Keep the original-source descriptor independent of the external schema so another consumer can reuse it without changing discovery.

The commit hook rejects added files over 500 KB.
Measure the actual published bundle and notices before choosing their repository representation.
Do not split, alter, compress, or exclude an asset merely to evade that gate.
If the suitable bundle exceeds it, obtain an explicit, narrow policy decision and update the design's policy coverage before coding that exception.
The preflight does not approve a hook exception or weaken scanning.
The exact distributed bundle, digest, transitive notices, size, and browser behavior remain implementation evidence obligations.

## Verification boundaries and non-goals

Use the existing [test standard](test-standard.md), configuration isolation helpers, `t.TempDir`, and `go-cmp`.
Test every status, no mutants, dry run, all ignored/equivalent results, zero denominators, and unchanged threshold behavior.
Assert the existing JSON fixture remains unchanged when HTML is enabled, and both files work together.
Test configuration through flags, environment, and YAML, including wrong types and the empty default.

Use concrete source fixtures for Unicode, tabs, CRLF, line separators, `//line`, extreme functions, duplicate-range mutants, and alternate target directories.
Verify snapshots survive Apply/Rollback, schemata, cleanup, and a later source-file edit without rereading that file.
Exercise permission, write/close, path-alias, source-collision, hostile-script, and invalid-range failures through the public report path.
Check that disabled HTML retains no extra source snapshots and performs no report source reads.

Validate payload fixtures against the pinned upstream schema, with no network resolution.
Tests use `github.com/santhosh-tekuri/jsonschema/v6`, a test-only dependency, with the schema file in `testdata`.
Open the generated file locally with networking blocked and check overview, file detail, status filters, source ranges, and console errors.
Record browser evidence separately from Go tests; upstream viewer tests do not test this embedding.

Use targeted race tests and the existing `TestFeature...` or `TestRegression...` proof conventions.
Use existing mutation testing where practical for the adapter, mapping, bounds, and metric assertions; CI owns full runs.
Keep ordinary Go build, configuration checks, `make policy`, `make lint`, and documentation checks effective.
Do not introduce a frontend build system or new hosted browser service to satisfy these checks.

No custom viewer, dashboard, web server, live feed, new score policy, schema migration, persistent cache, or automatic CI upload.
No changes to mutation eligibility, execution, test selection, logging filters, JSON layout, exit codes, or default artifacts.
No replacement reconstruction from snippets, additional AST parser, new mutation table, or source reads from diagnostic filenames.
No external provider, new secret, hook bypass, workflow expansion, merge, or publication.
The implementation stays within the approved opt-in HTML output and its required source metadata.

## References and pre-code evidence

- [Upstream viewer usage](https://github.com/stryker-mutator/mutation-testing-elements/blob/c5e66095dec8e35e238a7934fa0bce38f391eab7/packages/elements/README.md): local property binding.
- [Upstream schema](https://github.com/stryker-mutator/mutation-testing-elements/blob/c5e66095dec8e35e238a7934fa0bce38f391eab7/packages/report-schema/src/mutation-testing-report-schema.json): payload fields, versions, ranges, and statuses.
- [Viewer source coordinates](https://github.com/stryker-mutator/mutation-testing-elements/blob/c5e66095dec8e35e238a7934fa0bce38f391eab7/packages/elements/src/lib/code-helpers.ts) and [line breaks](https://github.com/stryker-mutator/mutation-testing-elements/blob/c5e66095dec8e35e238a7934fa0bce38f391eab7/packages/metrics/src/helpers/text.ts): JavaScript string positions.
- [Viewer metrics](https://github.com/stryker-mutator/mutation-testing-elements/blob/c5e66095dec8e35e238a7934fa0bce38f391eab7/packages/metrics/src/calculateMetrics.ts): detected and undetected totals.
- [Existing endpoint contract](report-end-position-preflight.md) and [mutation registry](mutation-registry.md): source ranges and edit ownership.

The model digest is SHA-256 `1a9183e8776d9ddcdf78c496041d116108d25bcbe256b90f73883f4a8c254eaf`.
Rules ARCH001 through ARCH004 cover package ownership, imports, compatible contracts, and modeled development/delivery trust boundaries.
Those modeled boundaries are unchanged; the source-to-browser boundary is reviewed explicitly in this note.
The go-archcheck model adds the test-only schema validator to the `report` layer and component. [Design 0004](../../architecture/designs/0004-html-report-schema-check.md) records it.

`bash scripts/doc-tools.sh lint docs/development/html-report-preflight.md` passed with zero findings.
`make policy`, JSON syntax validation, and `git diff --check` passed.
`make architecture-design` could not run because the sandbox makes the shared Go build cache read-only.
The local `block-go-cache-override.py` hook also rejected a temporary writable cache override.
The executable architecture check remains required before implementation; this note does not claim that it passed.
No feature, browser, full-suite, or mutation test ran during this documentation-only preflight.

## Implementation evidence

Headless Google Chrome opened a report of a sample module with a blocked network proxy.
The overview and the file view rendered. The ranges marked the mutated operators, also on lines with non-ASCII text.
A source comment with `</script><script>alert(1)</script>` showed as text.

The log had no console message. A control copy with one more inline script and a remote image logged two policy violations, and the browser blocked both.
Without `style-src 'unsafe-inline'`, the viewer logged inline-style violations.
