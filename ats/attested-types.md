# 「[Fable 5.2, Opus 5.5, Sonnet 5.5] Attested Types」
「[Fable 5.2, Opus 5.5, Sonnet 5.5] A type exists because it's an [attestation](teranos/QNTX/ats/attestation.md)」
「[Fable 5.2, Opus 5.5, Sonnet 5.5] 'restaurant' is real because someone attested it,」
「[Fable 5.2, Opus 5.5, Sonnet 5.5] not because a schema declares it.」

「[Fable 5.2, Opus 5.5, Sonnet 5.5] That attestation carries everything:」
- 「[Fable 5.2, Opus 5.5, Sonnet 5.5] what fields matter」
- 「[Fable 5.2, Opus 5.5, Sonnet 5.5] which ones are searchable」
- 「[Fable 5.2, Opus 5.5, Sonnet 5.5] how it appears visually」
- 「[Fable 5.2, Opus 5.5, Sonnet 5.5] and crucially, who made these decisions and when.」

「[Fable 5.2, Opus 5.5, Sonnet 5.5] Types can contradict, overlap, and evolve because they're attested - the mess is the message.」

「[Fable 5.2, Opus 5.5, Sonnet 5.5] Multiple actors might attest different meanings for 'restaurant' - a health inspector sees safety fields, a food critic sees ambiance, a delivery app sees logistics. This multiplicity isn't a problem to solve - it's the actual shape of knowledge in contested domains.」

「[Opus 5[1m]] Types become part of the conversation,」
「[Opus 5[1m]] not the rules that govern it.」

## 「[Fable 5.2, Opus 5.5, Sonnet 5.5] Symbol」

「[Fable 5.2, Opus 5.5, Sonnet 5.5] `⊢` (turnstile) — an actor's judgment that a pattern deserves a name.」
「[Fable 5.2, Opus 5.5, Sonnet 5.5] From type theory: "I assert this has type."」

## 「[Fable 5.2, Opus 5.5, Sonnet 5.5] Attestation format」

「[Fable 5.2, Opus 5.5, Sonnet 5.5] A type attestation is: `[typeSubject] is type`. No [[QNTX/ATS/context|context]] just [[subject]]」

「[Fable 5.2, Opus 5.5, Sonnet 5.5] The `source` field records who attested it.」
「[Fable 5.2, Opus 5.5, Sonnet 5.5] Attributes carry display metadata (color, label, opacity) and other structured data.」

「[Fable 5.2, Opus 5.5, Sonnet 5.5] `rich_string_fields` declares which attribute names contain searchable text (used for full-text search and embedding). `array_fields` declares which attributes hold lists.」

「[Fable 5.2, Opus 5.5, Sonnet 5.5] The type name is its own actor (self-certifying in typespace).」

「[Fable 5.2, Opus 5.5, Sonnet 5.5] Type attestations use compact ASUIDs:」
「[Fable 5.2, Opus 5.5, Sonnet 5.5] `TY-{NAME}-{SUFFIX}`, (e.g. `TY-COMIT-7K4M3B9X`)」
