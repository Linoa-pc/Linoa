# 01 — Identifiers and Discovery

This document defines how Linoa names servers, users, communities, and objects, and how participants discover each other.

## 1. Server Names

A **server name** is the authority component of a server:

```
server-a.example
localhost:8081            (development only)
```

- Lowercase ASCII hostname (IDNA A-label form for internationalized domains), optionally followed by `:` and a port (1–65535).
- The canonical base URL is `https://<server>` for the default HTTPS port, or `https://<server>` including the explicit port when non-default.
- `http://` and `ws://` are permitted only for `localhost`, `127.0.0.1`, and `[::1]` in development builds.
- Two server names are equal only if their normalized forms are identical. Senders MUST normalize before comparison (lowercase, strip a trailing dot, strip default port `443`).

Server names are self-authenticating through TLS: connecting to `https://<server>` MUST present a valid certificate for `<server>`. Long-term server identity is anchored by its key history (§6).

**Permanence (immutable identity).** A server name is the server's permanent identity, just like a domain in ActivityPub/host-meta systems: handles (`alice@<server>`), event origins, origin signatures, descriptor verification, key continuity, invite links, and federation peers all commit to it. Implementations:

- MUST persist the configured server name in durable storage on first boot (the reference server keeps `server-identity.json` in its data directory) and MUST use that persisted value even if the startup configuration omits it.
- MUST refuse to start if a later configuration supplies a different server name (including a different case-normalized host or port) for the same data directory, with an operator-facing error explaining that the identity cannot be changed.
- MAY allow the public server name to be a domain whose origin is served locally or via a tunnel/reverse proxy (e.g. `linoa-server -server example.com -listen 127.0.0.1:8080` behind a TLS-terminating tunnel); endpoint URLs in the descriptor are derived from the server name (`https://<server>`, `wss://<server>`), not from the local listen address.
- MUST NOT provide an API or admin setting to rename the server. Changing the public name requires a new server identity/new data directory (and, for existing users and communities, is a migration that is out of scope for v0.2).

## 2. Handles

A **handle** is a globally scoped human-readable identifier:

```
localpart@server
```

| Kind | Display form | Wire / canonical form | Example |
|---|---|---|---|
| User | `@localpart@server` | `localpart@server` | `@alice@server-a.example` |
| Community | `!localpart@server` | `localpart@server` (resolved in community context) | `!gaming@server-a.example` |

### 2.1 Localpart Rules

- Length: 1–32 characters.
- Allowed characters: `a`–`z`, `0`–`9`, `.`, `_`, `-`.
- MUST start with `a`–`z` or `0`–`9`.
- Normalization: lowercase and Unicode NFC before validation.
- User and community localparts occupy **separate namespaces**; a user `alice@server` and a community `alice@server` may coexist.
- Reserved localparts (case-insensitive) MUST NOT be registered for users:
  `me`, `system`, `everyone`, `here`, `linoa`, `admin`, `administrator`, `api`, `federation`, `gateway`, `well-known`, `communities`, `channels`, `users`.
  `system@<host>` is reserved as the actor for host-policy events (e.g., host-operator erasure).
- Reserved community localparts: `me`, `system`, `everyone`, `linoa`, `api`, `federation`, `gateway`, `well-known`.
- A handle that has been deleted (account deletion) is permanently retired and MUST NOT be reassigned to a new account.

### 2.2 Handle Comparison

Handles are compared as the tuple `(localpart, normalized server name)`. Servers MUST NOT resolve a handle to an object owned by a different server.

## 3. Object Identifiers

All objects use a prefixed **ULID** (Universally Unique Lexicographically Sortable Identifier, 128-bit: 48-bit millisecond timestamp + 80-bit randomness, Crockford Base32, 26 characters; alphabet `0123456789ABCDEFGHJKMNPQRSTVWXYZ`).

```
<prefix>_<26-character ULID>
```

