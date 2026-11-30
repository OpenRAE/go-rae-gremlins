# ADR 0013: Build the test binaries once with mutant schemata

Status: Accepted when #241 merges.

User guide: [unleash `--schemata`](../docs/usage/commands/unleash/index.md#schemata).
Engine design: [mutation registry](../development/mutation-registry.md).

## Context

Issue #241 asks for mutant schemata. PR #90 brings the upstream change [go-gremlins/gremlins#318](https://github.com/go-gremlins/gremlins/pull/318).

For each mutant, `go test` compiles the changed package and links a new test binary before a test runs.
A package with many dependencies has a large binary, and the link takes most of the time of a mutant.
Mutant schemata compiles all the mutants into one binary and selects one mutant at run time.
Untch, Offutt, and Harrold describe the technique (ISSTA 1993).
Just, Kapfhammer, and Schweiggert measure its cost on Java (AST 2011): the switches make the test runs slower, on average 15% in the worst case.
StrykerJS and Stryker.NET use the technique.

The upstream change had its own table of the replacement of each mutation type.
It also included other upstream changes: test selection, the `ERRORED` status, and new timeout and shutdown settings.
Issues #242 and #243 track the test selection and the `ERRORED` status. `dev` already has other forms of the timeout and shutdown changes.

## Decision

- `--schemata` and the `unleash.schemata` key turn schemata on. The default is off.
  The `.gremlins.yaml` of this repository turns it on, so the mutation testing in CI uses it.
- `internal/schemata` does not import `internal/engine` or `internal/mutator`.
  The engine gives each mutant as an edit: a replacement token, a double negation, or the values of an added `return` statement.
- Each spec of the mutation registry gives the edit of its mutants, from the same data as its AST edit.
  A test holds the edit of each spec to its AST edit. The registry stays the only definition of each mutation.
- The schema build changes each site to a helper call or a statement that tests the active mutant.
  A compile-time constant site is placed by a copy of its function.
  An added `return` statement goes after the opening brace of its function, behind a test of the active mutant.
- A mutant that the schema build cannot place runs with `go test`, as without schemata.
- A placed mutant runs its test binary in the module copy of its worker, with `GREMLINS_MUTANT` set to its id.
  The run uses the memory plan, `process.RunBounded`, the build cache, `GOTMPDIR`, and the run context of a `go test` run.
  It has its own adaptive timeout plan, because its runs do not include a build.
- A placed mutant gets its status by the rules of the `go test` path. Schemata adds no status.
- The build of all the test binaries gets the fallback timeout of a test run.
  Before the mutants run, each test binary runs once without a mutant in a copy of the module.
- A dry run and integration mode do not use schemata.

## Consequences

- A run with schemata pays one build for each package, not one for each mutant.
- Gremlins has two ways to run a mutant. A control of the `go test` path must also apply to the schema path.
- A placed mutant can get a different status in some tests. For example, a test that starts a child process with its own environment.
  The user guide lists these cases.
- A new mutation type needs an edit that the schema build can place. Otherwise its mutants run with `go test`.
