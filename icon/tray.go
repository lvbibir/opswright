// Package icon provides the artwork used by the application icon.
package icon

import (
	_ "embed"
)

// Tray artwork is generated from Opswright's logo-ui.png by traygen.go,
// independently of the application icons.
//
//go:embed tray-color.png
var trayColor []byte

// TrayPNG returns the native tray artwork, which the OS does not tint.
func TrayPNG() []byte { return trayColor }
