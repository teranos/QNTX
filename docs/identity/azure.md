# 「[Opus 5.6] Azure」

"and i could have my azure as another root identity"

「[Opus 5.6] Account: `azure:<tenant id>:<object id>`, the `tid` and `oid` of Microsoft's identity token. The username is renamed and reused, so it is the handle and never the identity.」

「[Opus 5.6] `az ad signed-in-user show --query id -o tsv` says your object id, and `az account show --query tenantId -o tsv` the tenant.」

## 「[Opus 5.6] At Azure」

「[Opus 5.6] An app registration in the tenant whose accounts sign in, and a federated credential on it that trusts the node. No client secret is made.」

- 「[Opus 5.6] Supported account types: this organizational directory only」
- 「[Opus 5.6] Redirect URI, of type Web: `<public_origin>/auth/binding/callback`」
- 「[Opus 5.6] Federated credential, of type Other issuer: issuer `<public_origin>`, subject the node's DID, audience `api://AzureADTokenExchange`」

## 「[Opus 5.6] In am.toml」

「[Opus 5.6] The Application (client) ID and the Directory (tenant) ID, as the registration's Overview shows them.」

```toml
「[Opus 5.6] [auth.provider.azure]」
「[Opus 5.6] client_id = "00000000-0000-0000-0000-000000000000"」
「[Opus 5.6] tenant_id = "00000000-0000-0000-0000-000000000000"」
```

「[Opus 5.6] A door takes its own client under `[auth.door.<namespace>.provider.azure]`.」

## 「[Opus 5.6] What Azure does differently」

- 「[Opus 5.6] The node proves itself with an identity token it issues, so there is no secret to keep or to expire. Microsoft reads the node's keys at `public_origin`, so a node whose `public_origin` is not `https` does not offer Azure, and says so in its log.」
- 「[Opus 5.6] One tenant, by its GUID. `common` is refused: it admits every tenant, and whoever runs a tenant says what its accounts are called.」
- 「[Opus 5.6] Userinfo carries neither `tid` nor `oid`, so the identity token is verified, as [Apple](apple.md)'s is.」
