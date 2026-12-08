package settings

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCloseTabsBeforeQuitDefaultAndPersistence(t *testing.T) {
	if !Default().CloseTabsBeforeQuit {
		t.Fatal("closing tabs before quitting must default on")
	}
	path := filepath.Join(t.TempDir(), "settings.json")
	// Settings written before the preference existed keep closing tabs first.
	for _, raw := range []string{`{}`, `{"theme":"dark"}`} {
		if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
		s, err := Load(path)
		if err != nil || !s.CloseTabsBeforeQuit {
			t.Fatalf("load %s: closeTabs=%v, %v", raw, s.CloseTabsBeforeQuit, err)
		}
	}
	for _, want := range []bool{true, false} {
		s := Default()
		s.CloseTabsBeforeQuit = want
		if err := Save(path, s); err != nil {
			t.Fatal(err)
		}
		saved, err := Load(path)
		if err != nil || saved.CloseTabsBeforeQuit != want {
			t.Fatalf("roundtrip %v: %+v, %v", want, saved, err)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(data), `"closeTabsBeforeQuit":`) {
			t.Fatal("preference omitted from saved settings")
		}
	}
}
