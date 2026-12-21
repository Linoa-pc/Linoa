# 03 — Authentication

This document defines how servers authenticate each other (federation) and how users authenticate to their home server (client sessions, devices, and account security).

## 1. Server Keys

Every Linoa server MUST possess at least one **Ed25519** signing key pair.

- **Key ID**: `key_<ULID>` (e.g., `key_01JCKZ8Q4M2X9R7T3V5W6Y8BDR`). Chosen by the server, unique within the server.
- **Public key**: raw 32-byte Ed25519 public key, base64url without padding, published in the server descriptor (`/.well-known/linoa`) together with the server's full key history ([01-identifiers-and-discovery.md](01-identifiers-and-discovery.md) §6).
- **Private key**: MUST be stored outside version control with restrictive permissions (or in an HSM/KMS). It MUST NOT be included in descriptors, logs, or error messages.
- Keys are used for:
  1. Signing the server descriptor.
  2. Signing every federation HTTP request.
  3. Signing canonical community events when the server is a community authority host (`authority` signature), and `origin_signature` for events it originates (including `actor_signature` verification when applicable).

### 1.1 Descriptor Signature

The descriptor object contains a `signature` member `{ "key_id", "alg": "ed25519", "value" }`.

Verification:

1. Let `unsigned` be the descriptor JSON object with the `signature` member removed.
2. Compute `JCS(unsigned)` per RFC 8785 and encode as UTF-8.
3. Verify `signature.value` (base64url, no padding) using the public key for `signature.key_id` as listed in the descriptor's `keys` array. `signature.alg` MUST be `"ed25519"`.
4. The signing key (`signature.key_id`) MUST have `status` `"active"` or `"retired"` in the descriptor and MUST NOT be `"revoked"`.

### 1.2 Key History, Rotation, and Continuity

The descriptor's `keys` array is the server's **permanent key history**: every key ever used MUST remain listed with its public key, validity window, status, and rotation proof. Details and fields are defined in [01-identifiers-and-discovery.md](01-identifiers-and-discovery.md) §6.3–6.7. Summary of the verification rules:

- **Trust state**: each peer stores, per remote server, the set of trusted key records (`key_id` + `public_key`) and the descriptor's current state. First contact trusts the descriptor signing key and its verified chain over TLS (TOFU).
- **Continuity**: a new descriptor is trusted if its signing key's `rotation_proof` chain reaches a key in the peer's trusted set for that server. This works even if the peer missed intermediate descriptors for longer than the rotation overlap.
- **Rotation overlap**: the old key's `valid_until` MUST be at least 24 hours after the new key's `valid_from`, and both keys are accepted for request verification during the overlap.
- **Retired keys** remain valid for historical signatures made within their validity window.
- **Revoked keys** (`status: "revoked"`, `revoked_at` set) MUST be rejected for new requests, and for events whose signing time is after `revoked_at`. A revoked key in a rotation chain cannot establish automatic trust in successor keys; manual re-trust is required unless the successor was already trusted.
- **Recovery from key loss/compromise**: publish a new root key (`rotation_proof: null`); peers reject automatically and require an operator to manually re-trust the new key fingerprint out-of-band. Peers MUST NOT silently auto-trust after a continuity failure.

### 1.3 Key Validity Checks for Signatures

- **Requests**: the signature key MUST be listed in the sender's descriptor, not revoked at the `Linoa-Timestamp` time, and `Linoa-Timestamp` MUST fall within `[valid_from, valid_until]` (or `valid_until: null` for active keys), allowing ±300 s clock skew. A key marked revoked may never sign new requests, even if the timestamp is before `revoked_at`.
- **Canonical events / descriptors**: use `created_at` as the signing time; accept `retired` keys within their validity window; accept `revoked` keys only for signatures with signing time ≤ `revoked_at` (verifiers SHOULD flag these as valid-but-warned).

## 2. Server-to-Server Request Authentication

All requests to `/federation/v1/*` MUST be authenticated with a detached Ed25519 signature over the request.

### 2.1 Required Headers

