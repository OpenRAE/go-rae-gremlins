---
title: Invert assignments
---

# Invert assignments

`INVERT_ASSIGNMENTS` changes an arithmetic assignment operator to a different one.
An arithmetic assignment, for example `a += b`, applies the operator to the two operands and assigns the result to the left operand.

## Mutation table

| Original | Mutated |
|:--------:|:-------:|
|    +=    |   -=    |
|    -=    |   +=    |
|    *=    |   /=    |
|    /=    |   *=    |
|    %=    |   *=    |

## Conditions

- Gremlins does not mutate a `+=` whose `-=` form does not type-check. For example, Go has no `-=` operator for strings.

## Examples

=== "Original"

    ```go
    a := 1
    a *= 2
    ```

=== "Mutated"

    ```go
    a := 1
    a /= 2
    ```

[//]: # (@formatter:off)
!!! note "Only where the operands allow it"
    `s += suffix` on a string has no `-=` counterpart: Go defines `+` on strings and nothing else.
    Gremlins type-checks a candidate mutant before emitting it, so that mutation is not generated.
    `REMOVE_SELF_ASSIGNMENTS` still applies at the same site. See
    [about mutations](index.md#mutants-gremlins-does-not-generate).
[//]: # (@formatter:on)
