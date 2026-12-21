//go:build darwin

package async

import (
	"testing"
)

func TestGetMemoryStats(t *testing.T) {
	total, available, err := getMemoryStats()

	if err != nil {
		t.Fatalf("getMemoryStats failed: %v", err)
	}

	t.Logf("Total memory: %d bytes (%.2f GB)", total, float64(total)/1024/1024/1024)
	t.Logf("Available memory: %d bytes (%.2f GB)", available, float64(available)/1024/1024/1024)

	// Sanity checks
	if total == 0 {
		t.Error("Total memory is 0 - detection failed")
	}

	if total < 1024*1024*1024 {
		t.Errorf("Total memory suspiciously low: %.2f GB", float64(total)/1024/1024/1024)
	}

	if total > 1024*1024*1024*1024 {
		t.Errorf("Total memory suspiciously high: %.2f GB", float64(total)/1024/1024/1024)
	}

	if available > total {
		t.Errorf("Available memory (%d) greater than total (%d)", available, total)
	}
}
