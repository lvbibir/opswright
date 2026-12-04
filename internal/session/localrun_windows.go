//go:build windows

package session

import (
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
)

// scriptLauncher is how to run sh inside a WSL distribution: wsl.exe, with
// the arguments the distribution's own shell entries carry (the
// distribution, and the home folder so that the command does not inherit a
// Windows one and warn about it), then sh reading the script.
func scriptLauncher(sh Shell) (path string, prefix []string, ok bool) {
	d, isWSL := strings.CutPrefix(sh.ID, "wsl:")
	if !isWSL || d == "" || sh.Path == "" {
		return "", nil, false
	}
	prefix = append(append([]string(nil), sh.Args...), "sh", "-s", "--")
	return sh.Path, prefix, true
}

// scriptProcAttr keeps a console from being allocated for wsl.exe, which
// this GUI application has none of: without it every command would flash a
// console window.
func scriptProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
}
