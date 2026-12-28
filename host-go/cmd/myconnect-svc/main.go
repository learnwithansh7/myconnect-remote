//go:build windows

package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
)

const (
	serviceName = "MyConnectService"

	th32csSnapProcess = 0x00000002
	maximumAllowed    = 0x02000000
	createNoWindow    = 0x08000000
	createUnicodeEnv  = 0x00000400
	tokenPrimary      = 1
	securityImpersonation = 2
)

var (
	kernel32                    = syscall.NewLazyDLL("kernel32.dll")
	advapi32                    = syscall.NewLazyDLL("advapi32.dll")
	userenv                     = syscall.NewLazyDLL("userenv.dll")
	procWTSGetActiveConsoleSID  = kernel32.NewProc("WTSGetActiveConsoleSessionId")
	procProcessIDToSessionID    = kernel32.NewProc("ProcessIdToSessionId")
	procCreateToolhelp32Snap    = kernel32.NewProc("CreateToolhelp32Snapshot")
	procProcess32FirstW         = kernel32.NewProc("Process32FirstW")
	procProcess32NextW          = kernel32.NewProc("Process32NextW")
	procCreateProcessAsUserW    = advapi32.NewProc("CreateProcessAsUserW")
	procDuplicateTokenEx        = advapi32.NewProc("DuplicateTokenEx")
	procSetTokenInformation     = advapi32.NewProc("SetTokenInformation")
	procCreateEnvironmentBlock  = userenv.NewProc("CreateEnvironmentBlock")
	procDestroyEnvironmentBlock = userenv.NewProc("DestroyEnvironmentBlock")
)

type processEntry32W struct {
	dwSize              uint32
	cntUsage            uint32
	th32ProcessID       uint32
	th32DefaultHeapID   uintptr
	th32ModuleID        uint32
	cntThreads          uint32
	th32ParentProcessID uint32
	pcPriClassBase      int32
	dwFlags             uint32
	szExeFile           [260]uint16
}

func activeConsoleSessionID() uint32 {
	r, _, _ := procWTSGetActiveConsoleSID.Call()
	return uint32(r)
}

func findWinlogonPID(sessionID uint32) (uint32, error) {
	snap, _, err := procCreateToolhelp32Snap.Call(th32csSnapProcess, 0)
	if snap == uintptr(syscall.InvalidHandle) || snap == 0 {
		return 0, fmt.Errorf("CreateToolhelp32Snapshot: %v", err)
	}
	defer syscall.CloseHandle(syscall.Handle(snap))

	var pe processEntry32W
	pe.dwSize = uint32(unsafe.Sizeof(pe))
	r, _, _ := procProcess32FirstW.Call(snap, uintptr(unsafe.Pointer(&pe)))
	for r != 0 {
		name := syscall.UTF16ToString(pe.szExeFile[:])
		if strings.EqualFold(name, "winlogon.exe") {
			var sid uint32
			if sr, _, _ := procProcessIDToSessionID.Call(uintptr(pe.th32ProcessID), uintptr(unsafe.Pointer(&sid))); sr != 0 && sid == sessionID {
				return pe.th32ProcessID, nil
			}
		}
		r, _, _ = procProcess32NextW.Call(snap, uintptr(unsafe.Pointer(&pe)))
	}
	return 0, fmt.Errorf("winlogon.exe not found in session %d", sessionID)
}

// launchInConsoleSession spawns myconnect-host.exe inside the active console session
// using winlogon.exe's SYSTEM token so it can control Task Manager, UAC prompts,
// and the Windows Lock/Login Screen (winsta0\winlogon).
func launchInConsoleSession(exePath, workDir string, sessionID uint32) (syscall.Handle, uint32, error) {
	wlPID, err := findWinlogonPID(sessionID)
	if err != nil {
		return 0, 0, err
	}
	hProc, err := windows.OpenProcess(windows.PROCESS_QUERY_INFORMATION, false, wlPID)
	if err != nil {
		return 0, 0, fmt.Errorf("OpenProcess(winlogon): %w", err)
	}
	defer windows.CloseHandle(hProc)

	var hTok windows.Token
	if err := windows.OpenProcessToken(hProc, windows.TOKEN_DUPLICATE|windows.TOKEN_QUERY, &hTok); err != nil {
		return 0, 0, fmt.Errorf("OpenProcessToken(winlogon): %w", err)
	}
	defer hTok.Close()

	var hDup windows.Token
	r, _, callErr := procDuplicateTokenEx.Call(
		uintptr(hTok),
		maximumAllowed,
		0,
		securityImpersonation,
		tokenPrimary,
		uintptr(unsafe.Pointer(&hDup)),
	)
	if r == 0 {
		return 0, 0, fmt.Errorf("DuplicateTokenEx: %v", callErr)
	}
	defer hDup.Close()

	// Bind duplicated primary token to the target console session ID.
	const tokenSessionID = 12
	sid := sessionID
	r, _, callErr = procSetTokenInformation.Call(
		uintptr(hDup),
		tokenSessionID,
		uintptr(unsafe.Pointer(&sid)),
		unsafe.Sizeof(sid),
	)
	if r == 0 {
		return 0, 0, fmt.Errorf("SetTokenInformation(SessionId): %v", callErr)
	}

	var env uintptr
	_, _, _ = procCreateEnvironmentBlock.Call(uintptr(unsafe.Pointer(&env)), uintptr(hDup), 0)
	if env != 0 {
		defer procDestroyEnvironmentBlock.Call(env)
	}

	appPtr, _ := syscall.UTF16PtrFromString(exePath)
	cmdLinePtr, _ := syscall.UTF16PtrFromString(`"` + exePath + `"`)
	dirPtr, _ := syscall.UTF16PtrFromString(workDir)
	deskPtr, _ := syscall.UTF16PtrFromString(`winsta0\default`)

	var si syscall.StartupInfo
	si.Cb = uint32(unsafe.Sizeof(si))
	si.Desktop = deskPtr
	var pi syscall.ProcessInformation

	flags := uint32(createNoWindow | createUnicodeEnv)
	r, _, callErr = procCreateProcessAsUserW.Call(
		uintptr(hDup),
		uintptr(unsafe.Pointer(appPtr)),
		uintptr(unsafe.Pointer(cmdLinePtr)),
		0,
		0,
		0,
		uintptr(flags),
		env,
		uintptr(unsafe.Pointer(dirPtr)),
		uintptr(unsafe.Pointer(&si)),
		uintptr(unsafe.Pointer(&pi)),
	)
	if r == 0 {
		return 0, 0, fmt.Errorf("CreateProcessAsUserW: %v", callErr)
	}
	_ = syscall.CloseHandle(pi.Thread)
	return pi.Process, pi.ProcessId, nil
}

