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
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// jobs holds the Job Object of each started command, which every process the
// command starts joins.
var jobs sync.Map // *exec.Cmd -> windows.Handle

// setupProcessGroup starts the command in a new process group, so a console
// interrupt meant for gremlins does not reach it.
func setupProcessGroup(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags = syscall.CREATE_NEW_PROCESS_GROUP
}

// trackProcessGroup puts the started command in a Job Object that kills its
// processes when closed. Without one, killProcessGroup kills only the command.
func trackProcessGroup(cmd *exec.Cmd) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{
		BasicLimitInformation: windows.JOBOBJECT_BASIC_LIMIT_INFORMATION{LimitFlags: windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE},
	}
	_, err = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))) //nolint:gosec // G103: the Win32 call takes a pointer to the struct
	if err == nil {
		err = assign(job, cmd.Process.Pid)
	}
	if err != nil {
		_ = windows.CloseHandle(job)

		return
	}
	jobs.Store(cmd, job)
}

func assign(job windows.Handle, pid int) error {
	p, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(pid)) //nolint:gosec // G115: a process ID is a DWORD
	if err != nil {
		return err
	}
	defer func() { _ = windows.CloseHandle(p) }()

	return windows.AssignProcessToJobObject(job, p)
}

// killProcessGroup kills every process in the command's Job Object, including
// any whose parent has already exited.
func killProcessGroup(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return nil
	}
	job, ok := jobs.LoadAndDelete(cmd)
	if !ok {
		return cmd.Process.Kill()
	}
	h, _ := job.(windows.Handle)
	err := windows.TerminateJobObject(h, 1)
	_ = windows.CloseHandle(h)

	return err
}
