package brokentest

import "testing"

func TestAdd(t *testing.T) {
	if Add(1, 2) != undefined {
		t.Fail()
	}
}
