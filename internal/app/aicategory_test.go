package app

import (
	"testing"

	"github.com/lvbibir/opswright/internal/ai/policy"
	"github.com/lvbibir/opswright/locales"
)

// TestCategoryAndRefusalText: the approval card shows the grade's category
// and a gate refusal in the user's language, and leaves a value it does
// not know alone rather than blanking it.
func TestCategoryAndRefusalText(t *testing.T) {
	// Every category the policy package grades an action with.
	for _, cat := range []string{"read", "sensitive-read", "low-write", "write", "install", "service", "delete", "permission", "network", "critical", "exec-config", "unknown"} {
		if got := categoryOf(en, cat); got == "" || got == cat {
			t.Errorf("category %q is not translated: %q", cat, got)
		}
	}
	if got := categoryOf(en, "brand-new"); got != "brand-new" {
		t.Errorf("an unknown category was changed: %q", got)
	}
	if got := categoryOf(en, ""); got != "" {
		t.Errorf("the empty category was changed: %q", got)
	}
	zh := locales.In("zh-Hans")
	if got := categoryOf(zh, "sensitive-read"); got == "" || got == "sensitive-read" || got == categoryOf(en, "sensitive-read") {
		t.Errorf("zh-Hans category: %q", got)
	}

	// The gate's own refusal sentences, matched by the exported constants.
	for _, refusal := range []string{policy.RefusalRejected, policy.RefusalTimedOut, policy.RefusalNoAsk, policy.RefusalCancelled} {
		if got := securityText(en, refusal); got == "" || got == refusal {
			t.Errorf("refusal %q is not translated: %q", refusal, got)
		}
	}
	// Anything else still passes through untouched.
	if got := securityText(en, "some remote error"); got != "some remote error" {
		t.Errorf("an unknown message was changed: %q", got)
	}
}
