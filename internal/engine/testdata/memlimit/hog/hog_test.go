package hog

import (
	"os"
	"testing"
)

func TestHold(t *testing.T) {
	// Tells the caller the test binary started, so its memory was the test's.
	if p := os.Getenv("HOG_STARTED"); p != "" {
		if err := os.WriteFile(p, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if Hold() != Size {
		t.Fatal("Hold kept less than Size")
	}
}
