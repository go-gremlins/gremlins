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

package workdir_test

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"

	"github.com/hectane/go-acl"

	"github.com/go-gremlins/gremlins/internal/engine/workdir"
)

// TestGetCopiesNothing gives each worker an empty directory of its own:
// mutants are laid over the module by the go command, so nothing of the
// module is copied.
func TestGetCopiesNothing(t *testing.T) {
	wdDir := t.TempDir()
	dealer := workdir.NewCachedDealer(wdDir)
	defer dealer.Clean()

	dir, err := dealer.Get("worker-1")
	if err != nil {
		t.Fatal(err)
	}

	if filepath.Dir(dir) != wdDir {
		t.Errorf("want the directory in %s, got %s", wdDir, dir)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("want an empty directory, got %d entries", len(entries))
	}
}

func TestCachesFolder(t *testing.T) {
	t.Run("caches folders", func(t *testing.T) {
		dealer := workdir.NewCachedDealer(t.TempDir())
		defer dealer.Clean()

		firstDir, err := dealer.Get("worker-1")
		if err != nil {
			t.Fatal(err)
		}
		secondDir, err := dealer.Get("worker-1")
		if err != nil {
			t.Fatal(err)
		}
		thirdDir, err := dealer.Get("worker-2")
		if err != nil {
			t.Fatal(err)
		}

		if firstDir != secondDir {
			t.Errorf("expected dirs to be cached, got %s and %s", firstDir, secondDir)
		}
		if firstDir == thirdDir {
			t.Errorf("expected a new dir to be instantiated")
		}
	})

	t.Run("cleans up all the folders", func(t *testing.T) {
		dealer := workdir.NewCachedDealer(t.TempDir())

		firstDir, err := dealer.Get("worker-1")
		if err != nil {
			t.Fatal(err)
		}
		dealer.Clean()

		if _, err := os.Stat(firstDir); !os.IsNotExist(err) {
			t.Errorf("want %s removed, got %v", firstDir, err)
		}
		secondDir, err := dealer.Get("worker-1")
		if err != nil {
			t.Fatal(err)
		}
		if firstDir == secondDir {
			t.Errorf("expected manager to be cleaned up")
		}
	})

	t.Run("it works in parallel", func(t *testing.T) {
		dealer := workdir.NewCachedDealer(t.TempDir())
		defer dealer.Clean()

		var mu sync.Mutex
		var folders []string
		var wg sync.WaitGroup
		for i := range 10 {
			wg.Go(func() {
				f, err := dealer.Get(fmt.Sprintf("test-%d", i))
				if err != nil {
					t.Errorf("unexpected error: %s", err)
				}
				mu.Lock()
				defer mu.Unlock()
				folders = append(folders, f)
			})
		}
		wg.Wait()

		occurred := make(map[string]bool)
		for _, v := range folders {
			if occurred[v] {
				t.Fatal("expected values to be unique")
			}
			occurred[v] = true
		}
	})
}

func TestErrors(t *testing.T) {
	t.Run("workDir is not a path", func(t *testing.T) {
		dealer := workdir.NewCachedDealer(filepath.Join(t.TempDir(), "missing"))

		if _, err := dealer.Get("test"); err == nil {
			t.Errorf("expected an error")
		}
	})

	t.Run("workDir is not writeable", func(t *testing.T) {
		dstDir := t.TempDir()
		err := os.Chmod(dstDir, 0000)
		clean := os.Chmod
		if runtime.GOOS == "windows" {
			err = acl.Chmod(dstDir, 0000)
			clean = acl.Chmod
		}
		if err != nil {
			t.Fatal(err)
		}
		defer func(d string) {
			_ = clean(d, 0700)
		}(dstDir)

		dealer := workdir.NewCachedDealer(dstDir)

		if _, err := dealer.Get("test"); err == nil {
			t.Errorf("expected an error")
		}
	})
}

func TestWorkDirReturnsTheRootWorkingDir(t *testing.T) {
	wdDir := t.TempDir()
	dealer := workdir.NewCachedDealer(wdDir)
	defer dealer.Clean()

	if got := dealer.WorkDir(); got != wdDir {
		t.Errorf("expected working dir to be %s, got: %s", wdDir, got)
	}
}
