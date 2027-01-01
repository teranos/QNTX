package ucan

import (
	"bytes"
	"testing"

	errors "github.com/teranos/sacred-error"
)

// 「[Claude] Bytes are read before a signature is looked at, and go-ipld-prime v0.21.0 went as deep as they」
// 「[Claude] do: 3 MB of lists in lists overflowed the stack, which ends the process and no recover catches」
// 「[Claude] (CVE-2026-42328). v0.23.0 stops at a depth.」
func TestListsInListsAreRefused(t *testing.T) {
	deep := append(bytes.Repeat([]byte{0x81}, 3<<20), 0x80)
	if _, err := Read(deep); !errors.Is(err, ErrUnread) {
		t.Fatalf("3 MB of lists in lists: %v", err)
	}
}
