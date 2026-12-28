//go:build windows

package main

import (
	"fmt"
	"io"
	"os"
	"strings"
	"syscall"
	"unsafe"
)

// deskProc represents an ffmpeg child process launched on a specific Windows desktop
// (e.g., winsta0\default or winsta0\winlogon for Lock Screen & UAC capture).
type deskProc struct {
	hProcess syscall.Handle
	pid      uint32
	stdout   io.ReadCloser
}

func (p *deskProc) Kill() {
	if p == nil {
		return
	}
	if p.hProcess != 0 {
		_ = syscall.TerminateProcess(p.hProcess, 1)
	}
	if p.stdout != nil {
		_ = p.stdout.Close()
	}
}

func (p *deskProc) Wait() {
	if p == nil || p.hProcess == 0 {
		return
	}
	_, _ = syscall.WaitForSingleObject(p.hProcess, 5000)
	_ = syscall.CloseHandle(p.hProcess)
	p.hProcess = 0
}

func buildWindowsCmdLine(exe string, args []string) string {
	parts := make([]string, 0, len(args)+1)
	parts = append(parts, syscall.EscapeArg(exe))
	for _, a := range args {
		parts = append(parts, syscall.EscapeArg(a))
	}
	return strings.Join(parts, " ")
}

func spawnFFmpegOnDesktop(ffPath string, args []string, desktop string) (*deskProc, error) {
	if desktop == "" {
		desktop = "Default"
	}
	var sa syscall.SecurityAttributes
	sa.Length = uint32(unsafe.Sizeof(sa))
	sa.InheritHandle = 1

	var rStdout, wStdout syscall.Handle
	if err := syscall.CreatePipe(&rStdout, &wStdout, &sa, 0); err != nil {
		return nil, fmt.Errorf("CreatePipe(stdout): %w", err)
	}
	// Only the child's write end should be inheritable.
	_ = syscall.SetHandleInformation(rStdout, syscall.HANDLE_FLAG_INHERIT, 0)

	// Attach stderr/stdin to NUL so ffmpeg never blocks on a missing handle.
	nul, nulErr := syscall.CreateFile(
		syscall.StringToUTF16Ptr("NUL"),
		syscall.GENERIC_READ|syscall.GENERIC_WRITE,
		syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE,
		&sa,
		syscall.OPEN_EXISTING,
		0,
		0,
	)
	if nulErr != nil {
		nul = 0
	}

	var si syscall.StartupInfo
	si.Cb = uint32(unsafe.Sizeof(si))
	si.Flags = syscall.STARTF_USESTDHANDLES
	si.StdInput = nul
	si.StdOutput = wStdout
	si.StdErr = nul
	si.Desktop = syscall.StringToUTF16Ptr(`winsta0\` + desktop)

	appPtr, err := syscall.UTF16PtrFromString(ffPath)
	if err != nil {
		_ = syscall.CloseHandle(rStdout)
		_ = syscall.CloseHandle(wStdout)
		if nul != 0 {
			_ = syscall.CloseHandle(nul)
		}
		return nil, err
	}
	cmdLinePtr, err := syscall.UTF16PtrFromString(buildWindowsCmdLine(ffPath, args))
	if err != nil {
		_ = syscall.CloseHandle(rStdout)
		_ = syscall.CloseHandle(wStdout)
		if nul != 0 {
			_ = syscall.CloseHandle(nul)
		}
		return nil, err
	}

	var pi syscall.ProcessInformation
	const createNoWindow = 0x08000000
	err = syscall.CreateProcess(appPtr, cmdLinePtr, nil, nil, true, createNoWindow, nil, nil, &si, &pi)
	// Close parent copies of child write/nul handles immediately so EOF triggers when ffmpeg exits.
	_ = syscall.CloseHandle(wStdout)
	if nul != 0 {
		_ = syscall.CloseHandle(nul)
	}
	if err != nil {
		_ = syscall.CloseHandle(rStdout)
		return nil, fmt.Errorf("CreateProcess(desktop=%s): %w", desktop, err)
	}
	_ = syscall.CloseHandle(pi.Thread)

	return &deskProc{
		hProcess: pi.Process,
		pid:      pi.ProcessId,
		stdout:   os.NewFile(uintptr(rStdout), "ffmpeg-stdout"),
	}, nil
}
