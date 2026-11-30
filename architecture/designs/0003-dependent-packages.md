---
design: 3
issue: 249
title: The deps component
---

# Design 0003: The deps component

## Problem

Issue 249 adds cross-package testing. A mutant then also runs the tests of the packages that depend on its package.
The code that finds these packages needs a place in the model.

## Design

The `internal/deps` package is a layer and a component of its own, in the `gremlins` container.
It uses `process` for one `go list` run over the module.
It gives, for each package, the packages whose code or tests depend on it.

The `cli` layer and the `commands` component use `deps`.
The `engine` does not use `deps`: it gets the dependent packages through an interface.
