// Package hog keeps 800 MiB resident for two seconds.
package hog

import (
	"runtime"
	"time"
)

// Size is how much Hold keeps resident.
const Size = 800 << 20

// Hold writes to every page of Size bytes, so that they are resident rather
// than only reserved, and keeps them for two seconds.
func Hold() int {
	b := make([]byte, Size)
	for i := 0; i < len(b); i += 4096 {
		b[i] = 1
	}
	time.Sleep(2 * time.Second)
	runtime.KeepAlive(b)

	return len(b)
}
