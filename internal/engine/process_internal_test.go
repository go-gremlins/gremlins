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
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

const processTreeEnv = "GREMLINS_PROCESS_TREE"

// TestProcessTreeHelper is not a test: started with processTreeEnv set, the
// test binary plays a part in a process tree. A "parent" starts a "child" and
// prints its ID, as go test starts a test binary; both then wait to be killed.
// A "leaver" does the same but exits at once, leaving its child orphaned.
func TestProcessTreeHelper(_ *testing.T) {
	switch role := os.Getenv(processTreeEnv); role {
	case "parent", "leaver":
		child := helperCmd("child")
		if err := child.Start(); err != nil {
			_, _ = fmt.Fprintln(os.Stdout, "start:", err)
			os.Exit(3) // skipcq: RVV-A0003
		}
		_, _ = fmt.Fprintln(os.Stdout, child.Process.Pid)
		if role == "parent" {
			time.Sleep(time.Minute)
		}
		os.Exit(0) // skipcq: RVV-A0003
	case "child":
		time.Sleep(time.Minute)
		os.Exit(0) // skipcq: RVV-A0003
	}
}

func helperCmd(role string) *exec.Cmd {
	// #nosec G204 G702 - the test binary itself
	cmd := exec.Command(os.Args[0], "-test.run=^TestProcessTreeHelper$")
	cmd.Env = append(os.Environ(), processTreeEnv+"="+role)

	return cmd
}

// TestKillProcessGroupKillsTheWholeTree checks that killing a timed-out
// go test also kills the test binary it started, even when go has already
// exited and left it orphaned.
func TestKillProcessGroupKillsTheWholeTree(t *testing.T) {
	for _, role := range []string{"parent", "leaver"} {
		t.Run(role, func(t *testing.T) {
			killsTheTree(t, role)
		})
	}
}

func killsTheTree(t *testing.T, role string) {
	t.Helper()
	cmd := helperCmd(role)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	setupProcessGroup(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	trackProcessGroup(cmd)
	// Kill the process itself too, so a broken killProcessGroup leaves no orphan.
	t.Cleanup(func() { _ = killProcessGroup(cmd); _ = cmd.Process.Kill() })
	line, err := bufio.NewReader(out).ReadString('\n')
	child, convErr := strconv.Atoi(strings.TrimSpace(line))
	if err != nil || convErr != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatalf("the parent printed %q, not a process ID: %v", line, err)
	}
	t.Cleanup(func() {
		if p, err := os.FindProcess(child); err == nil {
			_ = p.Kill()
		}
	})

	if role == "leaver" {
		_ = cmd.Wait()
		_ = killProcessGroup(cmd)
	} else {
		_ = killProcessGroup(cmd)
		waitKilled(t, cmd)
	}

	for deadline := time.Now().Add(killDeadline); processAlive(child); {
		if time.Now().After(deadline) {
			t.Fatal("the child of the killed process is still running")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// killDeadline bounds how long a killed process may take to go. A kill takes
// milliseconds; waiting without a bound turns a broken kill into a hang.
const killDeadline = 5 * time.Second

func waitKilled(t *testing.T, cmd *exec.Cmd) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(killDeadline):
		t.Fatal("the killed process is still running")
	}
}

func TestKillProcessGroupWithoutAProcess(t *testing.T) {
	if err := killProcessGroup(exec.Command("unstarted")); err != nil {
		t.Errorf("want no error for a command that never started, got %v", err)
	}
}
