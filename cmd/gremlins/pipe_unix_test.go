//go:build unix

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
package main_test

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
)

// A reader such as head or a jq that failed closes the pipe. Alone, the report
// was for that reader and the process ends as any other does; the other outputs
// are for someone else, who still gets them.
func TestClosedStdoutKeepsTheOtherOutputs(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the binary")
	}
	shard := filepath.Join(t.TempDir(), "1.json")
	content := `{"schema_version": 1, "go_module": "example.com", "shard": {"index": 1, "count": 1}, "config": {},
		"files": [{"file_name": "a.go", "mutations": [
			{"id": "a.go:F:ARITHMETIC_BASE#1", "type": "ARITHMETIC_BASE", "status": "LIVED", "line": 3, "column": 4}]}]}`
	if err := os.WriteFile(shard, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, tt := range map[string]struct{ args, files []string }{
		"unleash":     {args: []string{"unleash", "."}, files: []string{"r.json", "m.sarif"}},
		"merge":       {args: []string{"merge", shard}, files: []string{"r.json"}},
		"only stdout": {args: []string{"merge", shard}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			args := slices.Concat(tt.args, []string{"-o", "jsonl=-"})
			for _, f := range tt.files {
				args = append(args, "-o", f)
			}
			cmd := exec.Command(gremlinsBin, args...) //nolint:gosec // the binary this test built
			cmd.Dir = copyFixture(t, "basic")
			cmd.Env = fixtureEnv()
			reader, writer, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			_ = reader.Close()
			cmd.Stdout = writer
			err = cmd.Run()
			_ = writer.Close()

			var exitErr *exec.ExitError
			if !errors.As(err, &exitErr) {
				t.Fatalf("want the run to fail, got %v", err)
			}
			ws, _ := exitErr.Sys().(syscall.WaitStatus)
			if tt.files == nil {
				if !ws.Signaled() || ws.Signal() != syscall.SIGPIPE {
					t.Errorf("want the run stopped by SIGPIPE, got %v", err)
				}

				return
			}
			if ws.ExitStatus() != 1 {
				t.Errorf("want exit code 1, got %v", err)
			}
			for _, f := range tt.files {
				if _, err := os.Stat(filepath.Join(cmd.Dir, f)); err != nil {
					t.Errorf("want %s written, got %v", f, err)
				}
			}
		})
	}
}
