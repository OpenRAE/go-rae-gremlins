// Package other depends on calc: its test is the only one that executes
// calc.Twice.
package other

import "parity/calc"

// Quad doubles x twice.
func Quad(x int) int { return calc.Twice(calc.Twice(x)) }
