/*
 * Copyright 2022 The Gremlins Authors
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

package workdir

import (
	"bytes"
	"strings"
	"testing"

	"github.com/go-gremlins/gremlins/internal/log"
)

// TestCleanLogsWhatItCannotRemove gives Clean a path no OS can remove. It is
// not parallel: it captures the global log.
func TestCleanLogsWhatItCannotRemove(t *testing.T) {
	var out, eOut bytes.Buffer
	log.Init(&out, &eOut)
	defer log.Reset()
	cd := NewCachedDealer(t.TempDir())
	cd.setCache("bad", "bad\x00path")

	cd.Clean()

	if !strings.Contains(eOut.String(), "impossible to remove") {
		t.Errorf("Clean logged nothing of a folder it could not remove: %q", eOut.String())
	}
}
