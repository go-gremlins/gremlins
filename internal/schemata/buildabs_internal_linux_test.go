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

package schemata

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestBuildAllWithoutAWorkingDirectory checks that a relative work dir or
// module root that cannot be made absolute -- the working directory was
// removed -- fails every package with that error, before any build.
func TestBuildAllWithoutAWorkingDirectory(t *testing.T) {
	abs := t.TempDir()
	gone := filepath.Join(t.TempDir(), "gone")
	if err := os.Mkdir(gone, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Chdir(gone)
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Getwd(); err == nil {
		t.Skip("the working directory still resolves after its removal")
	}
	cases := map[string]struct{ modRoot, workDir, want string }{
		"work_dir":    {modRoot: abs, workDir: "w", want: "work dir"},
		"module_root": {modRoot: "m", workDir: abs, want: "module root"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, errs := buildAll(context.Background(), tc.modRoot, tc.workDir, "", nil, []string{"m/a"}, time.Minute, noBuild(t))
			if err := errs["m/a"]; err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %v, want one naming the %s", err, tc.want)
			}
		})
	}
}
