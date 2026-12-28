# 「[Opus 5.6] ADR-063: Firestore」

「[Opus 5.6] Date: 2026-12-28」
「[Opus 5.6] Status: Proposed」

"Does google give us free databases like Azure does ?"
"like forever free"
"but cant we say like, its a QNTX namespace"
"so we want a Firestore Namespace, store and retrieved as attestations"

- 「[Opus 5.6] A namespace is given Firestore as it is given any storage ([ADR-026](ADR-026-Namespaces.md)): kind `firestore`, and the Google project whose default database keeps it.」
- 「[Opus 5.6] A write lands as it does for every kind ([ADR-037](ADR-037-operational-db.md)), and Firestore is sent it and taken in from.」
- 「[Opus 5.6] The backend is `crates/ats-firestore` and `ats/storage/firestorecgo` ([ADR-023](ADR-023-storage-backend-selection.md)).」
- 「[Opus 5.6] The node is let in as the service account it already is at Google. No key of Firestore's is kept anywhere.」

"more like an alternative home to the QNTX Provenance subsystem work, more that kind of direction"
"i want another environemtn to see if it would work in it and hwo and hwo fast."

## 「[Opus 5.6] What it costs」

"but, what would it have costed if paid for  ?"

- 「[Opus 5.6] Provenance of one laptop, every day, 90 days kept: about €0.70 a month with nothing free, about €0.22 with what Google gives free. Measured on 2026-12-23: 8,700 events and 29 MB a day.」
- 「[Opus 5.6] The free 1 GiB is full after about five weeks of that. A project without billing then refuses writes, and what was written waits in the landing file.」

"it just seems like nothing, for what it would give us in return"

- 「[Opus 5.6] Firestore writes an index entry for every field of every document unless told not to. The store switches those off for all but the time, which is the only thing a namespace is taken in by.」

"right, so it's not trivial per se"
"it is its own kind of thing"
