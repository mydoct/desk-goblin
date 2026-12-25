//go:build !windows

package main

import (
	"errors"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

func detach(cmd *exec.Cmd)     { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }
func hideWindow(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }

func killTree(pid int) {
	if pid > 1 {
		syscall.Kill(-pid, syscall.SIGTERM)
	}
}

func forceKillTree(pid int) {
	if pid > 1 {
		syscall.Kill(-pid, syscall.SIGKILL)
	}
}

func lockFile(path string) (func(), error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, err
	}
	return func() { f.Close() }, nil
}

func openTarget(target string) error {
	if runtime.GOOS == "darwin" {
		return exec.Command("/usr/bin/open", target).Run()
	}
	return exec.Command("xdg-open", target).Run()
}

func openApp(name string) error {
	if runtime.GOOS != "darwin" {
		return errors.New("opening apps by name only works on a Mac; websites work everywhere")
	}
	return exec.Command("/usr/bin/open", "-a", name).Run()
}

// Text is passed as an argument, never pasted into the script.
func notify(text string) {
	if runtime.GOOS == "darwin" {
		exec.Command("/usr/bin/osascript", "-e", "on run argv",
			"-e", `display notification (item 1 of argv) with title "Desk Goblin" sound name "Glass"`,
			"-e", "end run", "--", text).Run()
		return
	}
	exec.Command("notify-send", "--", appName, text).Run()
}

func alert(text string) {
	if runtime.GOOS == "darwin" {
		exec.Command("/usr/bin/osascript", "-e", "on run argv",
			"-e", `display alert "Desk Goblin" message (item 1 of argv)`,
			"-e", "end run", "--", text).Run()
	}
}

func freeDisk(path string) uint64 {
	var s unix.Statfs_t
	if unix.Statfs(path, &s) != nil {
		return 0
	}
	return uint64(s.Bavail) * uint64(s.Bsize)
}

func sysctl(key string) string {
	out, _ := exec.Command("/usr/sbin/sysctl", "-n", key).Output()
	return strings.TrimSpace(string(out))
}