| Header | Value |
|---|---|
| `Linoa-Server` | Server name of the calling server (e.g., `server-b.example`). |
| `Linoa-Key-Id` | Key ID used to sign the request (e.g., `key_...`). |
| `Linoa-Timestamp` | RFC 3339 UTC timestamp of signing (e.g., `2026-12-17T12:00:00Z`). |
| `Linoa-Signature` | Base64url (no padding) Ed25519 signature over the signing string (§2.2). |
| `Linoa-Version` | Protocol version used by the caller (e.g., `0.2`). SHOULD be sent; hosts reject unsupported versions with `400 version_unsupported`. |

### 2.2 Signing String

The signing string is the UTF-8 encoding of the following lines joined by a single LF (`\n`), with no trailing newline:

```
linoa-s2s-v1
<METHOD>
<PATH_AND_QUERY>
<LINOA_SERVER>
<LINOA_KEY_ID>
<LINOA_TIMESTAMP>
<BODY_SHA256>
```

- `linoa-s2s-v1` is a fixed version marker.
- `<METHOD>` is the uppercase HTTP method.
- `<PATH_AND_QUERY>` is the request path beginning with `/`, exactly as sent on the wire, including the query string if present. Percent-encoding is preserved as sent. No scheme or host is included.
- `<LINOA_SERVER>`, `<LINOA_KEY_ID>`, `<LINOA_TIMESTAMP>` are the header values.
- `<BODY_SHA256>` is the lowercase hex SHA-256 digest of the exact request body bytes, or `-` when the body is empty.

Sign with Ed25519; encode the signature as base64url without padding.

### 2.3 Example

```
POST /federation/v1/communities/com_01JCKZ8Q4M2X9R7T3V5W6Y8B3E/join HTTP/1.1
Host: server-a.example
Linoa-Server: server-b.example
Linoa-Key-Id: key_01JCKZ8Q4M2X9R7T3V5W6Y8BDT
Linoa-Timestamp: 2026-12-17T12:00:00Z
Linoa-Version: 0.2
Content-Type: application/json

{"request_id":"req_01JCKZ8Q4M2X9R7T3V5W6Y8BBP","user":{...},"invite_code":null,"message":null}
```

Signing string:

```
linoa-s2s-v1
POST
/federation/v1/communities/com_01JCKZ8Q4M2X9R7T3V5W6Y8B3E/join
server-b.example
key_01JCKZ8Q4M2X9R7T3V5W6Y8BDT
2026-12-17T12:00:00Z
<bodysha256hex>
```

### 2.4 Receiver Verification

A receiving server MUST:

1. Require TLS (valid certificate for its own server name; except loopback development).
2. Parse the `Linoa-*` headers; if any required header is missing or malformed → `401 unauthorized`. If `Linoa-Version` is present and unsupported → `400 version_unsupported`.
3. Parse `Linoa-Timestamp`. Reject if it is more than **300 seconds** away from the receiver's clock (past or future) → `401 unauthorized`.
4. Resolve and verify the calling server's descriptor (cached, or fetched with key-history continuity checks if the `key_id` is unknown). Reject unknown, revoked, or out-of-validity keys at the timestamp → `401 unauthorized`.
5. Recompute the signing string from the actual request and verify the signature → `401 unauthorized` on mismatch.
6. Reject bodies larger than the endpoint's limit or the server's configured maximum before processing.
7. Enforce replay protection: receivers SHOULD cache recently seen `Linoa-Signature` values (or a hash of them) for at least 300 seconds and reject exact repeats → `401 unauthorized`.

If the calling server is on the receiver's server blocklist, the receiver MUST reject the request with `403 server_blocked` after signature verification (or without it, at the receiver's discretion, but never process the payload).

### 2.5 Response Authentication

Responses rely on TLS channel authentication; they are not signed. Independently verifiable data (canonical events, descriptors, envelopes) carries its own signatures or is authenticated by transport plus the endpoint's role. Implementations MUST NOT accept canonical events from a federation response without verifying the authority and origin signatures.

