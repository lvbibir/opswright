//go:build ignore

// traygen generates the tray-only artwork without changing the application
// icons or their sources. Run from the repository root: go run icon/traygen.go
//
// The tray shows the colorful logo, rounded, at the size the system asks for.
// MyGo's tray accepts PNG, so its native renderer is used here at generation
// time, never during app startup.
package main

import (
	"image/png"
	"log"
	"os"

	"github.com/egoist/mygo/ui"
)

const traySize = 36

func main() {
	logo, err := os.ReadFile("icon/logo-ui.png")
	check(err)
	bitmap, err := ui.DecodeBitmap(logo)
	check(err)

	t := ui.NewTester(func(c *ui.Context) {
		theme := *ui.LightTheme()
		theme.Background = ui.Transparent
		c.SetTheme(&theme)
		ui.Image(c, bitmap).Size(traySize, traySize).Radius(8)
	}, traySize, traySize)
	f, err := os.Create("icon/tray-color.png")
	check(err)
	check(png.Encode(f, t.Image()))
	check(f.Close())
}

func check(err error) {
	if err != nil {
		log.Fatal(err)
	}
}
