//go:build !windows

package main

// windowFrameless reports whether the main window should be frameless.
// Only Windows versions before Windows 11 need this workaround.
func windowFrameless() bool { return false }
