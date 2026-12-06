package statusline

import "time"

// "Think of the island as a temporary observability surface"
// 「[Opus 5.5] The row's own readouts, so the island says the node's numbers as the row says them.」

// ShortDuration is a length as the row writes it: 3d4h, 1h30m, 9m.
func ShortDuration(d time.Duration) string { return shortDuration(d) }

// ShortBytes is a size as the row writes it: 310MB.
func ShortBytes(n uint64) string { return shortBytes(n) }
