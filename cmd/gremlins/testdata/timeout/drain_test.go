package timeout

import "testing"

func TestDrain(t *testing.T) {
	if Drain(3) != 0 {
		t.Fatal("wrong")
	}
}
