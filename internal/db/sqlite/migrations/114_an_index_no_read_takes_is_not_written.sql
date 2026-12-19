-- "so, what is the biggest PERF you see potentially?"
-- "sure"
--
-- Every put writes a page of every index, read or not. On 2026-12-13 every
-- statement the Go and Rust tests sent to the attestation tables, 22,210 of
-- them, was planned with these and without them: four plans changed, from a
-- single-column index to the (name, created_at) one beside it, and none
-- scanned a table or sorted where it had not. Over 500 puts a put wrote
-- 149,779 bytes of WAL with them and 87,303 without.
DROP INDEX IF EXISTS idx_attestations_actors;
DROP INDEX IF EXISTS idx_attestations_actors_timestamp;
DROP INDEX IF EXISTS idx_attestations_actors_context_timestamp;
DROP INDEX IF EXISTS idx_attestations_contexts;
DROP INDEX IF EXISTS idx_attestations_predicates;
DROP INDEX IF EXISTS idx_attestations_subjects;
DROP INDEX IF EXISTS idx_attestations_timestamp;
DROP INDEX IF EXISTS idx_junc_actor_context;
DROP INDEX IF EXISTS idx_junc_actor;
DROP INDEX IF EXISTS idx_junc_context;
DROP INDEX IF EXISTS idx_junc_predicate;
DROP INDEX IF EXISTS idx_junc_subject;
