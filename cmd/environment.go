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

package cmd

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"runtime/debug"
	"strings"

	"github.com/go-gremlins/gremlins/internal/report"
)

// environment is what a run in the module at root tests with. The go command
// there picks the toolchain, whatever built Gremlins.
func environment(root string) (*report.Environment, error) {
	cmd := exec.Command("go", "env", "-json", "GOOS", "GOARCH", "GOVERSION", "GOFLAGS", "CGO_ENABLED")
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("cannot read the Go environment: %w", err)
	}
	// go env -json prints an object of strings.
	var env map[string]string
	_ = json.Unmarshal(out, &env)

	return &report.Environment{
		OS:       env["GOOS"],
		Arch:     env["GOARCH"],
		Go:       env["GOVERSION"],
		Gremlins: gremlinsVersion(debug.ReadBuildInfo()),

		GoFlags:    env["GOFLAGS"],
		CgoEnabled: env["CGO_ENABLED"],
	}, nil
}

// gremlinsVersion is the version go recorded in the binary. Unlike that of
// --version, it tells apart two builds that are no release.
func gremlinsVersion(info *debug.BuildInfo, ok bool) string {
	if !ok {
		return "(devel)"
	}

	return cmp.Or(info.Main.Version, "(devel)")
}

// checkOverlay refuses an -overlay in goFlags. The go command takes only one,
// so the one that puts a mutant in place would replace it, and the mutants
// would be tested on other files than the coverage run.
func checkOverlay(goFlags string) error {
	if strings.Contains(goFlags, "-overlay=") {
		return errors.New("GOFLAGS has an -overlay, which Gremlins can't apply to the mutants it tests: remove it from GOFLAGS")
	}

	return nil
}
