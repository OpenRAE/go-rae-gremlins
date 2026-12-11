# Unleash

The `unleash` command runs a mutation test of a Go module. The aliases are `run` and `r`.

```shell
gremlins unleash [path] [flags]
```

`path` is a directory in a Go module. The default is the current directory.
Gremlins finds the module root from `path` and tests the mutants in `path` and its subdirectories.
`path` can also be the package pattern `<dir>/...`, which tests the same mutants as `<dir>`.
Gremlins stops with an error before the coverage run when `path` is not an existing directory or a `<dir>/...` pattern of one.

```shell
gremlins unleash
gremlins unleash ./internal/engine
gremlins unleash ./...
```

If the module build needs tags, use [`--tags`](#tags):

```shell
gremlins unleash --tags "tag1,tag2"
```

## Run steps

1. Gremlins runs the tests of the scanned directory once with a coverage profile. The tests must pass.
   With [`--cross-package`](#cross-package-testing), it runs the tests of all the packages of the module.
   With [`--coverage-profile`](#coverage-profile), it reads your profile and does not run the tests.
2. It loads the types of the packages, to select only the mutants that can build.
3. It finds the mutants and gives each one a [status](#mutant-statuses). See [Coverage](../../coverage.md).
   With [`--test-selection`](#test-selection), it first maps each test to the code that it executes.
4. It applies each runnable mutant to a copy of the module and runs `go test`. Mutants run in parallel. See [Workers](workers.md).
   With [`--schemata`](#schemata), it builds the test binaries once and runs each placed mutant with them.
5. It writes the report to the console and, if set, to the [output file](#output) and the [HTML report](#html-report).

Gremlins does not look for mutants in test files, `testdata` and `vendor` directories, nested modules, and files or directories whose names start with `.` or `_`.

## Mutant statuses

| Status | Filter letter | Meaning |
| --- | --- | --- |
| `RUNNABLE` | `r` | In [dry-run mode](#dry-run), the tests cover the mutant. Gremlins did not test it. |
| `NOT COVERED` | `c` | The tests do not run the code of the mutant. Gremlins does not test it. |
| `SKIPPED` | `s` | The mutant is outside the [`--diff`](#diff) changes, or [coverage cannot show](../../coverage.md#code-that-coverage-cannot-show) its code. Gremlins does not test it. |
| `KILLED` | `k` | A test failed with the mutant. |
| `LIVED` | `l` | All the tests passed with the mutant. |
| `TIMED OUT` | `t` | The test run took longer than its [timeout](#timeout-coefficient), so Gremlins stopped it. |
| `NOT VIABLE` | `v` | The module does not build with the mutant. |
| `MEMORY ERROR` | `m` | The test run used more memory than its [limit](#memory-budget), so Gremlins stopped it. |
| `EQUIVALENT` | `e` | An [annotation](../../equivalent-mutants.md) marks the mutant as equivalent. Gremlins does not test it. |

A `TIMED OUT` mutant often stops a test, but the status does not show that a test detected it.

A signal from outside Gremlins can terminate a test run, for example a kernel OOM kill under a cgroup memory limit.
Then the tests give no result, and the mutant gets no status.
Gremlins stops the run and reports the error with the signal, for example `signal: killed`.
It does not write a report, and it exits with code 1.

## Go command settings

Gremlins runs `go test` for the coverage step and for each mutant.
The `go test` command of a mutant uses `-vet=off`. `go test` reports a `go vet` finding as a build failure.
A mutant that a vet check finds is valid Go, so the tests give its status and not vet.

Each `go` command gets the environment of Gremlins, so it uses the `GOFLAGS` environment variable.
Use `GOFLAGS` to give the same build flags to all test runs.
For example, monkey-patching libraries need tests that the compiler builds without inlining:

```shell
GOFLAGS='-gcflags=all=-l' gremlins unleash
```

This example uses POSIX shell syntax.
For the `GOFLAGS` format, see the [Go command documentation](https://pkg.go.dev/cmd/go#hdr-Environment_variables).
Use the [`--tags`](#tags) flag for build tags. Gremlins does not read build tags from `GOFLAGS` when it finds mutants.

With [`--schemata`](#schemata), a placed mutant runs its test binary without `go test`.
The binary gets the same environment, and its `GOFLAGS` also hold the `-overlay` flag of the schema build.

When the `GOCACHE` environment variable is not set, each run uses a new Go build cache in its temporary directory.
Thus the run does not add to your default build cache.
Gremlins removes the cache at the end of the run, also after an error or a cancellation.
Each run compiles the standard library and the dependencies again.
To use a full cache and get faster runs, set `GOCACHE`. That cache then grows as before.

The cache can use much disk space during the run.
Set the temporary directory (`TMPDIR` on Linux and macOS) to a location with space.
The temporary directory must be outside the module.

## Cancellation

An interrupt (`SIGINT`) or a termination signal (`SIGTERM`) stops the run.
Gremlins stops the coverage step and the running tests, and removes its temporary files.
It does not write a report. It reports the cancellation as an error and exits with code 1.
More signals during the shutdown do not stop it abruptly.

## Flags

Each flag has a [configuration key](../../configuration.md#reference).
A flag name also accepts `_` or `.` in place of `-`. For example, `--dry_run` is `--dry-run`.

### Arithmetic base

:material-flag: `--arithmetic-base` · :material-sign-direction: Default: `true`

Enables or disables the [ARITHMETIC_BASE](../../mutations/arithmetic_base.md) mutation type.

```shell
gremlins unleash --arithmetic-base=false
```

### Conditionals-boundary

:material-flag: `--conditionals-boundary` · :material-sign-direction: Default: `true`

Enables or disables the [CONDITIONALS_BOUNDARY](../../mutations/conditionals_boundary.md) mutation type.

```shell
gremlins unleash --conditionals-boundary=false
```

### Conditionals negation

:material-flag: `--conditionals-negation` · :material-sign-direction: Default: `true`

Enables or disables the [CONDITIONALS_NEGATION](../../mutations/conditionals_negation.md) mutation type.

```shell
gremlins unleash --conditionals-negation=false
```

### Cover packages

:material-flag: `--coverpkg` · :material-sign-direction: Default: empty

A comma-separated list of package patterns. Each test run records the coverage of the packages that match.
Gremlins gives the value to the `-coverpkg` flag of the coverage run.
When it is empty, each test records the coverage of its own package only.

```shell
gremlins unleash --coverpkg "./internal/...,./pkg/..."
```

### Coverage profile

:material-flag: `--coverage-profile` · :material-sign-direction: Default: empty

A Go coverage profile that a test run outside Gremlins wrote.
Gremlins reads this profile and does not do its coverage run.
Use it when a CI job already runs the tests with a coverage profile.
On a large test suite, this can save much time.

The flag needs [`--coverage-elapsed`](#coverage-elapsed).
A relative path starts at the current directory, not at the module.

```shell
go test -count=1 -coverprofile=coverage.out ./...
gremlins unleash --coverage-profile=coverage.out --coverage-elapsed=2m30s
```

Gremlins still downloads the modules and builds the packages before the mutants run.
It stops with an error when the file does not exist, or when it is not a Go coverage profile.
The error does not show the contents of the file.

The profile must come from a test run that passed, on the same source.
These settings of the test run must agree with the settings of Gremlins:

| Gremlins setting | Test run of the profile |
| --- | --- |
| The `path` argument | Runs the tests of the packages in `path`. In [integration mode](#integration-mode), runs the tests of all the packages of the module. |
| [`--cross-package`](#cross-package-testing) | Outside integration mode: runs the tests of all the packages of the module. Without `--coverpkg`, uses `-coverpkg` with the packages in `path`. |
| [`--integration`](#integration-mode) | Runs the tests of all the packages of the module. |
| [`--coverpkg`](#cover-packages) | Uses the same `-coverpkg` value. |
| [`--tags`](#tags) | Uses the same `-tags` value. |

[//]: # (@formatter:off)
!!! warning
    Gremlins cannot find a profile that does not agree with the source or with these settings.
    Such a profile gives incorrect mutant coverage. For example, code that the tests run can show `NOT COVERED`,
    and code that changed can show the coverage of other code.

[//]: # (@formatter:on)

With [`--test-selection`](#test-selection), Gremlins still runs each test alone to make the test map.
Integration mode ignores `--test-selection`, so then Gremlins makes no test map.
The profile does not show which test ran a block, so it cannot replace the test map.

### Coverage elapsed

:material-flag: `--coverage-elapsed` · :material-sign-direction: Default: empty

The time of the test run that wrote the [coverage profile](#coverage-profile).
Write it as a positive Go duration with a unit, for example `90s` or `2m30s`.
Gremlins stops with an error when the value is empty with a profile, is not a duration, or is not more than zero.
It also stops with an error when you set this flag without `--coverage-profile`.

Gremlins uses this time in place of the time of its coverage run.
Thus it sets the [fallback timeout](#timeout-coefficient) of each test run.
Before Gremlins measures its own coverage run, it builds the packages and their dependencies into the build cache.
Thus its time includes almost no build time.
A time that includes the build time of your test run gives longer timeouts.
A time that is shorter than the real time can give `TIMED OUT` mutants that the tests detect.

```shell
gremlins unleash --coverage-profile=coverage.out --coverage-elapsed=90s
```

### Coverage peak memory

:material-flag: `--coverage-peak-memory` · :material-sign-direction: Default: empty (unknown)

The peak memory of the largest process of the test run that wrote the [coverage profile](#coverage-profile).
Write it as a positive byte count with an optional binary unit: `K`, `M`, `G`, or `T`.
Gremlins stops with an error when you set this flag without `--coverage-profile`.

Gremlins uses this value in place of the peak memory of its coverage run.
Thus it sets the memory limit of each mutant test run. See [Memory budget](#memory-budget).
When the value is empty, Gremlins does not know the peak memory.
Then each test run gets the full budget, so only one mutant test runs at a time.
A value that is smaller than the real peak can give `MEMORY ERROR` mutants.

On Linux, GNU `time -v` shows the peak memory of the largest process as "Maximum resident set size", in kilobytes.

```shell
gremlins unleash --coverage-profile=coverage.out --coverage-elapsed=90s --coverage-peak-memory=300M
```

### Cross-package testing

:material-flag: `--cross-package` · :material-sign-direction: Default: `false`

Runs the tests of the packages that depend on the package of the mutant, in addition to the tests of its package.
A dependent package imports the package of the mutant, directly or through other packages, in its code or in its tests.
Without this flag, a mutant that only the tests of another package detect is `LIVED` or `NOT COVERED`.

```shell
gremlins unleash --cross-package
```

With this flag:

- The coverage run runs the tests of all the packages of the module, with coverage of the scanned packages.
  A [`--coverpkg`](#cover-packages) value replaces the scanned packages.
- Gremlins runs `go list` once to find the dependent packages in the whole module, also outside `path`.
- The `go test` command of a mutant tests its package and the dependent packages, one package at a time.

Each mutant builds and tests more packages, so the run is slower and can use more memory.
The mutants run with `go test`, and not with [`--schemata`](#schemata).
[Integration mode](#integration-mode) ignores this flag, because each mutant runs the tests of the whole module.

### Exclude files

:material-flag: `--exclude-files`/`-E` · :material-sign-direction: Default: empty

A Go regular expression. Gremlins does not find mutants in a file whose path matches it.
The path is relative to the scanned directory and uses `/`.
Excluded files have no mutants, so the thresholds do not count them.
Gremlins always excludes test files.
To exclude one mutant and not a file, see [equivalent mutants](../../equivalent-mutants.md) and [ignore mutants](../../ignore-mutants.md).

```shell
gremlins unleash --exclude-files "_(gen|wrap)\.go$"
```

Use the flag more than once to give more expressions. Gremlins excludes a file that matches one of them.

```shell
gremlins unleash -E "_(gen|wrap)\.go$" -E "^(generate|wrap)/" -E "internal/super_old/"
```

An expression that does not compile stops the run with an error.

### Descartes

:material-flag: `--descartes` · :material-sign-direction: Default: `false`

Runs only the Descartes extreme mutation types:
[EXTREME_VOID](../../mutations/extreme_void.md), [EXTREME_ZERO](../../mutations/extreme_zero.md),
and [EXTREME_CONSTANT](../../mutations/extreme_constant.md).
The other mutation types do not run. The mutation type flags and keys do not apply.

```shell
gremlins unleash --descartes
```

### Diff

:material-flag: `--diff`/`-D` · :material-sign-direction: Default: empty

A Git branch or commit. Gremlins tests only the mutants in the code that changed since the merge base of this reference and the current commit.
The changes include the changes that are not committed.
Other covered mutants get the `SKIPPED` status.
When it is empty, Gremlins tests all the covered mutants.

Gremlins reads only the changes in the directory that it scans.
The module can be in a subdirectory of the Git repository.
A change outside the scanned directory selects no mutant.

#### Branch merge base

```shell
gremlins unleash --diff "origin/main"
```

#### Commit

```shell
gremlins unleash --diff "b62af323"
```

#### PR

```shell
gremlins unleash --diff "origin/$GITHUB_BASE_REF"
```

The checkout must include the history of the base branch.
For GitHub Actions, see [Test only the changes of a pull request](../../ci/github-action.md#test-only-the-changes-of-a-pull-request).

### Dry run

:material-flag:`--dry-run`/`-d` · :material-sign-direction: Default: false

Finds and reports the mutants, but does not run the tests of each mutant.
The coverage run still runs the tests of the module, because the report needs the coverage of each mutant.
A dry run does not assess the thresholds.

```shell
gremlins unleash --dry-run
```

### Statuses output

:material-flag: `--output-statuses`/`-S` · :material-sign-direction: Default: empty (show all)

Prints only the mutant lines with these statuses to the console. Give one [filter letter](#filter-letters) for each status.
The flag does not change the summary, the JSON output file, or the thresholds.
For an invalid letter, Gremlins prints a warning and shows all the statuses.

#### Examples

##### Show only `LIVED` and `NOT COVERED`

```shell
gremlins unleash --output-statuses "lc"
```

Output:

```text
       LIVED CONDITIONALS_BOUNDARY at aFolder/aFile.go:12:3
 NOT COVERED CONDITIONALS_BOUNDARY at aFolder/aFile.go:12:3
```

##### Filter out `SKIPPED` and `KILLED`

```shell
gremlins unleash -S lctmvre
```

Output:

```text
       LIVED CONDITIONALS_BOUNDARY at aFolder/aFile.go:12:3
 NOT COVERED CONDITIONALS_BOUNDARY at aFolder/aFile.go:12:3
  NOT VIABLE CONDITIONALS_BOUNDARY at aFolder/aFile.go:12:3
   TIMED OUT CONDITIONALS_BOUNDARY at aFolder/aFile.go:12:3
```

#### Filter letters

The filter letters are in the [mutant statuses](#mutant-statuses) table: `l`, `c`, `t`, `m`, `k`, `v`, `s`, `r`, and `e`.

### Diff statuses output

:material-flag: `--output-diff-statuses` · :material-sign-direction: Default: empty (show no diff)

Prints a unified diff of the original and the mutated code for each printed mutant with these statuses.
Only `l` (`LIVED`) and `k` (`KILLED`) are valid, because only a mutant that ran has a result to compare.
For an invalid letter, Gremlins prints a warning and shows no diff.

The flag works with `--output-statuses`.
A mutant that `--output-statuses` hides has no output: no status line and no diff.

#### Examples

##### Show diff for survived mutants

```shell
gremlins unleash --output-diff-statuses l
```

Output:

```text
       LIVED CONDITIONALS_BOUNDARY at aFolder/aFile.go:12:3
       -x > y
       +x >= y
```

##### Show diff for both lived and killed mutants

```shell
gremlins unleash --output-diff-statuses lk
```

### Extreme constant

:material-flag: `--extreme-constant` · :material-sign-direction: Default: `false`

Enables or disables the [EXTREME_CONSTANT](../../mutations/extreme_constant.md) mutation type.

```shell
gremlins unleash --extreme-constant
```

### Extreme void

:material-flag: `--extreme-void` · :material-sign-direction: Default: `false`

Enables or disables the [EXTREME_VOID](../../mutations/extreme_void.md) mutation type.

```shell
gremlins unleash --extreme-void
```

### Extreme zero

:material-flag: `--extreme-zero` · :material-sign-direction: Default: `false`

Enables or disables the [EXTREME_ZERO](../../mutations/extreme_zero.md) mutation type.

```shell
gremlins unleash --extreme-zero
```

### HTML report

:material-flag: `--html-report` · :material-sign-direction: Default: empty

The file for the HTML report. When it is empty, Gremlins writes no HTML report.
The report shows each file that has a mutant, with its source and the status of each mutant.
It uses the viewer of [mutation-testing-elements](https://github.com/stryker-mutator/mutation-testing-elements) and its report schema, version 2.

```shell
gremlins unleash --html-report=gremlins-report.html
```

Open the file in a web browser. The viewer is in the file, so the report needs no network access.
You can write the HTML report and the [JSON report](#output) in the same run. The JSON report does not change.

!!! warning "The report contains source code"
    The HTML report contains the full source of each file that has a mutant, with its comments.
    Protect the file as you protect the source code. Do not publish it as a public CI artifact if the source is private.

Gremlins resolves a relative path from the current directory and does not create a directory.
Gremlins writes a new file with access for its owner only, and replaces an existing file with it. On Windows, the file gets the access of its directory.
When the run has no mutants, Gremlins does not write the file, and an old file stays.

If the path names the JSON report file or a source file of a mutant, the command fails with exit code 1.
The command also fails if the path is a symbolic link, a directory, or another file that is not a regular file.
It then writes no report file.
If Gremlins cannot create or write the file, the command fails with exit code 1.

The top of the page shows the Gremlins [test efficacy](#threshold-efficacy) and [mutant coverage](#threshold-mutant-coverage). The thresholds use these values.
The viewer shows its own mutation score. That score counts `TIMED OUT` mutants as detected and `NOT COVERED` mutants as not detected, so it can differ.

| Gremlins status | Viewer status |
| --- | --- |
| `KILLED` | Killed |
| `LIVED` | Survived |
| `NOT COVERED` | No coverage |
| `NOT VIABLE` | Compile error |
| `TIMED OUT` | Timeout |
| `MEMORY ERROR` | Runtime error, with the Gremlins status in its reason |
| `SKIPPED` | Ignored, with the Gremlins status in its reason |
| `EQUIVALENT` | Ignored, with the Gremlins status and the [annotation](../../equivalent-mutants.md) reason in its reason |
| `RUNNABLE` (dry run) | Pending |

The viewer shows the physical source position of each mutant. A `//line` directive does not change it.

### Include files

:material-flag: `--include-files` · :material-sign-direction: Default: empty

A Go regular expression. Gremlins finds mutants only in files whose path matches it.
The path uses `/` and is relative to the scanned directory, without a leading `./`.
For a directory filter, use the `path` argument or an expression such as `^internal/engine/`.
[`--exclude-files`](#exclude-files) and the standard test, `testdata`, `vendor`, hidden-name, and nested-module exclusions still win.

```shell
gremlins unleash --include-files '^store/cache\.go$'
```

Use the flag more than once to match any of several expressions.
Do not separate expressions with commas, because commas are part of Go regular expressions.

```shell
gremlins unleash --include-files '^store/' --include-files '^cmd/unleash\.go$'
```

In `GREMLINS_UNLEASH_INCLUDE_FILES`, separate expressions with spaces.
Use the flag or `.gremlins.yaml` when an expression contains whitespace.
An empty expression or an expression that does not compile stops the run before coverage with exit code 1.

Non-matching files have no mutants, so the [thresholds](#threshold-efficacy) score only the selected mutants.
When no mutant matches, Gremlins checks no threshold and writes no new [output file](#output).
Coverage, package type loading, [test selection](#test-selection), and [cross-package testing](#cross-package-testing) still use their normal package scope.

### Include functions

:material-flag: `--include-functions` · :material-sign-direction: Default: empty

A Go regular expression. Gremlins finds mutants only in functions and methods whose name matches it.
Names are case-sensitive. A free function uses `Name`, including each `init` declaration.
A method uses `Type.Name`, where `Type` is the base receiver type name without `*` or type parameters.
For example, `func (c *Cache[K, V]) Get()` has the name `Cache.Get`.

```shell
gremlins unleash --include-files '^store/cache\.go$' --include-functions '^Cache\.Get$'
```

Use the flag more than once to match any of several expressions.
When you combine `--include-files` and `--include-functions`, a mutant must match both filters.

```shell
gremlins unleash --include-functions '^Parse$' --include-functions '^Cache\.(Get|Put)$'
```

A selected function includes its body, its nested anonymous functions, and its [Descartes](#descartes) function mutants.
Anonymous functions have no separate target name.
When this filter is set, Gremlins skips package-level variable initializers and declarations without a body.
Gremlins still checks all `//gremlins:` directives in each retained file.
[`--diff`](#diff) still marks mutants outside the changed lines as `SKIPPED`.

In `GREMLINS_UNLEASH_INCLUDE_FUNCTIONS`, separate expressions with spaces.
An empty expression or an expression that does not compile stops the run before coverage with exit code 1.
The [thresholds](#threshold-efficacy) score only the selected mutants.
When no mutant matches, Gremlins checks no threshold and writes no new [output file](#output).

### Increment decrement

:material-flag: `--increment-decrement` · :material-sign-direction: Default: `true`

Enables or disables the [INCREMENT_DECREMENT](../../mutations/increment_decrement.md) mutation type.

```shell
gremlins unleash --increment-decrement=false
```

### Integration mode

:material-flag:`--integration`/`-i` · :material-sign-direction: Default: false

In normal mode, Gremlins runs only the tests of the package of the mutant. Each test run is then shorter.
Gremlins does not see when a mutant in one package makes the tests of another package fail.
Usually, this is acceptable, because each package must have its own tests.

In integration mode, Gremlins runs the tests of all the packages for each mutant.
Use it, for example, for integration or end-to-end tests in a different package.
Integration mode changes these settings:

- The coverage run uses all the packages of the module, not only the scanned directory.
- Each test run uses the fallback [timeout](#timeout-coefficient). The adaptive timeout does not apply.
- Gremlins halves the [workers](#workers) and the [test CPU](#test-cpu) values that are more than 1.

Integration mode is usually much slower. The results can be different from normal mode.

```shell
gremlins unleash --integration
```

### Invert assignments

:material-flag: `--invert-assignments` · :material-sign-direction: Default: `false`

Enables or disables the [INVERT_ASSIGNMENTS](../../mutations/invert_assignments.md) mutation type.

```shell
gremlins unleash --invert-assignments
```

### Invert bitwise

:material-flag: `--invert-bitwise` · :material-sign-direction: Default: `false`

Enables or disables the [INVERT_BITWISE](../../mutations/invert_bitwise.md) mutation type.

```shell
gremlins unleash --invert-bitwise
```

### Invert bitwise assignments

:material-flag: `--invert-bwassign` · :material-sign-direction: Default: `false`

Enables or disables the [INVERT_BWASSIGN](../../mutations/invert_bitwise_assignments.md) mutation type.

```shell
gremlins unleash --invert-bwassign
```

### Invert logical operators

:material-flag: `--invert-logical` · :material-sign-direction: Default: `false`

Enables or disables the [INVERT_LOGICAL](../../mutations/invert_logical.md) mutation type.

```shell
gremlins unleash --invert-logical
```

### Invert loop control

:material-flag: `--invert-loopctrl` · :material-sign-direction: Default: `false`

Enables or disables the [INVERT_LOOPCTRL](../../mutations/invert_loop.md) mutation type.

```shell
gremlins unleash --invert-loopctrl
```

### Invert negatives

:material-flag: `--invert-negatives` · :material-sign-direction: Default: `true`

Enables or disables the [INVERT_NEGATIVES](../../mutations/invert_negatives.md) mutation type.

```shell
gremlins unleash --invert-negatives=false
```

### Output

:material-flag: `--output`/`-o` · :material-sign-direction: Default: empty

The file for the JSON report. When it is empty, Gremlins writes no file.
Gremlins resolves a relative path from the current directory.
Gremlins writes a new file and replaces an existing file with it.
If the path is a symbolic link, a directory, or another file that is not a regular file, the command fails with exit code 1.
If Gremlins cannot create or write the file, the command fails with exit code 1.

The configuration file of the project can set this path and the [HTML report](#html-report) path to any location.
Gremlins trusts the configuration file of the project, as it trusts the tests of the project that it runs.
When the run has no mutants, Gremlins does not write the file, and an old file stays.

```shell
gremlins unleash --output=output.json
```

The file has one JSON object on one line. This example is formatted for reading:

```json
{
  "go_module": "example.com/quickstart",
  "files": [
    {
      "file_name": "discount.go",
      "mutations": [
        {"type": "CONDITIONALS_BOUNDARY", "status": "LIVED", "line": 6, "column": 11, "end_line": 6, "end_column": 13},
        {"type": "CONDITIONALS_NEGATION", "status": "KILLED", "line": 6, "column": 11, "end_line": 6, "end_column": 13},
        {"type": "ARITHMETIC_BASE", "status": "KILLED", "line": 7, "column": 16, "end_line": 7, "end_column": 17},
        {"type": "ARITHMETIC_BASE", "status": "KILLED", "line": 7, "column": 23, "end_line": 7, "end_column": 24}
      ]
    }
  ],
  "test_efficacy": 75,
  "mutations_coverage": 100,
  "mutants_total": 4,
  "mutants_killed": 3,
  "mutants_lived": 1,
  "mutants_not_viable": 0,
  "mutants_not_covered": 0,
  "mutants_equivalent": 0,
  "elapsed_time": 0.43,
  "mutator_statistics": {
    "arithmetic_base": 2,
    "conditionals_boundary": 1,
    "conditionals_negation": 1
  }
}
```

| Field | Value |
| --- | --- |
| `go_module` | The module path. |
| `files` | Each file with mutants. `file_name` is relative to the scanned directory. |
| `mutations` | Each mutant of the file: `type`, `status`, and its [range](#mutant-range-in-the-report) in `line`, `column`, `end_line`, and `end_column`. A mutant with an [equivalent annotation](../../equivalent-mutants.md) also has `equivalent_reason`. |
| `test_efficacy` | The [test efficacy](#threshold-efficacy) as a percentage. |
| `mutations_coverage` | The [mutant coverage](#threshold-mutant-coverage) as a percentage. |
| `mutants_total` | The sum of the killed, lived, and not viable mutants. |
| `mutants_killed`, `mutants_lived`, `mutants_not_viable`, `mutants_not_covered`, `mutants_equivalent` | The number of mutants with each status. |
| `elapsed_time` | The time of the mutant tests, in seconds. |
| `mutator_statistics` | The number of mutants of each mutation type, with all statuses. A type without mutants is not in the object. |

#### Mutant range in the report

`line` and `column` give the start of the source text that the mutant changes. `end_line` and `end_column` give the position immediately after it.
Columns count bytes from the start of the line, and the first column is 1.

| Mutant | Range |
| --- | --- |
| An operator | Only the operator. For example, the `>=` in column 11 ends at column 13. |
| A `break` or `continue` | Only the keyword, without the label. |
| An [extreme mutation](../../mutations/index.md#descartes-extreme-mutations) of a function | The full function, from the `func` keyword to the closing brace. |

A `//line` directive changes the reported position.
When a directive in a function puts its end in a different file or before its start, `end_line` and `end_column` are 0.

### Remove self-assignments

:material-flag: `--remove-self-assignments` · :material-sign-direction: Default: `false`

Enables or disables the [REMOVE_SELF_ASSIGNMENTS](../../mutations/remove_self_assignments.md) mutation type.

```shell
gremlins unleash --remove-self-assignments
```

### Schemata

:material-flag: `--schemata` · :material-sign-direction: Default: `false`

Builds the test binary of each package once, with all the mutants that Gremlins can place in it (mutant schemata).
Each placed mutant then runs that binary in a copy of the module.
The environment variable `GREMLINS_MUTANT` gives the id of the mutant to the binary.
A mutant does not pay the build of a test binary, so a run with many mutants is faster.

```shell
gremlins unleash --schemata
```

Gremlins builds the test binaries before the mutants run:

1. It changes each mutation site of the packages to a test of the active mutant.
   It then checks that the packages build.
2. It builds the test binary of each package with `go test -c`, within the fallback [timeout](#timeout-coefficient).
   It tries a build again once when a timeout, a signal, or a lack of memory stops it.
3. It runs each test binary once without a mutant, in a copy of the module. A failed run gets one more try.

A mutant that Gremlins cannot place runs with `go test`, as without `--schemata`.
For example, Gremlins does not place the mutants of a package that does not build with the changed sites.
It also does not place the mutants of a package whose test binary fails without a mutant.
At the start of the mutant runs, Gremlins logs the number of placed mutants and the number of mutants that run with `go test`.
A dry run, [integration mode](#integration-mode), and [cross-package testing](#cross-package-testing) do not use `--schemata`.

A placed mutant gets the same status as with `go test`, with these exceptions:

- A test that starts a child process with its own environment, without `GREMLINS_MUTANT`, runs the child without the mutant.
- A test that reads the source files of its package reads the original source.
- A placed mutant runs in a helper function or in a copy of its function. A test that checks stack frames or function names can see a difference.
- The [adaptive timeout](#timeout-safety-margin) of a placed mutant uses the runs of the test binary, which do not include a build.

To examine a schema build, set the environment variable `GREMLINS_SCHEMATA_KEEP` to a directory.
Gremlins then copies the test binaries, the changed source files, and an `index.json` file into it.
`index.json` gives the id, the position, and the type of each placed mutant.

### Tags

:material-flag: `--tags`/`-t` · :material-sign-direction: Default: empty

A comma-separated list of build tags. Gremlins gives them to the `go` commands.
The mutants of a file that the tags exclude from the build are `SKIPPED`.

```shell
gremlins unleash --tags "tag1,tag2"
```

### Test CPU

:material-flag: `--test-cpu` · :material-sign-direction: Default: `0`

!!! tip
    To tune this flag, see [Workers](workers.md).

The number of CPUs for each test run. Gremlins gives it to the `-cpu` flag of `go test`, which sets `GOMAXPROCS` for the tests.
`0` does not set the flag.
In [integration mode](#integration-mode), Gremlins halves a value that is more than 1.
A negative value is not valid.

```shell
gremlins unleash --test-cpu=1
```

### Test selection

:material-flag: `--test-selection` · :material-sign-direction: Default: `false`

Runs only the tests that execute the mutant, not all the tests of its package.
With [`--cross-package`](#cross-package-testing), these tests can also be in the dependent packages.

```shell
gremlins unleash --test-selection
```

A Go coverage profile does not show which test executed a block. Thus Gremlins makes a test map before the mutants run:

1. It builds the test binary of each package once with `go test -c`, with coverage of the package.
   With `--cross-package`, it builds the binaries of all the packages of the module, with coverage of the scanned packages.
2. It runs each test of each binary alone, and keeps the coverage profile of the test.

The test map adds to the coverage of the coverage run, so a mutant that a test of the map executes is covered.
The `go test` command of a mutant gets a `-run` pattern with the tests that execute the mutant.
With [`--schemata`](#schemata), the test binary of a placed mutant gets the same pattern.

When a mutant lives, the report gives the tests that ran:

```text
       LIVED CONDITIONALS_BOUNDARY at vm/vm.go:6:10
         not caught by: example.com/vm.TestSize, example.com/vm.TestClamp
```

A mutant runs all the tests of its packages in these cases:

- The test map does not have all the tests of a package of the run. For example, a test failed, or a test binary did not build.
- No test of the map executes the mutant.
- The `-run` pattern is longer than 16 KiB.

When the `go test` command is longer than 24 KiB, the mutant runs `./...` from the module root with the same `-run` pattern.
[Integration mode](#integration-mode) ignores this flag.

#### Test map cache

Gremlins keeps the test map in the `gremlins/testmap` directory of the user cache directory, in one file for each module directory.
A later run uses the map of a package again only when these items did not change:

- The build ID of the test binary. The Go command calculates it from the source of the package and of all its dependencies.
- The files in the module that the tests opened or examined, and the environment variables that the tests read.
  Each test binary records these inputs in its test log, as for the cache of `go test`.

Gremlins maps a package again on each run when its tests do not write a test log.

[//]: # (@formatter:off)
!!! warning
    The cache does not see all inputs. It does not see a file outside the module, or a read in `TestMain` before `m.Run`.
    It does not see a file or a variable that a child process of a test reads.
    It also does not see state outside the computer, such as a database, a clock, or the network.
    A test whose coverage depends on these inputs can keep an old map. To make a new map, remove the cache directory.

[//]: # (@formatter:on)

### Threshold efficacy

:material-flag: `--threshold-efficacy` · :material-sign-direction: Default: 0

The minimum test efficacy, as a percentage from 0 to 100.
When the test efficacy is less than this value, Gremlins exits with code 10.
`0` disables the check.

The test efficacy is `KILLED / (KILLED + LIVED) × 100`. It shows how well the tests detect the covered mutants.
The calculation uses only the `KILLED` and `LIVED` mutants. It does not count [`EQUIVALENT`](../../equivalent-mutants.md) mutants.
When no mutant is `KILLED`, the test efficacy is 0.

Gremlins does not assess the thresholds in a dry run, or when all the mutants are `SKIPPED` or `EQUIVALENT`.

```shell
gremlins unleash --threshold-efficacy 80
```

### Threshold mutant coverage

:material-flag: `--threshold-mcover` · :material-sign-direction: Default: 0

The minimum mutant coverage, as a percentage from 0 to 100.
When the mutant coverage is less than this value, Gremlins exits with code 11.
`0` disables the check.

The mutant coverage is `(KILLED + LIVED) / (KILLED + LIVED + NOT COVERED) × 100`. It shows how many mutants the tests cover.
In a dry run, the mutant coverage is `RUNNABLE / (RUNNABLE + NOT COVERED) × 100`.
The calculation uses only the statuses in the formula. It does not count `SKIPPED` and [`EQUIVALENT`](../../equivalent-mutants.md) mutants.

```shell
gremlins unleash --threshold-mcover 80
```

### Timeout coefficient

:material-flag: `--timeout-coefficient` · :material-sign-direction: Default: `0` (uses `5`)

!!! tip
    To tune this flag, see [Workers](workers.md).

The coefficient that multiplies the time of the coverage run to give the fallback timeout of each test run.
With a [coverage profile](#coverage-profile), the time is the value of [`--coverage-elapsed`](#coverage-elapsed).
`0` uses the default coefficient of `5`. A negative value is not valid.

Gremlins uses a minimum base time of 1 second before it applies the coefficient, so a very fast coverage run still gives a usable timeout. For example:

- The coverage run takes 500 ms. The timeout is max(500 ms, 1 s) × 5 = 5 seconds.
- The coverage run takes 2 s. The timeout is 2 s × 5 = 10 seconds.

A package uses the fallback timeout until one of its test runs passes.
After that, the package uses an adaptive timeout. See [timeout safety margin](#timeout-safety-margin).
In [integration mode](#integration-mode), every test run uses the fallback timeout.

```shell
gremlins unleash --timeout-coefficient=10
```

### Timeout safety margin

:material-flag: `--timeout-safety-margin` · :material-sign-direction: Default: `0` (uses `2`)

The multiplier of the longest passing test run of a package that gives the adaptive timeout of that package.
`0` uses the default margin of `2`. A negative value is not valid.

When the tests of a mutant pass (`LIVED`), Gremlins records the time of that test run for the package.
It keeps the longest recorded time of each package.
A later test run in that package uses this time, multiplied by the margin, as its timeout.
Gremlins uses a minimum of 1 second before it applies the margin.
The adaptive timeout is never longer than the fallback timeout.
For example, with a fallback timeout of 300 seconds and the default margin:

- The longest passing run takes 100 ms. The timeout is max(100 ms, 1 s) × 2 = 2 seconds.
- The longest passing run takes 45 s. The timeout is 45 s × 2 = 90 seconds.

A `KILLED`, `NOT VIABLE`, `TIMED OUT`, or `MEMORY ERROR` test run records no time.
A failing test run can stop early, so its time does not show the time of all the tests.
A package with no passing test run keeps the fallback timeout.
Gremlins keeps the recorded times only during one run.

Outside [integration mode](#integration-mode), Gremlins runs `go test` with `-count=1`, so a cached test result does not give a time.

A shorter timeout stops a mutant that does not end sooner.
It does not change the time of a test run that completes.
On a busy machine, a test run can take longer than its recorded time.
If you see more `TIMED OUT` mutants, increase the margin.
A very large margin gives the fallback timeout to every test run.

```shell
gremlins unleash --timeout-safety-margin=3
```

### Minimum timeout

:material-flag: `--timeout-min` · :material-sign-direction: Default: empty (no minimum)

The shortest timeout of each test run.
Write it as a Go duration with a unit, for example `30s` or `1m30s`.
An empty value or `0` sets no minimum. A negative value or a number without a unit is not valid.

The minimum applies to the fallback timeout and to the adaptive timeout.
It also applies in [integration mode](#integration-mode) and to the test binary builds of [schemata](#schemata).
If the fallback or the adaptive timeout is shorter than the minimum, the test run uses the minimum.

The fallback and the adaptive timeouts come from test runs that pass.
A mutant can make a test wait, for example for a deadline or a timer, that a passing test run does not have.
In a fast package, such a mutant can show `TIMED OUT` although it does not hang.
Set a minimum that is longer than the longest such wait in your tests.

```shell
gremlins unleash --timeout-min=30s
```

### Memory budget

:material-flag: `--memory-budget` · :material-sign-direction: Default: empty (uses the smaller of `1G` and half of the available memory)

The memory that all the mutant test runs can use together.
Write it as a positive byte count with an optional binary unit: `K`, `M`, `G`, or `T`.
For example, `2G` is 2 GiB. Gremlins rejects other values before it starts the tests.

In a cgroup, the available memory is the smaller of the system value and the free memory of the cgroup.

Gremlins gives each mutant test run a memory limit of two times the peak memory of the largest process of the coverage run.
With a [coverage profile](#coverage-profile), the peak memory is the value of [`--coverage-peak-memory`](#coverage-peak-memory).
The limit is never larger than the budget.
Each test run reserves its limit from the budget before it starts.
When the budget has no free memory, a worker waits until another test run completes.

A watchdog measures the total memory of the test run every 50 ms.
This total includes the `go` command, the compiler, the linker, and the test binary.
On Linux and macOS, the watchdog measures the resident memory.
On Windows, it measures the peak committed memory of the job object.
When the total is more than the limit, Gremlins stops the test run and reports the mutant as `MEMORY ERROR`.
The memory can go above the limit between two measurements.
The budget does not apply to the coverage run.

```shell
gremlins unleash --memory-budget=2G
```

!!! note "Result consistency"
    The number of killed, lived, and timed-out mutants can change by a small number between runs. These are some causes:

    - **Race conditions**: Mutants can add or remove race conditions that change between runs.
    - **Timing-sensitive tests**: Tests of timeouts, concurrency, or I/O timing.
    - **System variations**: CPU scheduling, system load, and other operating system factors.

    Large variations, or results that become worse on each run, can show a problem.

### Workers

:material-flag: `--workers` · :material-sign-direction: Default: `0`

!!! tip
    To tune this flag, see [Workers](workers.md).

The number of mutants that Gremlins tests at the same time.
`0` uses the number of logical CPUs. A negative value is not valid.
In [integration mode](#integration-mode), Gremlins halves a value that is more than 1.
The [memory budget](#memory-budget) can also make a worker wait.

```shell
gremlins unleash --workers=4
```