| Object | Prefix | Minted by | Example |
|---|---|---|---|
| User | `usr_` | Home server | `usr_01JCKZ8Q4M2X9R7T3V5W6Y8B2D` |
| Community | `com_` | Host server (at creation) | `com_01JCKZ8Q4M2X9R7T3V5W6Y8B3E` |
| Channel | `chn_` | Host server | `chn_01JCKZ8Q4M2X9R7T3V5W6Y8B4F` |
| Role | `rol_` | Host server | `rol_01JCKZ8Q4M2X9R7T3V5W6Y8B5G` |
| Event / message | `evt_` | Host server | `evt_01JCKZ8Q4M2X9R7T3V5W6Y8B6H` |
| Attachment | `att_` | Uploading server | `att_01JCKZ8Q4M2X9R7T3V5W6Y8B7J` |
| Invite | `inv_` | Host server | `inv_01JCKZ8Q4M2X9R7T3V5W6Y8B8K` |
| Device | `dev_` | Home server | `dev_01JCKZ8Q4M2X9R7T3V5W6Y8B9M` |
| Session | `ses_` | Home server | `ses_01JCKZ8Q4M2X9R7T3V5W6Y8BAN` |
| Join request | `req_` | Participant server (proposed) | `req_01JCKZ8Q4M2X9R7T3V5W6Y8BBP` |
| Delivery | `dlv_` | Host server | `dlv_01JCKZ8Q4M2X9R7T3V5W6Y8BCQ` |
| Server key | `key_` | Server | `key_01JCKZ8Q4M2X9R7T3V5W6Y8BDR` |
| Origin epoch | `ep_` | Origin server | `ep_01JCKZ8Q4M2X9R7T3V5W6Y8BEV` |
| Device key | `dkey_` | Home server | `dkey_01JCKZ8Q4M2X9R7T3V5W6Y8BES` |
| User identity key | `ikey_` | Client (registered on home server) | `ikey_01JCKZ8Q4M2X9R7T3V5W6Y8BFV` |
| KeyPackage claim | `clm_` | Claiming server | `clm_01JCKZ8Q4M2X9R7T3V5W6Y8BGX` |
| Encrypted conversation | `dm_` | Client | `dm_01JCKZ8Q4M2X9R7T3V5W6Y8BFT` |
| E2EE envelope | `env_` | Sender's home server | `env_01JCKZ8Q4M2X9R7T3V5W6Y8BGV` |
| Push subscription | `psh_` | Home server | `psh_01JCKZ8Q4M2X9R7T3V5W6Y8BHW` |
| Notification | `ntf_` | Host server | `ntf_01JCKZ8Q4M2X9R7T3V5W6Y8BXX` |

### 3.1 Global Uniqueness and Ownership

- IDs are globally unique and **opaque**. Implementations MUST NOT parse the timestamp out of a ULID for protocol logic.
- A **user ID** is valid only in combination with its home server; the handle (`localpart@server`) is the self-describing form and is used in all protocol objects. The `usr_` ID is stable and, together with the optional identity key, is the anchor for a future account-migration protocol.
- A **community ID** is stable for the lifetime of the community, including across host migration ([04-federation-api.md](04-federation-api.md) §12). The community handle contains the current host server.
- A **message's ID is the `event_id` of its `message.created` event.** Edits and deletes reference it via `target_event_id`.
- **Event ID** values are globally unique regardless of which server minted them.

## 4. Endpoints

Every server hosts the following endpoint groups:

| Endpoint | Base URL | Used by |
|---|---|---|
| Client API | `https://<server>/api/v1` | Clients (authenticated by session token, unless noted) |
| Gateway | `wss://<server>/gateway/v1` | Clients (authenticated by session token) |
| Federation API | `https://<server>/federation/v1` | Other servers (authenticated by request signature) |

The URLs are published in the server descriptor (§6) and clients/peers MUST use the values from the descriptor rather than hard-coding paths.

## 5. WebFinger Discovery

Linoa uses **WebFinger (RFC 7033)** at `https://<server>/.well-known/webfinger` as the primary lookup from a handle to a federation endpoint.

### 5.1 Users

```
GET https://server-a.example/.well-known/webfinger?resource=acct:alice@server-a.example
```

Response (`application/jrd+json`):

```json
{
  "subject": "acct:alice@server-a.example",
  "links": [
    {
      "rel": "urn:linoa:rel:actor",
      "type": "application/json",
      "href": "https://server-a.example/federation/v1/users/alice"
    }
  ]
}
```

- The `resource` value MUST be the exact canonical `acct:` handle. Servers MUST return `404` for unknown users and MUST NOT leak whether a remote user exists beyond this.
- Resolving the `href` requires a signed federation request (see [03-authentication.md](03-authentication.md)). The WebFinger response itself is public and unsigned.

### 5.2 Communities

Because communities and users share the localpart namespace, communities use a distinct URN resource:

```
GET https://server-a.example/.well-known/webfinger?resource=urn:linoa:community:gaming@server-a.example
```

