//go:build !windows

package session

import "syscall"

// scriptLauncher is how to run sh inside the Unix environment of sh: this
// computer's own sh, whatever the login shell is, because the scripts are
// written for POSIX sh rather than for the user's shell.
func scriptLauncher(Shell) (path string, prefix []string, ok bool) {
	return "/bin/sh", []string{"-s", "--"}, true
}

// scriptProcAttr is unset: a Unix process needs nothing to run unnoticed.
func scriptProcAttr() *syscall.SysProcAttr { return nil }
