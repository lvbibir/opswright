package main

import "github.com/egoist/mygo"

// windows11Build is the first Windows 11 build (22000). Earlier builds
// (Windows 10) draw a 1px visible DWM border line along the left, right and
// bottom of a hidden-title-bar window; MyGo's frameless window expands its
// client area over that pixel while keeping the invisible resize borders, top
// resize edge and drop shadow.
const windows11Build = 22000

// framelessForWindowsVersion reports whether the main window on Windows
// should use Frameless for the OS version reported by RtlGetVersion. It is
// true exactly where MyGo's own Windows 11 check is false, so the window
// always takes the one mode in which MyGo covers the visible border line:
// Windows 10 and earlier are frameless, Windows 11 (build 22000+) and later
// major versions keep the hidden title bar and the native rounded corners.
func framelessForWindowsVersion(major, build uint32) bool {
	return major < 10 || (major == 10 && build < windows11Build)
}

// applyWorkspaceChrome configures the frame chrome of the main window, which
// draws its own title area and window controls.
func applyWorkspaceChrome(opts *mygo.WindowOptions, frameless bool) {
	if frameless {
		// Windows 10: MyGo only covers the 1px visible DWM border on frameless
		// windows; the view still draws the title bar and window controls.
		opts.Frameless = true
	} else {
		// One unified toolbar: the page draws the title area, the window
		// controls sit over it.
		opts.TitleBarStyle = mygo.TitleBarHiddenInset
		opts.TitleBarHeight = 40
		// The title bar draws the window's buttons, in the app's look
		// (app.WindowControls).
		opts.HideWindowButtons = true
	}
}
