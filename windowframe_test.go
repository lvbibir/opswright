package main

import (
	"runtime"
	"testing"

	"github.com/egoist/mygo"
)

func TestFramelessForWindowsVersion(t *testing.T) {
	tests := []struct {
		name  string
		major uint32
		build uint32
		want  bool
	}{
		{name: "windows 10 1809 build 17763", major: 10, build: 17763, want: true},
		{name: "windows 10 22H2 build 19045", major: 10, build: 19045, want: true},
		{name: "last pre-windows 11 build", major: 10, build: 21999, want: true},
		{name: "windows 11 21H2 build 22000", major: 10, build: 22000, want: false},
		{name: "windows 11 22H2 build 22621", major: 10, build: 22621, want: false},
		{name: "windows 11 24H2 build 26100", major: 10, build: 26100, want: false},
		{name: "future major version with lower build", major: 11, build: 1000, want: false},
		{name: "windows 8.1", major: 6, build: 9600, want: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := framelessForWindowsVersion(tc.major, tc.build); got != tc.want {
				t.Errorf("framelessForWindowsVersion(%d, %d) = %v, want %v", tc.major, tc.build, got, tc.want)
			}
		})
	}
}

func TestApplyWorkspaceChrome(t *testing.T) {
	t.Run("frameless", func(t *testing.T) {
		var opts mygo.WindowOptions
		applyWorkspaceChrome(&opts, true)
		if !opts.Frameless {
			t.Fatal("Frameless = false, want true")
		}
		if opts.TitleBarStyle != "" || opts.TitleBarHeight != 0 || opts.HideWindowButtons {
			t.Errorf("unexpected hidden title bar fields on frameless window: %+v", opts)
		}
	})

	t.Run("hidden title bar", func(t *testing.T) {
		var opts mygo.WindowOptions
		applyWorkspaceChrome(&opts, false)
		if opts.Frameless {
			t.Fatal("Frameless = true, want false")
		}
		if opts.TitleBarStyle != mygo.TitleBarHiddenInset {
			t.Errorf("TitleBarStyle = %q, want %q", opts.TitleBarStyle, mygo.TitleBarHiddenInset)
		}
		if opts.TitleBarHeight != 40 {
			t.Errorf("TitleBarHeight = %d, want 40", opts.TitleBarHeight)
		}
		if !opts.HideWindowButtons {
			t.Error("HideWindowButtons = false, want true")
		}
	})
}

func TestWindowFramelessNonWindows(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("non-Windows behavior check")
	}
	if windowFrameless() {
		t.Fatalf("windowFrameless() = true on %s, want false", runtime.GOOS)
	}
}
