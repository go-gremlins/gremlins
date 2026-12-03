package greet

import (
	"os"
	"testing"
)

func TestGreet(t *testing.T) {
	want, err := os.ReadFile("testdata/want.txt")
	if err != nil {
		t.Fatal(err)
	}
	if got := Greet("gopher", 2); got != string(want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}