Response:

```json
{
  "subject": "urn:linoa:community:gaming@server-a.example",
  "links": [
    {
      "rel": "urn:linoa:rel:community",
      "type": "application/json",
      "href": "https://server-a.example/federation/v1/communities/by-handle/gaming"
    }
  ]
}
```

Servers MUST also support direct resolution without WebFinger:

```
GET https://<host>/federation/v1/communities/by-handle/{localpart}
```

which returns the community descriptor (§7.4). Clients MAY skip WebFinger for communities because the handle already identifies the host server.

If a community has migrated to another host, the old host SHOULD respond with HTTP `301` and a JSON body carrying `error.code = "moved"` and `moved_to` (`{community_id, handle, host}`) — see [04-federation-api.md](04-federation-api.md) §12.

## 6. Server Descriptor

Every server MUST publish a **server descriptor** at:

```
GET https://<server>/.well-known/linoa
```

Response (`application/json`):

```json
{
  "server": "server-a.example",
  "display_name": "Server A",
  "description": "Community host for the Gaming community",
  "software": {
    "name": "linoa-server",
    "version": "0.3.0",
    "repository": "https://github.com/studio-nosa/linoa"
  },
  "protocol": {
    "name": "linoa",
    "versions": ["0.2"],
    "features": ["federation.host", "federation.participant", "e2ee.mls", "attachments", "push.wakeup", "discovery.directory"]
  },
  "endpoints": {
    "api": "https://server-a.example/api/v1",
    "federation": "https://server-a.example/federation/v1",
    "gateway": "wss://server-a.example/gateway/v1"
  },
  "registration": {
    "mode": "invite",
    "email_verification_required": false,
    "captcha_required": false
  },
  "e2ee": {
    "protocol": "mls",
    "cipher_suites": ["MLS_128_DHKEMX25519_AES128GCM_SHA256_Ed25519"]
  },
  "keys": [
    {
      "key_id": "key_01JCKZ8Q4M2X9R7T3V5W6Y8BDR",
      "alg": "ed25519",
      "public_key": "C-UBJ-d0hlBOoq9KPgm0N777uvBaWCL_u9olSMcAjs8",
      "status": "active",
      "created_at": "2026-12-17T00:00:00.000Z",
      "valid_from": "2026-12-17T00:00:00.000Z",
      "valid_until": null,
      "revoked_at": null,
      "rotation_proof": null
    }
  ],
  "limits": {
    "max_event_bytes": 65536,
    "max_message_chars": 8000,
    "max_attachments_per_message": 10,
    "max_attachment_bytes": 26214400,
    "events_page_max": 500,
    "gateway_replay_max": 1000
  },
  "signature": {
    "key_id": "key_01JCKZ8Q4M2X9R7T3V5W6Y8BDR",
    "alg": "ed25519",
    "value": "<base64url-ed25519-signature>"
  }
}
```

### 6.1 Field Definitions

| Field | Description |
|---|---|
| `server` | MUST equal the server name the descriptor was fetched for. |
| `protocol.name` | MUST be `"linoa"`. |
| `protocol.versions` | Protocol versions supported, newest first. See [09-versioning-and-extensions.md](09-versioning-and-extensions.md). |
| `protocol.features` | Feature flags supported. |
| `endpoints` | Absolute base URLs. |
| `registration` | Optional. Advertises account registration requirements (`mode`: `"open"` \| `"invite"` \| `"closed"`; optional `email_verification_required`, `captcha_required` booleans). Clients use it to show accurate signup UX. Reflects the current server settings managed by the server administrator. |
| `setup_required` | Optional boolean. `true` while the first-run server setup has not been completed by the server administrator. Omitted (or `false`) after setup is completed. |
| `e2ee` | Present when the server supports private conversations (feature `e2ee.mls`). `protocol` MUST be `"mls"`; `cipher_suites` lists supported RFC 9420 cipher suite names. E2EE clients MUST select a suite both endpoints support; if none intersects, private conversations are unavailable with that server. |
| `keys` | Full **key history** of the server. MUST include every key ever used, including retired and revoked keys (see §6.4–6.6). |
| `limits` | Advertised limits. Peers MUST respect them; actual enforcement is by the server. |
| `signature` | Detached Ed25519 signature over the descriptor with the `signature` member removed (see [03-authentication.md](03-authentication.md) §1.1). |

### 6.2 Serving and Caching

