//go:build unix && !linux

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

import "os/exec"

// MemoryLimitEnforced reports whether --test-memory-limit is enforced here.
const MemoryLimitEnforced = true

// psCommand is the ps that scanProcessGroups runs, by absolute path so that no
// ps on the PATH of the project under test stands in for it.
var psCommand = "/bin/ps"

// scanProcessGroups sums the resident memory of each process group from ps.
// It lists every process rather than select by -g, which means a session,
// not a process group, to some ps implementations.
func scanProcessGroups() (map[int]uint64, error) {
	out, err := exec.Command(psCommand, "-A", "-o", "pgid=,rss=").Output()
	if err != nil {
		return nil, err
	}

	return parsePsTable(out), nil
}