### 2.6 Transport Rules

- Federation requests MUST use HTTPS with certificate validation. Redirects MUST NOT be followed for signed requests (except the documented `301 moved` JSON response handling for migrated communities, which is a response body, not a redirect follow).
- Request timeouts SHOULD be bounded (e.g., 10 seconds connect/read) and responses size-capped.
- Federation endpoints MUST NOT be reachable with unsigned requests except `/.well-known/*` (WebFinger and server descriptor) and the public directory endpoint ([01-identifiers-and-discovery.md](01-identifiers-and-discovery.md) §9).

## 3. Client Authentication

Clients authenticate only to their **home server** using the Client API (`/api/v1`).

### 3.1 Accounts and Passwords

- A user account is identified by `localpart@home_server`. The localpart is unique within the server and permanently retired after account deletion.
- Registration policy (`open`, `invite`, `closed`) is stored in server settings, advertised in the descriptor `registration` section, and editable by the server administrator ([05-client-api.md](05-client-api.md) §2.11). Server launch flags only seed first-boot defaults.
  - `open`: anyone may register.
  - `invite`: registration requires a valid **server registration invite** (`invite_code` in `POST /auth/register`) created by a server administrator. Invites may have a use limit, an expiry, and an optional note; they can be revoked at any time. Missing codes yield `403 invite_required`; invalid, revoked, expired, or exhausted codes yield `403 invite_invalid`.
  - `closed`: new registrations are rejected with `403 registration_disabled` (even if an invite code is supplied).
  - Server invite redemption is atomic with account creation (the invite use is consumed only when the account is actually created). The bootstrap first account is always allowed regardless of policy.
  - Servers MAY additionally require email verification or a CAPTCHA/proof-of-work challenge; other registration failures use `400 invalid_request` with details. The reference implementation supports optional **proof-of-work registration protection** (`pow_enabled` server setting, advertised in the descriptor as `registration.proof_of_work_required: true` with `proof_of_work_difficulty`, default 18 leading zero bits): clients call `POST /api/v1/auth/pow/challenge` for `{challenge_id, challenge, difficulty, expires_at}`, find a `nonce` such that `SHA-256(challenge + ":" + nonce)` has at least `difficulty` leading zero bits, then send `pow: {challenge_id, nonce}` in `POST /auth/register`. Challenges are single-use and expire after 10 minutes; missing proof yields `400 pow_required`, invalid or expired proof yields `400 pow_invalid`. The bootstrap first account is exempt.
  - The reference implementation also supports optional **email verification** (`email_verification_required` server setting, advertised in the descriptor; only enableable when SMTP is configured). Registration includes an `email` address; the server creates an unverified account and emails a 6-digit code valid for 15 minutes (max 5 attempts), returning `{verification_required: true, handle, email}` instead of tokens. `POST /api/v1/auth/verify-email` consumes `{handle, code, device_name?}`, marks the address verified, creates a device, and returns tokens; `POST /api/v1/auth/verify-email/resend` re-sends a fresh code subject to a cooldown. Logging in before verification yields `403 email_not_verified`. SMTP is configured by the operator via `LINOA_SMTP_ADDR`, `LINOA_SMTP_FROM`, optional `LINOA_SMTP_USERNAME`/`LINOA_SMTP_PASSWORD`, and `LINOA_SMTP_TLS=1` for implicit TLS.
- **Bootstrap administrator**: on a fresh server with zero accounts, the first successful registration is always allowed (even if the initial policy is `invite` or `closed`) and that account becomes the **server administrator** (`is_server_admin: true`). At most one account is designated server administrator in v0.2; this role is distinct from community ownership. On an existing database with users and no administrator, the earliest account is treated as administrator for backward compatibility.
- Password length: 6–256 characters. Servers MUST store passwords with **Argon2id** (or an equivalent memory-hard password hash) using a unique per-password salt; they MUST NOT store or log plaintext passwords.
- Failed login attempts MUST be rate-limited per account and per source address (`429 rate_limited`).

### 3.2 Devices and Sessions

