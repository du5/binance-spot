package tools

import (
	"math"
	"testing"
)

func TestFloorToIncrement(t *testing.T) {
	got := FloorToIncrement(1.234567, 0.001)
	if math.Abs(got-1.234) > 1e-12 {
		t.Fatalf("FloorToIncrement = %.12f, want 1.234", got)
	}
}

func TestCeilToIncrement(t *testing.T) {
	got := CeilToIncrement(98.999999999, 0.01)
	if math.Abs(got-99) > 1e-12 {
		t.Fatalf("CeilToIncrement = %.12f, want 99", got)
	}
}

func TestFloorToPrecision(t *testing.T) {
	got := FloorToPrecision(12.345678, 2)
	if math.Abs(got-12.34) > 1e-12 {
		t.Fatalf("FloorToPrecision = %.12f, want 12.34", got)
	}
}

func TestIncrementPrecision(t *testing.T) {
	cases := map[float64]int{
		1:        0,
		0.1:      1,
		0.001:    3,
		0.000001: 6,
	}
	for increment, want := range cases {
		if got := IncrementPrecision(increment); got != want {
			t.Errorf("IncrementPrecision(%v) = %d, want %d", increment, got, want)
		}
	}
}
