package server

import "testing"

func TestShakenEffortIsNeverLow(t *testing.T) {
	for named, want := range map[string]string{"": "medium", "low": "medium", "medium": "medium", "high": "high", "xhigh": "xhigh", "max": "max"} {
		if got := shakenEffort(named); got != want {
			t.Errorf("shakenEffort(%q) = %q, want %q", named, got, want)
		}
	}
}
