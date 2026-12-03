package timeout

// Drain counts n down to zero: n++ in place of n-- never returns.
func Drain(n int) int {
	for n != 0 {
		n--
	}

	return n
}
