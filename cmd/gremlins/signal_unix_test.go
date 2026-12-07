//go:build unix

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
package main

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"
)

// The first signal cancels the run; a second one must stop the process at once,
// as an uncaught SIGINT does, rather than panic.
func TestSecondSignalStopsTheProcess(t *testing.T) {
	if os.Getenv("GREMLINS_SIGNAL_CHILD") == "1" {
		signalTwice()

		return
	}
	//nolint:gosec // re-runs this test binary
	cmd := exec.Command(os.Args[0], "-test.run=^TestSecondSignalStopsTheProcess$", "-test.short")
	cmd.Env = append(os.Environ(), "GREMLINS_SIGNAL_CHILD=1")
	out, err := cmd.CombinedOutput()

	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("want the child stopped by a signal, got %v\n%s", err, out)
	}
	ws, ok := exitErr.Sys().(syscall.WaitStatus)
	if !ok || !ws.Signaled() || ws.Signal() != syscall.SIGINT {
		t.Errorf("want the child stopped by SIGINT, got %v\n%s", err, out)
	}
}

func TestFirstSignalCancelsTheContext(t *testing.T) {
	ctx := ctxDoneOnSignal()
	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ctx.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("want the context cancelled by SIGTERM")
	}
}

func signalTwice() {
	ctx := ctxDoneOnSignal()
	_ = syscall.Kill(os.Getpid(), syscall.SIGINT)
	<-ctx.Done()
	// The handler is released just after the context is done.
	for range 500 {
		_ = syscall.Kill(os.Getpid(), syscall.SIGINT)
		time.Sleep(10 * time.Millisecond)
	}
}
