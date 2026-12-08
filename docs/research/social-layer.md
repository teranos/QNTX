# Social Layer Research

## Current State

AT Protocol plugin implemented. Posts, follows, likes, timeline, notifications all work. Timeline sync creates attestations (`post-uri appeared-in-timeline atproto {author, text}`).

## Open Questions

「[Fable 5.2, Opus 5.5, Sonnet 5.5] **Should QNTX be a social client?** Post, follow, like directly from QNTX UI? --> Yes, the mobile App should be this.」

**How do multiple protocols work together?** AT Protocol + ActivityPub. Unified timeline? Cross-protocol identity mapping?

**Feed vs sync distinction?** `/timeline` returns JSON. Sync creates attestations. When do you want each?
