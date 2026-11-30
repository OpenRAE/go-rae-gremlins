---
design: 2
issue: 241
title: The schemata component
---

# Design 0002: The schemata component

## Problem

Issue 241 adds mutant schemata. The code that rewrites the mutation sites and builds the test binaries needs a place in the model.

## Design

The `internal/schemata` package is a layer and a component of its own, in the `gremlins` container.
It uses `log`, and `process` for the `go test -c` runs.
It loads and type-checks packages with `golang.org/x/tools/go/packages`.

The `engine` layer and component use `schemata`.
`schemata` does not use `engine` or `mutator`: the engine gives each mutant as an edit.
ADR 0013 records the decision.
