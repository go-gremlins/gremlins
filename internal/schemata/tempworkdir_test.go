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

package schemata_test

import (
	"runtime"
	"testing"
)

// tempWorkDir is a t.TempDir for a work directory that gets copies of a
// module. The copy leaves the files it copied open until they are collected,
// and Windows cannot remove an open file (go-gremlins/gremlins#322): collect
// them first, as this cleanup runs before the directory's removal.
func tempWorkDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if runtime.GOOS == "windows" {
		t.Cleanup(runtime.GC)
	}

	return dir
}