type myConnectSvc struct {
	hostExe string
	workDir string
	logger  *log.Logger
}

func (m *myConnectSvc) Execute(args []string, r <-chan svc.ChangeRequest, changes chan<- svc.Status) (bool, uint32) {
	const accepted = svc.AcceptStop | svc.AcceptShutdown
	changes <- svc.Status{State: svc.StartPending}
	changes <- svc.Status{State: svc.Running, Accepts: accepted}
	m.logger.Printf("%s started (host=%s)", serviceName, m.hostExe)

	var childProc syscall.Handle
	var childPID uint32
	var childSession uint32 = 0xFFFFFFFF

	killChild := func() {
		if childProc != 0 {
			_ = syscall.TerminateProcess(childProc, 0)
			_ = syscall.CloseHandle(childProc)
			m.logger.Printf("Stopped host pid=%d", childPID)
			childProc = 0
			childPID = 0
			childSession = 0xFFFFFFFF
		}
	}
	defer killChild()

	ensureChild := func() {
		sid := activeConsoleSessionID()
		if sid == 0xFFFFFFFF {
			return
		}
		if childProc != 0 {
			var exitCode uint32
			err := syscall.GetExitCodeProcess(childProc, &exitCode)
			if err == nil && exitCode == 259 && childSession == sid { // STILL_ACTIVE
				return
			}
			m.logger.Printf("Host exited or console session changed (%d -> %d); restarting...", childSession, sid)
			killChild()
		}
		h, pid, err := launchInConsoleSession(m.hostExe, m.workDir, sid)
		if err != nil {
			m.logger.Printf("launchInConsoleSession(sid=%d) failed: %v", sid, err)
			return
		}
		childProc = h
		childPID = pid
		childSession = sid
		m.logger.Printf("Launched host pid=%d in console session %d", pid, sid)
	}

	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	ensureChild()

	for {
		select {
		case <-ticker.C:
			ensureChild()
		case c := <-r:
			switch c.Cmd {
			case svc.Interrogate:
				changes <- c.CurrentStatus
			case svc.Stop, svc.Shutdown:
				changes <- svc.Status{State: svc.StopPending}
				killChild()
				return false, 0
			}
		}
	}
}

func main() {
	checkFlag := flag.Bool("check", false, "Verify executable path and exit without registering service")
	flag.Parse()

	self, err := os.Executable()
	if err != nil {
		log.Fatal(err)
	}
	workDir := filepath.Dir(self)
	hostExe := filepath.Join(workDir, "myconnect-host.exe")

	if *checkFlag {
		fmt.Printf("%s OK (host=%s, exists=%v, consoleSession=%d)\n",
			serviceName, hostExe, fileExists(hostExe), activeConsoleSessionID())
		return
	}

	logPath := filepath.Join(workDir, "data", "service.log")
	_ = os.MkdirAll(filepath.Dir(logPath), 0o755)
	// Rotate service.log if it exceeds 1 MB so it never grows unbounded over months.
	if st, sErr := os.Stat(logPath); sErr == nil && st.Size() > 1024*1024 {
		bak := logPath + ".1"
		_ = os.Remove(bak)
		_ = os.Rename(logPath, bak)
	}
	lf, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	var logger *log.Logger
	if err == nil {
		defer lf.Close()
		logger = log.New(lf, "", log.LstdFlags)
	} else {
		logger = log.New(os.Stdout, "", log.LstdFlags)
	}

	isSvc, err := svc.IsWindowsService()
	if err != nil {
		logger.Fatalf("IsWindowsService failed: %v", err)
	}
	if !isSvc {
		fmt.Printf("Run this binary via install-service.ps1 (Administrator) to install %s.\n", serviceName)
		fmt.Printf("Host binary: %s (exists=%v)\n", hostExe, fileExists(hostExe))
		return
	}
	if err := svc.Run(serviceName, &myConnectSvc{hostExe: hostExe, workDir: workDir, logger: logger}); err != nil {
		logger.Fatalf("Service failed: %v", err)
	}
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}
