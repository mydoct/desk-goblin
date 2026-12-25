package main

import (
	"errors"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const createNoWindow = 0x08000000

func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow | windows.CREATE_NEW_PROCESS_GROUP}
}
func hideWindow(cmd *exec.Cmd) { detach(cmd) }

func killTree(pid int) { forceKillTree(pid) }
func forceKillTree(pid int) {
	if pid > 1 {
		c := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(pid))
		hideWindow(c)
		c.Run()
	}
}

func lockFile(path string) (func(), error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	err = windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &windows.Overlapped{})
	if err != nil {
		f.Close()
		return nil, err
	}
	return func() { f.Close() }, nil
}

func openTarget(target string) error {
	return exec.Command("rundll32", "url.dll,FileProtocolHandler", target).Start()
}

func openApp(string) error {
	return errors.New("opening apps by name only works on a Mac; websites work everywhere")
}

func notify(text string) {
	c := exec.Command("powershell", "-NoProfile", "-Command", `Add-Type -AssemblyName System.Windows.Forms
$n = New-Object System.Windows.Forms.NotifyIcon
$n.Icon = [System.Drawing.SystemIcons]::Information
$n.Visible = $true
$n.ShowBalloonTip(10000, 'Desk Goblin', $env:LOCALAI_TEXT, 'Info')
Start-Sleep 10
$n.Dispose()`)
	c.Env = append(os.Environ(), "LOCALAI_TEXT="+text)
	hideWindow(c)
	c.Run()
}

func alert(text string) {
	t, _ := windows.UTF16PtrFromString(text)
	c, _ := windows.UTF16PtrFromString(appName)
	windows.MessageBox(0, t, c, 0)
}

func freeDisk(path string) uint64 {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0
	}
	var free, total, all uint64
	if windows.GetDiskFreeSpaceEx(p, &free, &total, &all) != nil {
		return 0
	}
	return free
}

func sysctl(string) string { return "" }

type memoryStatusEx struct {
	length, load                                                                      uint32
	totalPhys, availPhys, totalPage, availPage, totalVirtual, availVirtual, availExtd uint64
}

func windowsRAM() uint64 {
	m := memoryStatusEx{}
	m.length = uint32(unsafe.Sizeof(m))
	windows.NewLazySystemDLL("kernel32.dll").NewProc("GlobalMemoryStatusEx").Call(uintptr(unsafe.Pointer(&m)))
	return m.totalPhys
}
