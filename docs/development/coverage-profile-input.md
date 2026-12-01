# Coverage profile input (#252)

This note gives the design of the supplied coverage profile.
Issue #252 rebuilds the change of PR #42 (go-gremlins/gremlins#303) on the current coverage code.
The issue body gives the contract. No formal requirement applies.

## Architecture

Three optional `unleash` settings select the supplied profile:

| Setting | Value | Use |
| --- | --- | --- |
| `coverage-profile` | A path to a Go text coverage profile | Replaces the coverage `go test` run. |
| `coverage-elapsed` | A positive Go duration | Replaces the measured time of the coverage run. |
| `coverage-peak-memory` | A positive size, such as `300M` | Replaces the measured peak memory of the coverage run. |

The empty defaults select the coverage run.
`internal/configuration` validates the effective values and their pairs in `Validate`:

- `coverage-profile` needs `coverage-elapsed`.
- `coverage-elapsed` and `coverage-peak-memory` need `coverage-profile`.
- `coverage-elapsed` must be more than zero.

An empty value is the same as no value.
Thus a configuration file can contain all keys with their defaults.

`cmd/unleash.go` parses the values and gives them to `coverage.New` with the `WithProfile` option.
`Coverage.Run` then does these steps:

1. It reads and parses the profile before it starts a `go` command.
2. It downloads the modules and builds the packages into the build cache, as for the coverage run.
3. It returns the profile, the supplied duration, and the supplied peak in `Result`.

The engine reads `Result` as before.
The timeout plans use the duration as their base time.
Test selection, cross-package testing, package type loading, and integration mode keep their functions.

The memory plan uses the peak. Without a peak, each test run gets the full budget, so one mutant runs at a time.
The memory plan has a maximum of `math.MaxInt32` slots.
Thus a very small peak does not cause an `int` overflow on 386.

The parser is the existing `golang.org/x/tools/cover` parser.
The profile must start with a `mode:` line, so an empty file is not valid.
Profile entries outside the module are ignored. Thus an entry of another module cannot match a scanned file.

## Systems security

| Item | Design |
| --- | --- |
| Asset | The mutation result. A wrong profile gives wrong `NOT COVERED` statuses and wrong thresholds. |
| Trust boundary | The operator selects the path with a flag, the configuration file, or a `GREMLINS_` variable. Gremlins has the permissions of the operator. No privilege boundary is crossed. |
| Threat: wrong file | A path to a file that is not a profile. Control: Gremlins reads only a regular file and requires a `mode:` line. |
| Threat: disclosure | A path to a secret file can show its contents in a CI log. Control: the errors give the quoted path and the cause, not the file contents. |
| Threat: stale profile | A profile from other source or other settings. Residual risk: Gremlins cannot detect it. The user documentation tells which settings must agree. |
| Threat: bad timing values | A short duration gives false `TIMED OUT`. A small peak gives false `MEMORY ERROR`. Residual risk: the user documentation tells the effect. |

Gremlins does not change the working directory of the process.
A relative path starts at the directory of the invocation.
The profile path goes to no child process. Gremlins writes no new file.

Verification: table-driven tests in `internal/configuration`, `internal/coverage`, and `cmd`.

## Data flow

```mermaid
flowchart LR
  op[Operator] -->|flags, configuration file, GREMLINS_ variables| cfg[configuration.Validate]
  cfg -->|path, duration, peak| cmd[cmd/unleash.go]
  cmd -->|WithProfile| cov[coverage.Run]
  file[(Profile file)] -->|profile text| cov
  cov -->|go mod download, go list| gocmd[go command]
  cache[(Build cache)] <-->|compiled packages| gocmd
  cov -->|Result: profile, duration, peak| eng[engine]
  eng -->|statuses| rep[report]
  subgraph boundary [Operator permissions]
    cfg
    cmd
    cov
    file
    gocmd
    cache
    eng
    rep
  end
```

All data stays on the local computer.
The operator is the only external entity.

## Decisions

The peak setting is in the design by decision of the maintainer on issue #252.
Without it, a supplied profile gives one mutant test run at a time.

This change needs no ADR.
It adds input options to the existing coverage component and changes no package boundary.
It adds no package or import, so the architecture models do not change.

## References

- [cmd/go testing flags](https://pkg.go.dev/cmd/go#hdr-Testing_flags), Go 1.26: `-coverprofile` and `-coverpkg`.
- [golang.org/x/tools/cover](https://pkg.go.dev/golang.org/x/tools/cover#ParseProfilesFromReader), v0.53.0: the profile format and parser.
- [time.ParseDuration](https://pkg.go.dev/time#ParseDuration), Go 1.26: the duration format.
- [CWE-73](https://cwe.mitre.org/data/definitions/73.html), version 4.18: external control of a file name or path.
