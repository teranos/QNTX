/**
 * ats-azuresql FFI - C interface for the Azure SQL attestation store.
 *
 * Peer of ats-duckdb's duckdb_ffi.h. Same result-type shape so Go can share
 * memory-management habits.
 *
 * Memory Management:
 * - Store pointers are freed with azuresql_storage_free()
 * - Every result struct is freed with its *_result_free()
 * - A result that says success=false carries its reason in error_msg
 */

#ifndef QNTX_AZURESQL_FFI_H
#define QNTX_AZURESQL_FFI_H

#include <stdint.h>
#include <stdbool.h>
#include <stddef.h>

#ifdef __cplusplus
extern "C" {
#endif

/* Opaque store handle */
typedef struct AzureSqlStore AzureSqlStore;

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
    AzureSqlStore *store;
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

/* A store at the database an ADO.NET connection string names, reaching nothing
 * yet. azuresql_open_result_free frees the result and leaves the store. */
OpenResultC azuresql_storage_new(const char *connection, const char *namespace);
/* The Entra token every login from here on is made with. */
StorageResultC azuresql_storage_log_in_with(const AzureSqlStore *store, const char *token);
void azuresql_storage_free(AzureSqlStore *store);

StorageResultC azuresql_storage_put(AzureSqlStore *store, const char *attestation_json);
FoundResultC azuresql_storage_get(const AzureSqlStore *store, const char *id);
FoundResultC azuresql_storage_exists(const AzureSqlStore *store, const char *id);
CountResultC azuresql_storage_count(const AzureSqlStore *store);
AttestationResultC azuresql_storage_query(const AzureSqlStore *store, const char *filter_json);
CountResultC azuresql_storage_write_batch(const AzureSqlStore *store, const char *attestations_json);

void azuresql_open_result_free(OpenResultC result);
void azuresql_found_result_free(FoundResultC result);
void azuresql_storage_result_free(StorageResultC result);
void azuresql_attestation_result_free(AttestationResultC result);
void azuresql_count_result_free(CountResultC result);

const char *azuresql_storage_version(void);

#ifdef __cplusplus
}
#endif

#endif /* QNTX_AZURESQL_FFI_H */
