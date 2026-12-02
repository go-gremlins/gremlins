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
)

// MemoryLimitEnforced reports whether --test-memory-limit is enforced here.
const MemoryLimitEnforced = true

// procRoot is where scanProcessGroups reads the process table.
var procRoot = "/proc"

// scanProcessGroups sums the resident memory of each process group from
// /proc, which needs no ps in the image.
func scanProcessGroups() (map[int]uint64, error) {
	dir, err := os.Open(procRoot)
	if err != nil {
		return nil, err
	}
	names, err := dir.Readdirnames(-1)
	_ = dir.Close()
	if err != nil {
		return nil, err
	}
	page := uint64(os.Getpagesize()) // #nosec G115 - a page size is positive
	table := map[int]uint64{}
	for _, name := range names {
		if name[0] < '0' || name[0] > '9' {
			continue
		}
		// A process that has exited since the listing has no stat to read.
		stat, err := os.ReadFile(procRoot + "/" + name + "/stat") // #nosec G304 - name is a pid from /proc
		if err != nil {
			continue
		}
		if pgid, pages, ok := parseProcStat(stat); ok {
			table[pgid] += pages * page
		}
	}

	return table, nil
}