- Each login (or client registration) creates a **device** (`dev_<ULID>`) and a **session** (`ses_<ULID>`), or reuses an existing device if `device_id` is supplied and verified.
- A device has a client-provided name (e.g., `"Linoa Desktop on Windows"`) and is the anchor for E2EE device keys ([08-e2ee.md](08-e2ee.md)).
- Multiple sessions may belong to one device (e.g., reconnect after token refresh does not create a new device).
- Revoking a device revokes all of its sessions and invalidates its published E2EE device keys and certificates.

### 3.3 Tokens

| Token | Lifetime (default) | Use |
|---|---|---|
| `access_token` | 15 minutes | `Authorization: Bearer <access_token>` on Client API requests; `identify` on the Gateway. |
| `refresh_token` | 30 days | Exchanged at `POST /api/v1/auth/refresh` for a new token pair. |

- Tokens MUST be opaque, cryptographically random values with at least 256 bits of entropy (e.g., base64url of 32 random bytes). Servers MUST store only a cryptographic hash (e.g., SHA-256) of each token.
- **Refresh token rotation**: each successful refresh issues a new access token and a new refresh token and invalidates the presented one. If a previously rotated refresh token is presented again, the server MUST treat it as token theft: revoke the entire session family and require re-authentication.
- Tokens MUST be transmitted only over TLS (or loopback) and MUST NOT appear in URLs or logs.

### 3.4 Login and MFA Flow

`POST /api/v1/auth/login` either succeeds immediately (returns tokens, device, user) or, when the account has TOTP MFA enabled, returns a short-lived challenge:

```json
{ "mfa_required": true, "mfa_token": "<opaque, 5 min>" }
```

The client then calls `POST /api/v1/auth/mfa/verify` with `{ "mfa_token", "code" }`, where `code` is a 6-digit TOTP code or a one-time recovery code. On success the server returns the same token payload as a normal login. The MFA challenge token is single-use and rate-limited; failures yield `401 unauthorized`.

### 3.5 Account Security Endpoints (Summary)

Full request/response shapes are in [05-client-api.md](05-client-api.md) §2.

| Endpoint | Auth | Purpose |
|---|---|---|
| `POST /api/v1/auth/register` | none | Create a local account; returns tokens, device, and user. |
| `POST /api/v1/auth/login` | none | Password login; returns tokens or an MFA challenge. |
| `POST /api/v1/auth/mfa/verify` | none | Complete an MFA challenge with TOTP or a recovery code. |
| `POST /api/v1/auth/refresh` | refresh token | Rotate access + refresh tokens. |
| `POST /api/v1/auth/logout` | access token | Revoke the current session. |
| `POST /api/v1/auth/password/change` | access token | Change password; revoke other sessions. |
| `POST /api/v1/auth/recovery-codes` | access token | Rotate and return one-time recovery codes (10). |
| `POST /api/v1/auth/recover` | none | Reset password using a recovery code; revokes all sessions. |
| `POST /api/v1/auth/mfa/totp/setup` | access token | Begin TOTP enrollment (returns secret + otpauth URI; not yet enabled). |
| `POST /api/v1/auth/mfa/totp/enable` | access token | Confirm a TOTP code and enable MFA; returns recovery codes. |
| `POST /api/v1/auth/mfa/totp/disable` | access token | Disable MFA (requires password). |

- **Recovery codes**: ten single-use codes generated on TOTP enable and on rotation; stored hashed at rest; each code works once for `mfa/verify` or `auth/recover`, then is consumed.
- **Operator-assisted recovery**: server operators MUST be able to disable MFA or reset a password for locked-out local accounts through out-of-band server administration tooling (not a federation or client API). Document this in server admin docs.
- **Email (optional)**: an account MAY have a private `email` with `email_verified`. Email verification and email-based password reset are deployment-specific extensions outside the core protocol; they MUST NOT be required for federation and are never shared with other servers.
- **E2EE expectation**: resetting a password or recovering an account restores access to the account and sessions, **not** to encrypted conversation history. Without any device holding the keys, E2EE history is unrecoverable; clients MUST state this clearly in recovery UX ([08-e2ee.md](08-e2ee.md) §9).

