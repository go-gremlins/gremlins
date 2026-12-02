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
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-gremlins/gremlins/internal/log"
)

// TestDoCopyKeepsTheCopyError copies from a directory, which opens but cannot
// be read: the destination's nil close error must not replace the read error.
func TestDoCopyKeepsTheCopyError(t *testing.T) {
	t.Parallel()
	dst := filepath.Join(t.TempDir(), "dst")
	if err := doCopy(t.TempDir(), dst, 0o600); err == nil {
		t.Error("copying from an unreadable source succeeded, want its read error")
	}
}

// TestCopyPathReturnsItsErrors requires copyPath to pass on a failed copy and
// a failed Mkdir other than one for a directory that already exists.
func TestCopyPathReturnsItsErrors(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	fileInfo, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	dirInfo, err := os.Stat(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	if err := copyPath(t.TempDir(), filepath.Join(t.TempDir(), "dst"), fileInfo); err == nil {
		t.Error("copying a regular file from an unreadable source succeeded")
	}
	if err := copyPath("", filepath.Join(t.TempDir(), "missing", "dst"), dirInfo); err == nil {
		t.Error("making a directory under a missing parent succeeded")
	}
}

// TestCleanLogsWhatItCannotRemove gives Clean a path no OS can remove. It is
// not parallel: it captures the global log.
func TestCleanLogsWhatItCannotRemove(t *testing.T) {
	var out, eOut bytes.Buffer
	log.Init(&out, &eOut)
	defer log.Reset()
	cd := NewCachedDealer(t.TempDir(), t.TempDir())
	cd.setCache("bad", "bad\x00path")

	cd.Clean()

	if !strings.Contains(eOut.String(), "impossible to remove") {
		t.Errorf("Clean logged nothing of a folder it could not remove: %q", eOut.String())
	}
}
