package b

import (
	"path/filepath"
	"testing"
)

func TestSub(t *testing.T) {
	if Sub(5, 3) != 2 {
		t.Fatal("Sub(5, 3) != 2")
	}
}

// TestReadsOriginalSource passes only where the package directory holds the
// original files alone: the generated helper file must stay in the overlay.
func TestReadsOriginalSource(t *testing.T) {
	m, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	if len(m) != 2 {
		t.Fatalf("package directory holds %d .go files, want 2: %v", len(m), m)
	}
}
