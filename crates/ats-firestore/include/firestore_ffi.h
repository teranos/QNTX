/**
 * ats-firestore FFI - C interface for the Firestore attestation store.
 *
 * Peer of ats-duckdb's duckdb_ffi.h. Same result-type shape so Go can share
 * memory-management habits.
 *
 * Memory Management:
 * - Store pointers are freed with firestore_storage_free()
 * - Every result struct is freed with its *_result_free()
 * - A result that says success=false carries its reason in error_msg
 */

#ifndef QNTX_FIRESTORE_FFI_H
#define QNTX_FIRESTORE_FFI_H

#include <stdint.h>
#include <stdbool.h>
#include <stddef.h>

#ifdef __cplusplus
extern "C" {
#endif

/* Opaque store handle */
typedef struct FirestoreStore FirestoreStore;

typedef struct {
    bool success;
    char *error_msg;
} StorageResultC;

typedef struct {
    bool success;
    char *error_msg;
    char *attestation_json;
} AttestationResultC;

/* An opened store, or why it did not open. */
typedef struct {
    bool success;
    char *error_msg;
    FirestoreStore *store;
} OpenResultC;

/* Whether an attestation is held, and for a get, the attestation. */
typedef struct {
    bool success;
    char *error_msg;
    bool found;
    char *attestation_json;
} FoundResultC;

typedef struct {
    bool success;
    char *error_msg;
    size_t count;
} CountResultC;

/* The namespace's attestations in the default database of project, asked of
 * Firestore at the address at and let in by token.
 * firestore_open_result_free frees the result and leaves the store. */
OpenResultC firestore_storage_new(const char *at, const char *project, const char *namespace, const char *token);

/* Takes the token the calls after this are let in by. */
StorageResultC firestore_storage_let_in(const FirestoreStore *store, const char *token);
void firestore_storage_free(FirestoreStore *store);

StorageResultC firestore_storage_put(FirestoreStore *store, const char *attestation_json);
FoundResultC firestore_storage_get(const FirestoreStore *store, const char *id);
FoundResultC firestore_storage_exists(const FirestoreStore *store, const char *id);
CountResultC firestore_storage_count(const FirestoreStore *store);

/* Part of what the filter matches: {"attestations": [...], "next": ...}. next is
 * null on the last page, and otherwise the filter's "after" for the next. */
AttestationResultC firestore_storage_query(const FirestoreStore *store, const char *filter_json);
CountResultC firestore_storage_write_batch(const FirestoreStore *store, const char *attestations_json);

void firestore_open_result_free(OpenResultC result);
void firestore_found_result_free(FoundResultC result);
void firestore_storage_result_free(StorageResultC result);
void firestore_attestation_result_free(AttestationResultC result);
void firestore_count_result_free(CountResultC result);

const char *firestore_storage_version(void);

#ifdef __cplusplus
}
#endif

#endif /* QNTX_FIRESTORE_FFI_H */