- The descriptor MUST be served over HTTPS with a valid certificate for `<server>`.
- Servers SHOULD send `Cache-Control: max-age=300` or similar. Peers MUST NOT cache descriptors longer than 24 hours without revalidation, and MUST refetch when they encounter an unknown `key_id`.
- Clients cache descriptors per server for at most 1 hour.

### 6.3 Key Record Fields

Each entry in `keys` has:

| Field | Description |
|---|---|
| `key_id` | `key_<ULID>`, unique within the server. |
| `alg` | MUST be `"ed25519"`. |
| `public_key` | Raw 32-byte Ed25519 public key, base64url without padding. |
| `status` | `"active"` (current signing key), `"retired"` (normally rotated out, still valid for historical signatures), or `"revoked"` (compromised/lost). |
| `created_at` | When the key pair was created. |
| `valid_from` | Start of the key's validity window. |
| `valid_until` | End of validity (`null` while active; set when retired/revoked). |
| `revoked_at` | Non-null only when `status = "revoked"`: the effective compromise/revocation time. |
| `rotation_proof` | `null` for a root (initial or recovery) key; otherwise a proof signed by the previously active key that authorized this key (§6.5). |

### 6.4 Key History and Validity Semantics

- **Retention:** a server MUST retain all historical keys (retired and revoked) in its descriptor for the lifetime of its identity. Removing old public keys is forbidden, because peers and future replicas must be able to verify historical events and signatures. Descriptors MAY grow; implementations SHOULD keep entries compact.
- **`active`:** used for new signatures. Normally exactly one active key.
- **`retired`:** not used for new signatures. Signatures made while the key was within `[valid_from, valid_until]` remain valid permanently (historical events and cached requests).
- **`revoked`:** the key is compromised or lost. New requests signed with it MUST be rejected. Historical events signed with it are accepted only if their signing time (`created_at`) is **at or before** `revoked_at`; events/requests with signing time after `revoked_at` MUST be rejected. Verifiers SHOULD treat pre-revocation signatures by a revoked key as valid-but-warned. Operators SHOULD set `revoked_at` to the actual compromise time when known (otherwise the time of revocation).
- **Signature time checks:** for events, compare the event's `created_at` against the key's validity window (with ±300 s clock skew allowance). For request signatures, use `Linoa-Timestamp`.

### 6.5 Rotation Proofs and Continuity Across Offline Gaps

Adding a key requires a `rotation_proof` whenever the server already has a trusted key history:

```json
{
  "previous_key_id": "key_01JCKZ8Q4M2X9R7T3V5W6Y8BDR",
  "alg": "ed25519",
  "value": "<signature by previous_key_id>"
}
```

The proof signature input is the JCS canonicalization of:

```json
{
  "kind": "linoa.key_transition.v1",
  "old_key_id": "key_01...",
  "new_key_id": "key_02...",
  "new_public_key": "<base64url>",
  "created_at": "2026-12-17T00:00:00.000Z",
  "valid_from": "2026-12-17T00:00:00.000Z"
}
```

signed by the old key (`previous_key_id`).

**Why proofs:** a peer that was offline for longer than a rotation overlap may first see a descriptor signed by a newer key. Continuity is checked by following the `rotation_proof` chain back to a key the peer already trusts, regardless of how many rotations happened while it was offline:

1. Verify the descriptor `signature` using the key named by `signature.key_id` (status MUST be `active` or `retired`, never `revoked`).
2. Starting from the signing key, verify each `rotation_proof` against its `previous_key_id`'s public key in the descriptor and walk to the previous key until reaching a key with `rotation_proof: null`.
3. If any key in the visited chain matches (same `key_id` **and** `public_key`) a key in the peer's locally trusted key set for this server → the descriptor is trusted (normal rotation, even if intermediate descriptors were never seen).
4. If the peer has never contacted this server before → TOFU: trust the descriptor signing key and its verified chain (first contact over TLS).
5. If the peer has a trust record but the chain does not intersect it → reject until manual re-trust (§6.7).
6. A key with `status: "revoked"` in the chain cannot be used to establish trust in new successor keys automatically; if the successor was already in the peer's trusted set before the revocation, it remains trusted. Otherwise manual re-trust is required.

### 6.6 Rotation Overlap

When rotating keys:

