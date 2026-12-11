---
design: 4
issue: 10
title: The schema check of the HTML report
---

# Design 0004: The schema check of the HTML report

## Problem

Issue 10 adds an HTML report. Its payload must match the report schema of mutation-testing-elements.
The tests of `internal/report` check the payload against that schema. They need a JSON schema validator.

## Design

The `report` layer adds the external module `github.com/santhosh-tekuri/jsonschema/v6`.
Only the tests of `internal/report` import it. The Gremlins binary does not contain it.
The tests load the schema from `internal/report/testdata` and resolve no remote reference.

The description of the `report` layer adds the HTML report.
The `report` component adds the same module. The layer uses no new internal layer. [ADR 0014](../../docs/adr/0014-html-report.md) records the decision for the HTML report.
