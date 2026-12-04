//go:build windows

package session

import (
	"slices"
	"testing"
)

// TestLocalScriptWSL: a WSL distribution is read through wsl.exe, with the
// distribution's own arguments and sh reading the script; no Windows shell
// is, and neither is a distribution whose wsl.exe was not found.
func TestLocalScriptWSL(t *testing.T) {
	sh := Shell{ID: "wsl:Ubuntu", Name: "WSL · Ubuntu", Path: `C:\Windows\System32\wsl.exe`, Args: []string{"-d", "Ubuntu", "--cd", "~"}, Unix: true}
	r, ok := LocalScript(sh)
	if !ok {
		t.Fatal("a WSL distribution runs no scripts")
	}
	lr, ok := r.(*localRunner)
	if !ok {
		t.Fatalf("runner %T", r)
	}
	if lr.path != sh.Path {
		t.Errorf("path %q, want %q", lr.path, sh.Path)
	}
	if want := []string{"-d", "Ubuntu", "--cd", "~", "sh", "-s", "--"}; !slices.Equal(lr.prefix, want) {
		t.Errorf("prefix %q, want %q", lr.prefix, want)
	}

	for _, id := range []string{"pwsh", "powershell", "cmd", "gitbash"} {
		if _, ok := LocalScript(Shell{ID: id, Path: `C:\Windows\System32\cmd.exe`}); ok {
			t.Errorf("%s runs scripts", id)
		}
	}
	if _, ok := LocalScript(Shell{ID: "wsl:Ubuntu", Unix: true}); ok {
		t.Error("a distribution with no wsl.exe runs scripts")
	}
	if _, ok := LocalScript(Shell{ID: "wsl:", Path: sh.Path, Unix: true}); ok {
		t.Error("a shell with no distribution runs scripts")
	}

	// Two runners of the same distribution are the same target; another
	// distribution's is another.
	other, ok := LocalScript(Shell{ID: "wsl:Ubuntu", Path: sh.Path, Args: sh.Args, Unix: true})
	if !ok || !r.Same(other) {
		t.Error("the same distribution twice is not the same target")
	}
	debian, _ := LocalScript(Shell{ID: "wsl:Debian", Path: sh.Path, Args: []string{"-d", "Debian", "--cd", "~"}, Unix: true})
	if r.Same(debian) {
		t.Error("another distribution is the same target")
	}
}
