package greet

import "strings"

// Greet builds the greeting the test reads from testdata.
func Greet(name string, times int) string {
	s := "hello"
	if times != 0 {
		s += strings.Repeat(" "+name, times)
	}

	return s
}
