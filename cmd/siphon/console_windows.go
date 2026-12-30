// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

//go:build windows

package main

import (
	"os"
	"syscall"

	"golang.org/x/sys/windows"
)

const attachParentProcess = ^uintptr(0) // ATTACH_PARENT_PROCESS ((DWORD)-1)

// attachParentConsoleForCLI attaches a -H=windowsgui binary back to its parent
// PowerShell/CMD console when invoked as a CLI subcommand, while preserving any
// existing stdout/stderr/stdin pipe or file redirections.
func attachParentConsoleForCLI() {
	k32 := syscall.NewLazyDLL("kernel32.dll")
	attachProc := k32.NewProc("AttachConsole")
	r1, _, _ := attachProc.Call(attachParentProcess)
	if r1 == 0 {
		return
	}

	rebindStdHandle := func(stdHandle uint32, target **os.File, devName string, flag int) {
		h, err := windows.GetStdHandle(stdHandle)
		if err == nil && h != 0 && h != windows.InvalidHandle {
			// Already redirected to a valid file or pipe handle; keep it intact.
			if ft, ftErr := windows.GetFileType(h); ftErr == nil && ft != windows.FILE_TYPE_UNKNOWN {
				return
			}
		}
		f, err := os.OpenFile(devName, flag, 0)
		if err == nil {
			*target = f
		}
	}

	rebindStdHandle(windows.STD_OUTPUT_HANDLE, &os.Stdout, "CONOUT$", os.O_WRONLY)
	rebindStdHandle(windows.STD_ERROR_HANDLE, &os.Stderr, "CONOUT$", os.O_WRONLY)
	rebindStdHandle(windows.STD_INPUT_HANDLE, &os.Stdin, "CONIN$", os.O_RDONLY)
}
