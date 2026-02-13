package common

import (
	"github.com/shopspring/decimal"
)

// Standard decimal precision for the system.
const DecimalPrecision = 18

var (
	Zero = decimal.NewFromInt(0)
	One  = decimal.NewFromInt(1)
)

// D creates a Decimal from a string. Panics on invalid input (for test/config use).
func D(s string) decimal.Decimal {
	d, err := decimal.NewFromString(s)
	if err != nil {
		panic("invalid decimal: " + s)
	}
	return d
}

// SafeD creates a Decimal from a string, returning zero on error.
func SafeD(s string) decimal.Decimal {
	d, err := decimal.NewFromString(s)
	if err != nil {
		return Zero
	}
	return d
}

// MaxD returns the larger of two decimals.
func MaxD(a, b decimal.Decimal) decimal.Decimal {
	if a.GreaterThan(b) {
		return a
	}
	return b
}

// MinD returns the smaller of two decimals.
func MinD(a, b decimal.Decimal) decimal.Decimal {
	if a.LessThan(b) {
		return a
	}
	return b
}

// ClampD clamps a value between min and max.
func ClampD(val, min, max decimal.Decimal) decimal.Decimal {
	if val.LessThan(min) {
		return min
	}
	if val.GreaterThan(max) {
		return max
	}
	return val
}

// AbsD returns the absolute value.
func AbsD(d decimal.Decimal) decimal.Decimal {
	return d.Abs()
}
