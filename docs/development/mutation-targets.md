# Mutation target filters (#29)

This note describes the design of the file and function target filters for [issue #29](https://github.com/OpenRAE/go-rae-gremlins/issues/29).
The [preflight note](mutation-targets-preflight.md) records the repository assessment and guardrails.
The `unleash [path]` argument already selects a directory or a `<dir>/...` package tree.
This design adds optional regular-expression filters for files and functions inside that directory.

## Architecture

Two optional settings select mutation targets inside the scanned directory:

| Flag | Configuration key | Environment variable | Default |
| --- | --- | --- | --- |
| `--include-files` | `unleash.include-files` | `GREMLINS_UNLEASH_INCLUDE_FILES` | `[]` |
| `--include-functions` | `unleash.include-functions` | `GREMLINS_UNLEASH_INCLUDE_FUNCTIONS` | `[]` |

`cmd/unleash.go` registers both flags with `flags.Set` and `[]string(nil)`.
That binding uses `pflag.FlagSet.StringArray`, so repeated flags add expressions without comma splitting.
`internal/configuration` registers both keys in `typedKeys` with `checkStringSlice`.
Command flags override environment variables, which override `.gremlins.yaml`, which overrides the empty defaults.
When `--include-files` or `--include-functions` is set on the command line, `cmd/unleash.go` reads the parsed flag slice directly.
That direct read preserves an explicit empty flag argument instead of dropping it during CSV flag formatting.

`internal/engine` owns semantic compilation and matching through `Targets` and `NewTargets`.
`NewTargets` compiles each list with `regexp.Compile` before Git diff, coverage, type loading, test mapping, or mutant execution.
An omitted or empty list disables its filter.
An empty string item or an invalid regular expression returns an error that wraps `ErrInvalidTarget`.
The error names the configuration key and the zero-based item index, and it quotes all input-derived text.
Invalid target settings stop the command with exit code 1.

`CodeData` carries the immutable `Targets` value into `Engine`.
Multiple expressions in one list combine with logical OR.
File and function filters combine with logical AND, and `exclusion.Rules` always wins.

| Target rule | Behavior |
| --- | --- |
| File match | Matches the slash-separated physical path relative to the scanned directory, without a leading `./`. |
| Directory walk | Keeps the existing directory walk so descendant files can match; `testdata`, `vendor`, hidden names, and nested modules stay excluded. |
| Sibling context | Keeps `typeinfo.Load`, `packageNames`, and `fileNames` complete across the package, including unselected sibling files. |
| Directives | Parses comments and runs `bindDirectives` on each retained file before function filtering, so invalid directives still fail. |
| Function name | Matches a free function as `Name` (including each `init`) and a method as `Type.Name`. |
| Receiver name | Normalizes value, pointer, parenthesized, and generic receivers (`T`, `*T`, `T[P]`, `*T[K, V]`) to the base type `T`. |
| Declaration scope | Includes the body, nested function literals, and extreme function candidates of a selected declaration with a body. |
| Outside functions | Excludes bodyless declarations, package-level initializers, and their closures when `--include-functions` is active. |

Out-of-target candidates create no mutants.
Retained candidates keep existing mutation-type, `//gremlins:ignore`, `--diff`, build-tag, coverage, and `//gremlins:equivalent` rules.
Coverage runs, test maps, dependent-package graphs, module copies, and schemata builds keep their existing scopes.
Thresholds and reports describe the selected mutant population without new JSON fields or exit codes.
When no mutant matches, `report.Do` keeps its empty-result behavior: it checks no threshold and writes no new output file.

## Component selection flow

```mermaid
flowchart TD
  walk[Engine.discover file path] --> gofile{Non-test Go file and not excluded?}
  gofile -->|no| skipfile[Create no mutants]
  gofile -->|yes| matchfile{Targets.MatchFile?}
  matchfile -->|no| skipfile
  matchfile -->|yes| parse[Parse file, package names, type facts, and directives]
  parse --> inspect[inspectTokens candidate]
  inspect --> matchfn{Selected function or no function filter?}
  matchfn -->|no| skipnode[Skip candidate]
  matchfn -->|yes| create[Apply registry, ignore, diff, coverage, and equivalent rules]
```

No deployment diagram or state diagram changes.
Gremlins still runs as one local CLI process that starts the existing `git` and `go` child processes.
Mutant status transitions and worker lifecycles do not change.

## Systems security engineering

| Item | Design |
| --- | --- |
| Protected assets | Mutation report accuracy, source tree integrity, local process isolation, and diagnostic log safety. |
| Trust boundary | The operator supplies flags, `.gremlins.yaml`, and `GREMLINS_*` variables; Gremlins and target tests run with operator permissions. |
| Threat: path or scope escape | A file expression tries to read outside the scanned directory. Control: `Targets.MatchFile` filters only paths already found by `fs.WalkDir` inside the module directory; expressions are never opened as paths. Verification: unit tests with traversal text and subdirectory targets. |
| Threat: argument or command injection | An expression reaches `git`, `go test -run`, or a shell. Control: matching uses `regexp.Regexp` in memory only; child-process arguments do not receive target expressions. Verification: engine and CLI tests with metacharacters and commas. |
| Threat: denial of service from bad regex | Complex or malformed input stalls compilation or matching. Control: Go `regexp` guarantees linear-time matching and bounded repetition counts; `NewTargets` fails fast before coverage runs. Verification: invalid-expression and empty-item tests. |
| Threat: log or terminal injection | Malformed expressions with control bytes corrupt CI logs (CWE-117). Control: `NewTargets` formats expressions and `regexp/syntax` error text with `%q`. Verification: unit tests asserting escaped control characters in errors. |
| Threat: silent false confidence | A typo matches zero functions, or a partial score looks like a full score. Residual risk: zero matches are valid empty results, and thresholds score only selected mutants; documentation states both limits. Verification: empty-selection and threshold tests plus usage documentation. |
| Threat: secret exposure in argv | An operator puts sensitive text in `GREMLINS_UNLEASH_INCLUDE_*` under `scripts/run-bounded.sh`. Residual risk: selectors are non-secret configuration data; documentation and design treat them as public identifiers. Verification: documentation review. |

## Data flow diagram

```mermaid
flowchart LR
  op[Operator] -->|CLI flags and GREMLINS_ variables| cfg[configuration.Validate]
  cfgfile[(.gremlins.yaml)] -->|YAML settings| cfg
  cfg -->|validated slices| cmd[cmd/unleash.go]
  cmd -->|raw expressions| compile[engine.NewTargets]
  compile -->|compiled Targets| eng[engine.Run discovery]
  src[(Module Go files)] -->|source bytes and AST| eng
  cmd -->|module scope| cov[coverage.Run and typeinfo.Load]
  src -->|packages and tests| cov
  cov <-->|compiled packages and profiles| cache[(Build and test-map caches)]
  cov -->|coverage profile, test map, type facts| eng
  eng -->|retained mutants| exec[Executor pool and schemata]
  exec -->|mutant results| rep[report.Do]
  rep -->|JSON report| out[(Output file)]
  rep -->|console summary and diagnostics| op
  subgraph boundary [Operator permissions]
    cfgfile
    cfg
    cmd
    compile
    cov
    cache
    src
    eng
    exec
    rep
    out
  end
```

All stores stay on the local filesystem.
The operator is the only external entity, and no network transfer occurs for target filtering.

## Policy, architecture models, and ADRs

- `.architecture/designs/29.json` declares changes in `cmd`, `internal/configuration`, and `internal/engine`, with compatible changes to `cli`, `configuration`, and `schema`.
- `docs/docs/schema/configuration.json` adds optional `unleash.include-files` and `unleash.include-functions` string arrays with `minLength: 1` items and `[]` defaults.
- `.architecture/model.json` and `architecture/model.yaml` need no change because no package, dependency, or import direction changes.
- No new ADR is needed because ADRs 0004, 0008, 0009, 0011, 0012, and 0013 already define the architecture, directive, eligibility, Descartes, and schemata boundaries.

## References

- [Go `regexp`](https://pkg.go.dev/regexp), Go 1.26 standard library: `Compile`, `MatchString`, and linear-time execution.
- [Go `regexp/syntax`](https://pkg.go.dev/regexp/syntax), Go 1.26 standard library: RE2 syntax, repetition bounds, and `Error`.
- [Go `go/ast`](https://pkg.go.dev/go/ast), Go 1.26 standard library: `FuncDecl`, receiver expressions, and physical block positions.
- [`github.com/spf13/pflag`](https://pkg.go.dev/github.com/spf13/pflag), v1.0.10: `FlagSet.StringArray` and `SliceValue`.
- [`github.com/spf13/viper`](https://pkg.go.dev/github.com/spf13/viper), v1.21.0: `BindPFlag`, `AutomaticEnv`, and `GetStringSlice`.
- [CWE-117](https://cwe.mitre.org/data/definitions/117.html), version 4.18: improper output neutralization for logs.
- [CWE-185](https://cwe.mitre.org/data/definitions/185.html), version 4.18: incorrect regular expression.
