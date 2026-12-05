//go:build windows

package main

import "golang.org/x/sys/windows"

// windowFrameless reports whether the main window should be frameless on this
// version of Windows. RtlGetVersion tells the version whatever the
// executable's manifest declares, as MyGo's own check does.
func windowFrameless() bool {
	v := windows.RtlGetVersion()
	return framelessForWindowsVersion(v.MajorVersion, v.BuildNumber)
}
