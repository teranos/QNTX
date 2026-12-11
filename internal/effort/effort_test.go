package effort

import "testing"

func TestNothingRunsBelowMedium(t *testing.T) {
	for level, want := range map[string]string{"": "medium", "off": "medium", "minimal": "medium", "low": "medium",
		"medium": "medium", "high": "high", "xhigh": "xhigh", "max": "max"} {
		if got := Floor(level); got != want {
			t.Errorf("Floor(%q) = %q, want %q", level, got, want)
		}
	}
	if Low("") || Low("medium") || !Low("low") || !Low("minimal") {
		t.Error("Low names only the levels under medium")
	}
}