1. Generate the new key pair; publish a descriptor where the new key is `active` and the old key is `retired`, with the new key's `rotation_proof` signed by the old key, and the descriptor signed by the new key (or old key — either is acceptable if listed and not revoked).
2. The old key's `valid_until` MUST be **at least 24 hours after the new key's `valid_from`**, so requests signed by the old key in flight during the transition remain valid (servers MUST accept both keys while the old key is within its validity window and not revoked).
3. After the overlap, the old key stays in the key history with `status: "retired"` and its original validity window. It is never deleted.

Because continuity is anchored by `rotation_proof` chains, rotation does not fail merely because a peer missed the overlap window.

### 6.7 Recovery From Lost or Compromised Keys

Operators can lose a private key (disk failure, lost backup) or suspect compromise. Recovery is manual and explicit:

- **Lost key (no compromise):** generate a new root key pair and publish a descriptor with the new key `active`, `rotation_proof: null`, and the old key kept in history (`retired` or `revoked` at the loss time). Automatic continuity fails (the chain root is unknown to peers), so **each peer operator explicitly re-trusts the new key fingerprint** out-of-band (e.g., via an admin CLI flag or config pin after verifying the fingerprint through the server's website/operator contact).
- **Compromised key:** mark the old key `status: "revoked"` with `revoked_at`; publish a new root key (`rotation_proof: null`). Do not rely on a rotation proof signed by the compromised key for automatic trust. Peers that already trusted a pre-published successor key continue to trust it; all other peers must manually re-trust the new fingerprint.
- Peers MUST NOT silently auto-trust a new root key after a continuity failure — manual action is required and should be logged. The method of comparison (fingerprint display, admin CLI) is implementation-defined; the fingerprint of a key is the base64url `public_key` (or its SHA-256 hex).
- After recovery, historical signatures by retired keys remain verifiable; signatures by revoked keys follow §6.4.

## 7. Federation Lookup Endpoints

All endpoints in this section require a signed federation request (see [03-authentication.md](03-authentication.md)).

### 7.1 `GET /federation/v1/users/{localpart}` — Actor Profile

Returns the public profile of a user on its home server:

```json
{
  "user_id": "usr_01JCKZ8Q4M2X9R7T3V5W6Y8B2D",
  "handle": "alice@server-a.example",
  "display_name": "Alice",
  "avatar": null,
  "bio": "",
  "identity_key": null,
  "created_at": "2026-12-17T00:00:00.000Z"
}
```

- `avatar`: either `null` or a **MediaRef** `{ "attachment_id", "content_type", "size_bytes", "sha256" }` hosted on the home server. Clients fetch the bytes via `GET /api/v1/users/{handle}/avatar` on their own home server (which proxies `GET /federation/v1/users/{localpart}/avatar`). No external avatar URLs are used (avoids SSRF and tracking).
- `identity_key`: either `null` or the user's registered master identity key `{ "key_id": "ikey_...", "alg": "ed25519", "public_key": "<base64url>" }` ([08-e2ee.md](08-e2ee.md) §4).
- Unknown users return `404`.
- Peers cache profiles for at most 1 hour and refresh on expiry. Profile changes are additionally propagated as `member.profile_updated` events inside communities the user belongs to ([02-events.md](02-events.md) §4.3).

### 7.2 `GET /federation/v1/users/{localpart}/avatar`

Returns the user's avatar image bytes (`Content-Type` from the MediaRef; size ≤ 2 MiB; `image/png`, `image/jpeg`, or `image/webp`). Requires a signed federation request. `404` if no avatar. Response headers MUST include `X-Content-Type-Options: nosniff` and `Content-Disposition: attachment`; see [10-security-considerations.md](10-security-considerations.md) §4.2.

### 7.3 Community Resolution

- Host server: `GET /federation/v1/communities/by-handle/{localpart}` returns the community descriptor (§7.4). Only the host server of a community serves this endpoint. After a host migration the old host returns the `moved` response (§5.2).
- Any peer that cached the community ID: `GET /federation/v1/communities/{community_id}` on the authority host returns the descriptor.
- Invite resolution: `GET /federation/v1/invites/{code}` on the host returns the invite's community preview (see §8).

### 7.4 Community Descriptor

```json
{
  "community_id": "com_01JCKZ8Q4M2X9R7T3V5W6Y8B3E",
  "handle": "gaming@server-a.example",
  "name": "Gaming",
  "description": "A federated gaming community",
  "icon": null,
  "visibility": "public",
  "join_policy": "open",
  "owner": "alice@server-a.example",
  "authority": {
    "mode": "host",
    "host": "server-a.example",
    "replicas": []
  },
  "latest_seq": 128,
  "history_floor_seq": 0,
  "member_count": 3,
  "everyone_role_id": "rol_01JCKZ8Q4M2X9R7T3V5W6Y8B5G",
  "channels": [],
  "roles": [],
  "migrated_from": null,
  "created_at": "2026-12-17T00:00:00.000Z"
}
```

- `authority.mode` MUST be `"host"` in v0.2. `authority.host` MUST equal the server serving the descriptor.
- `latest_seq` is the highest assigned sequence number, or `0` if the community has no events yet.
- `history_floor_seq` is the lowest `seq` still retrievable from the host (`0` means full history is available). All members can read all available history of channels they can view; there is no per-member history cut-off ([02-events.md](02-events.md) §9).
- `icon`: `null` or a MediaRef hosted on the host server (uploaded via the community attachment pipeline, image types as for avatars, ≤ 2 MiB). Fetched via `GET /api/v1/communities/{id}/icon` (home proxy) / `GET /federation/v1/communities/{id}/icon` (signed). No external icon URLs.
- `migrated_from`: `null` or the previous host server name after a host migration.
- Non-members requesting the descriptor receive `channels` filtered to channels visible to non-members (public channels only) and MUST NOT receive member lists or restricted channel details. Participant servers receive full channel and role definitions. Clients additionally hide restricted channels from users lacking view access ([02-events.md](02-events.md) §5.1).
- `visibility`: `"public"` (may be listed by directory endpoints/services) or `"unlisted"` (not listed; joinable via handle/invite).
- `join_policy`: `"open"`, `"invite"`, or `"approval"`.
- Unknown fields MUST be ignored.

## 8. Invite Links

Invites are created on the host server ([05-client-api.md](05-client-api.md) §4.8). Canonical link forms:

- **Web link:** `https://{host}/invite/{code}`
- **App URI:** `linoa://invite?host={server}&code={code}` (query parameters percent-encoded)

Clients MUST treat the host and code as the authoritative pair, ignore any other URL parameters, and confirm with the user before joining. A server MAY serve an HTML interstitial at the web link. To resolve an invite, a client asks its home server `POST /api/v1/invites/resolve` with `{host, code}`; the home server calls the host's `GET /federation/v1/invites/{code}` (signed) and returns the community preview and validity. Invite codes are secrets: at least 128 bits of entropy, never logged.

## 9. Public Discovery (Server-Local Directory)

There is no mandatory central directory. Instead, each server MAY expose its own public listing of `visibility: "public"` communities hosted on it:

```
GET https://<server>/api/v1/discover/communities?q={query}&limit={n}&cursor={c}
```

(no authentication required; the descriptor advertises feature `discovery.directory` when enabled). Response:

```json
{
  "communities": [
    {
      "community_id": "com_01JCKZ8Q4M2X9R7T3V5W6Y8B3E",
      "handle": "gaming@server-a.example",
      "name": "Gaming",
      "description": "A federated gaming community",
      "icon": null,
      "member_count": 3,
      "join_policy": "open"
    }
  ],
  "next_cursor": null
}
```

- Only communities hosted on that server with `visibility: "public"` are listed. `unlisted` communities are never listed.
- External discovery services MAY aggregate these endpoints; no central service is required and servers MAY disable the endpoint. When disabled from server settings, the endpoint returns `404` and the descriptor omits the `discovery.directory` feature.
- Servers SHOULD rate-limit directory requests. The listing requires no federation trust.

## 10. Discovery Summary Flow

```
User handle  @alice@server-a.example
  └─ WebFinger (acct:alice@server-a.example) → actor endpoint → signed GET → profile
     └─ avatar (MediaRef) → GET /federation/v1/users/alice/avatar

Community handle  !gaming@server-a.example
  └─ host = server-a.example
     └─ WebFinger (urn:linoa:community:gaming@server-a.example)
        or signed GET /federation/v1/communities/by-handle/gaming
        → community descriptor (community_id, authority, latest_seq, channels, roles)

Invite link  https://server-a.example/invite/{code}
  └─ client parses host + code → POST /api/v1/invites/resolve on home server
     → signed GET /federation/v1/invites/{code} on host → community preview

Server descriptor (/.well-known/linoa) is fetched once per peer and cached; it yields the signing key history, E2EE cipher suites, and endpoint URLs needed to authenticate every subsequent federation request.
```
