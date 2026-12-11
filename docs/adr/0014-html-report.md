# ADR 0014: Write an HTML report with the mutation-testing-elements viewer

Status: Accepted when #10 merges.

User guide: [unleash `--html-report`](../docs/usage/commands/unleash/index.md#html-report).
Design: [HTML report preflight](../development/html-report-preflight.md).

## Context

Issue #10 asks for one page that shows all the mutants, with a detail page for each file.
The [mutation-testing-elements](https://github.com/stryker-mutator/mutation-testing-elements) project gives a report schema and a viewer for it.
Stryker, Infection, and PIT use them.
The maintainer approved this scope in the [issue](https://github.com/OpenRAE/go-rae-gremlins/issues/10#issuecomment-7630833610).

## Decision

- `--html-report` and the `unleash.html-report` key name one HTML file. The default is empty, which writes no file.
- The file contains the payload of the upstream report schema and the upstream viewer, version 3.9.0.
  Gremlins embeds the unchanged upstream bundle in the binary. The file loads nothing from the network.
- The payload contains the original source of each file that has a mutant.
  The engine keeps that source only when the HTML report is on.
- The page shows the Gremlins test efficacy and mutations coverage above the viewer.
  The viewer calculates its own mutation score with other rules. Only the Gremlins values set the exit code.
- A Gremlins status maps to one viewer status. Each status that has no exact match keeps the Gremlins status name in its status reason.
- The JSON report, the console report, the exit codes, and the defaults do not change.
- Both reports replace their destination with a new file. They refuse a symbolic link and a file that is not a regular file.
  The project configuration file stays trusted input for the report paths.

## Consequences

- The HTML file contains source code. A user must protect it as source code.
- A viewer update replaces the bundle, its provenance record, and its notices together, and checks the schema version.
- The viewer counts lines only at line feeds, and counts columns in UTF-16 code units.
  The report converts the byte offsets of Go to those positions.
