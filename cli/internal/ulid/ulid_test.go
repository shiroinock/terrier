package ulid

import (
	"testing"
	"time"
)

func TestDeterministicAndOrdered(t *testing.T) {
	a := Deterministic(time.UnixMilli(1_700_000_000_000), "x")
	b := Deterministic(time.UnixMilli(1_700_000_000_000), "x")
	c := Deterministic(time.UnixMilli(1_700_000_001_000), "x")
	if a != b || !Valid(a) || len(a) != 26 {
		t.Fatalf("決まった値にならない: %s %s", a, b)
	}
	if !(a < c) {
		t.Fatalf("時刻順に並ばない: %s %s", a, c)
	}
	if !Valid(New(time.Now())) {
		t.Fatal("New が不正")
	}
	if Valid("01HX2KQ8W3E5R7T9Y1U3I5O7PA") || Valid("short") {
		t.Fatal("不正な値が通った")
	}
}
