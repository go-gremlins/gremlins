//go:build windows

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

package engine

import (
	"os/exec"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// killRounds bounds how often killProcessGroup looks again for descendants
// a process in the tree started while the previous ones were terminated.
const killRounds = 5

// exitWait is how long, in milliseconds, to wait for each terminated process
// to exit: until it does, it keeps its files locked.
const exitWait = 2000

// setupProcessGroup starts the command in a new process group, so a console
// interrupt meant for gremlins does not reach it.
func setupProcessGroup(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags = syscall.CREATE_NEW_PROCESS_GROUP
}

// killProcessGroup kills the process and every process below it. Windows has
// no process group to signal, so the tree is walked by parent process ID;
// a process counts as a child only if it was created after its parent, which
// rules out a stale parent ID that now belongs to another process.
func killProcessGroup(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return nil
	}
	root := uint32(cmd.Process.Pid) //nolint:gosec // G115: a process ID is a DWORD on Windows
	// Our own handle keeps the root's ID from being reused during the walk.
	// It is the command's process only if Kill below finds it still running.
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, root)
	if err != nil {
		return cmd.Process.Kill()
	}
	defer func() { _ = windows.CloseHandle(h) }()
	rootCreated, ok := creationTime(h)
	if err := cmd.Process.Kill(); err != nil || !ok {
		return err
	}
	for range killRounds {
		tree := descendants(root, rootCreated)
		if len(tree) == 0 {
			break
		}
		for _, p := range tree {
			_ = windows.TerminateProcess(p, 1)
			_, _ = windows.WaitForSingleObject(p, exitWait)
			_ = windows.CloseHandle(p)
		}
	}

	return nil
}

// descendants returns open handles to every live process below root, which
// the caller closes.
func descendants(root uint32, rootCreated int64) []windows.Handle {
	children := childrenByParent()
	type node struct {
		pid     uint32
		created int64
	}
	var tree []windows.Handle
	queue := []node{{pid: root, created: rootCreated}}
	for len(queue) > 0 {
		parent := queue[0]
		queue = queue[1:]
		for _, pid := range children[parent.pid] {
			p, err := windows.OpenProcess(windows.PROCESS_TERMINATE|windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, pid)
			if err != nil {
				continue
			}
			at, ok := creationTime(p)
			if !ok || at < parent.created {
				_ = windows.CloseHandle(p)

				continue
			}
			tree = append(tree, p)
			queue = append(queue, node{pid: pid, created: at})
		}
	}

	return tree
}

// childrenByParent maps each process ID to its children's IDs, from one
// snapshot of the running processes.
func childrenByParent() map[uint32][]uint32 {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer func() { _ = windows.CloseHandle(snapshot) }()
	children := map[uint32][]uint32{}
	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	for err = windows.Process32First(snapshot, &entry); err == nil; err = windows.Process32Next(snapshot, &entry) {
		if entry.ProcessID != entry.ParentProcessID {
			children[entry.ParentProcessID] = append(children[entry.ParentProcessID], entry.ProcessID)
		}
	}

	return children
}

// creationTime is when the process h refers to was created.
func creationTime(h windows.Handle) (int64, bool) {
	var creation, exit, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &creation, &exit, &kernel, &user); err != nil {
		return 0, false
	}

	return creation.Nanoseconds(), true
}
