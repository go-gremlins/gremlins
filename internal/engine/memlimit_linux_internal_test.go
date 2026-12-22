//go:build linux

/*
 * Copyright 2026 The Gremlins Authors
 *
 *    Licensed under the Apache License, Version 2.0 (the "License");
 *    you may not use this file except in compliance with the License.
 *    You may obtain a copy of the License at
 *
 *        http://www.apache.org/licenses/LICENSE-2.0
 *
 *    Unless required by applicable law or agreed to in writing, software
 *    distributed under the License is distributed on an "AS IS" BASIS,
 *    WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 *    See the License for the specific language governing permissions and
 *    limitations under the License.
 */

package engine

import (
	"os"
	"path/filepath"
	"testing"
)

// The scan reads a group's pages from each stat, skips what is not a pid or
// has exited, and fails when it cannot list the table at all.
func TestScanProcessGroupsReadsProc(t *testing.T) {
	root := t.TempDir()
	stat := func(pid, pgid, pages string) {
		dir := filepath.Join(root, pid)
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		line := pid + " (go) S 1 " + pgid + " 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 " + pages + " 0\n"
		if err := os.WriteFile(filepath.Join(dir, "stat"), []byte(line), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	stat("10", "7", "2")
	stat("11", "7", "3")
	// Names that start with either end of the digits are read too.
	stat("9", "8", "1")
	stat("0", "8", "1")
	if err := os.Mkdir(filepath.Join(root, "13"), 0o700); err != nil { // exited
		t.Fatal(err)
	}
	// Not pids, though they read like one; they sort before and after the pids.
	stat(".self", "9", "4")
	stat("self", "9", "4")
	defer func(r string) { procRoot = r }(procRoot)

	procRoot = root
	table, err := scanProcessGroups()
	page := uint64(os.Getpagesize()) // #nosec G115 - a page size is positive
	if err != nil || len(table) != 2 || table[7] != 5*page || table[8] != 2*page {
		t.Errorf("scanProcessGroups() = %v, %v, want 7: %d, 8: %d", table, err, 5*page, 2*page)
	}

	for _, bad := range []string{filepath.Join(root, "missing"), filepath.Join(root, "10", "stat")} {
		procRoot = bad
		if _, err := scanProcessGroups(); err == nil {
			t.Errorf("scanning %s did not fail", bad)
		}
	}
}
