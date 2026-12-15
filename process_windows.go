//go:build windows

package main

import (
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"unsafe"
)

// CLI discovery resolves supported npm shims to Node scripts before this call.
// Never route a user's question through cmd.exe or a PowerShell expression.
func command(path string, args ...string) *exec.Cmd { return exec.Command(path, args...) }
func isolate(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x00000200 | 0x08000000}
}
func killTree(cmd *exec.Cmd) {
	if cmd.Process != nil {
		c := exec.Command("taskkill.exe", "/PID", strconv.Itoa(cmd.Process.Pid), "/T", "/F")
		c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
		_ = c.Run()
		_ = cmd.Process.Kill()
	}
}

// interruptAttached stops a foreground sign-in and any CLI it launched, so the
// console window can close when Chorus exits.
func interruptAttached(cmd *exec.Cmd) { killTree(cmd) }

var shellExecute = syscall.NewLazyDLL("shell32.dll").NewProc("ShellExecuteW")

// openBrowser asks Windows to open the URL in the default browser, the way
// ordinary applications do. rundll32 url.dll,FileProtocolHandler also works but
// is a pattern antivirus models associate with malware.
func openBrowser(url string) {
	verb, err := syscall.UTF16PtrFromString("open")
	if err != nil {
		return
	}
	target, err := syscall.UTF16PtrFromString(url)
	if err != nil {
		return
	}
	const swShowNormal = 1
	_, _, _ = shellExecute.Call(0, uintptr(unsafe.Pointer(verb)), uintptr(unsafe.Pointer(target)), 0, 0, swShowNormal)
}
func console() (*os.File, *os.File, error) {
	in, err := os.OpenFile("CONIN$", os.O_RDWR, 0)
	if err != nil {
		return nil, nil, err
	}
	out, err := os.OpenFile("CONOUT$", os.O_RDWR, 0)
	if err != nil {
		in.Close()
		return nil, nil, err
	}
	return in, out, nil
}
