/**
 * 「[Opus 5.5] ats-etcd FFI - C interface for the etcd window onto attestations.
 *
 * 「[Opus 5.5] Peer of ats-postgres's postgres_ffi.h, with the same result-type shape.」
 *
 * 「[Opus 5.5] Memory Management:」
 * 「[Opus 5.5] - Store pointers are freed with etcd_storage_free()」
 * 「[Opus 5.5] - Every result struct is freed with its *_result_free()」
 * 「[Opus 5.5] - A result that says success=false carries its reason in error_msg」」
 */

#ifndef QNTX_ETCD_FFI_H
#define QNTX_ETCD_FFI_H

#include <stdint.h>
#include <stdbool.h>
#include <stddef.h>

#ifdef __cplusplus
extern "C" {
#endif

typedef struct EtcdStore EtcdStore;

typedef struct {
    bool success;
    char *error_msg;
} StorageResultC;

typedef struct {
    bool success;
    char *error_msg;
    EtcdStore *store;
} OpenResultC;

typedef struct EtcdKeys EtcdKeys;

typedef struct {
    bool success;
    char *error_msg;
    EtcdKeys *keys;
} KeysOpenResultC;

typedef struct {
    bool success;
    char *error_msg;
    char *json;
} HeldResultC;

typedef struct EtcdWatch EtcdWatch;

typedef struct {
    bool success;
    char *error_msg;
    EtcdWatch *watch;
} WatchOpenResultC;

KeysOpenResultC etcd_keys_new(const char *endpoint, const char *prefix);
KeysOpenResultC etcd_keys_new_as(const char *endpoint, const char *prefix, const char *user, const char *password);
void etcd_keys_free(EtcdKeys *keys);
StorageResultC etcd_keys_set(EtcdKeys *keys, const char *whole_json, const char *stays_json);
HeldResultC etcd_keys_held(EtcdKeys *keys);
HeldResultC etcd_keys_read(EtcdKeys *keys, const char *keys_json);
HeldResultC etcd_keys_swap(EtcdKeys *keys, const char *swap_json);
HeldResultC etcd_keys_present(EtcdKeys *keys, const char *name, const char *value, int64_t ttl, int64_t lease);
StorageResultC etcd_keys_absent(EtcdKeys *keys, int64_t lease);
void etcd_keys_open_result_free(KeysOpenResultC result);
void etcd_held_result_free(HeldResultC result);

WatchOpenResultC etcd_watch_new_as(const char *endpoint, const char *key, const char *user, const char *password);
HeldResultC etcd_watch_now(const EtcdWatch *watch);
StorageResultC etcd_watch_again(EtcdWatch *watch);
StorageResultC etcd_watch_missed(EtcdWatch *watch);
void etcd_watch_free(EtcdWatch *watch);
void etcd_watch_open_result_free(WatchOpenResultC result);

OpenResultC etcd_storage_new(const char *endpoint, const char *ns);
void etcd_storage_free(EtcdStore *store);

StorageResultC etcd_storage_put(EtcdStore *store, const char *attestation_json);

void etcd_open_result_free(OpenResultC result);
void etcd_storage_result_free(StorageResultC result);

const char *etcd_storage_version(void);

#ifdef __cplusplus
}
#endif

#endif /* QNTX_ETCD_FFI_H */
