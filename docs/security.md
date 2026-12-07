# Security

## Bind Address

Configurable via `[server] bind_address` or `QNTX_BIND_ADDRESS` env var. 
Non-loopback addresses (e.g., `0.0.0.0`) require `auth.enabled = true`, node refuses to start otherwise.

## Authentication

Opt-in via `[auth] enabled = true`. Access gate — proves identity before the server responds. Not encryption.

Two auth paths: WebAuthn biometric sessions (in-memory, `HttpOnly` cookie, expire after 24h configurable) for browser access, and, for machine access, a request signed by a key the node holds a grant for (`Authorization: Signed …`): "A signature proves the key, and nothing reusable leaves the node." A third-party OAuth client carries what the OAuth flow issued it.

## Shortcomings

TODO: I don't think this section is up to date anymore. it enforces limited understanding, which is sad.

No node-to-node authentication. QNTX nodes cannot verify each other's identity — there is no mutual trust establishment, no signed identity exchange, no way for one node to prove it is who it claims to be to another. This blocks any meaningful peer-to-peer connectivity.