### 3.6 Server Administration

Server-level administration is separate from community ownership. `GET /api/v1/users/@me` reports `is_server_admin`. Only server administrators may read or change server settings (`GET /api/v1/server/setup`, `POST /api/v1/server/setup`, `PATCH /api/v1/server/settings`; [05-client-api.md](05-client-api.md) §2.11).

On first boot, after the bootstrap administrator registers, the server descriptor advertises `setup_required: true`. Conforming clients SHOULD present a first-run setup screen to the server administrator (server name, description, registration policy, directory enablement) and mark it complete via `POST /api/v1/server/setup`. Server descriptor fields derived from settings are re-signed dynamically whenever settings change.

### 3.7 Web Client Notes

- Web clients SHOULD use the `Authorization` header rather than cookies, which avoids CSRF concerns.
- Server CORS configuration is implementation-defined; self-hosted deployments SHOULD default to allowing configured client origins only.
- Token storage in the browser is the client's responsibility (in-memory preferred; secure persistent storage where available).

## 4. Federation Authorization Rules

Request signatures authenticate *which server* is calling; each endpoint additionally authorizes *what* that server may do.

| Operation | Required caller |
|---|---|
| `POST /federation/v1/communities/{id}/join` | Home server of the joining `user.handle` (`Linoa-Server` == server part of handle). |
| `GET /federation/v1/communities/{id}/join-requests/{request_id}` | Home server that created the request. |
| `POST /federation/v1/communities/{id}/leave` | Home server of the leaving `user.handle`. |
| `POST /federation/v1/communities/{id}/events` | Home server of `actor` (for submitted candidate events); `origin_server` == `Linoa-Server`. |
| `GET /federation/v1/communities/{id}/events` | The host itself, or a participant server (≥ 1 local member). Returns a per-caller stream with visibility stubs. |
| `GET /federation/v1/communities/{id}/channels/{channel_id}/events` | Participant server whose local members include at least one member who can view that channel (channel audience). |
| `GET /federation/v1/communities/{id}` | Any authenticated server (descriptor; non-members receive a filtered view). |
| `GET /federation/v1/communities/by-handle/{localpart}` | Any authenticated server (served only by the current host). |
| `GET /federation/v1/invites/{code}` | Any authenticated server (rate-limited; invite code is the secret). |
| `POST /federation/v1/inbox` | Any authenticated server; receiver validates event authority signatures and notifications. |
| `GET /federation/v1/users/{localpart}` and `/avatar` | Any authenticated server. |
| `POST /federation/v1/communities/{id}/attachments` and content PUT | Home server of the uploading actor / participant server uploading a community icon. |
| `GET /federation/v1/communities/{id}/attachments/{attachment_id}` | Participant server in the audience of a channel containing a live message referencing the attachment (or the uploader while unreferenced). |
| `POST /federation/v1/users/{localpart}/e2ee/key-packages/claim` | Any authenticated server (rate-limited; idempotent via `claim_id`). |
| `POST /federation/v1/e2ee/envelopes` | Home server of `envelope.sender`; target server MUST be the envelope's `sequencer`. |
| `POST /federation/v1/e2ee/deliver` | The envelope's `sequencer` server only. |
| `GET /federation/v1/users/{localpart}/e2ee` | Any authenticated server (device list and counts only; does not consume KeyPackages). |

Violations yield `403 forbidden` (or `403 not_member` where specified). A home server MUST NOT submit events for a user whose handle does not belong to it; hosts MUST reject such submissions. Hosts MUST also reject submissions whose `origin_signature` does not verify.

## 5. Reserved Authentication Extensions

v0.2 defines local password accounts, recovery codes, and optional TOTP MFA. Future versions may add OAuth 2.0 / OpenID Connect, passkeys/WebAuthn, SSO for self-hosted deployments, and account migration between home servers anchored by identity keys. Implementations MUST NOT assume local passwords are the only login method.
