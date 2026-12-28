# 05 — Client API

This document defines the REST API between a **Linoa Client** and its **home server**, rooted at:

```
https://<server>/api/v1
```

Clients talk only to their home server. For remote communities, the home server transparently proxies/federates operations to the host server ([04-federation-api.md](04-federation-api.md)).

## 1. Conventions

- **Authentication**: `Authorization: Bearer <access_token>` on every endpoint except the public endpoints marked "none": `POST /auth/register`, `POST /auth/login`, `POST /auth/refresh`, `POST /auth/recover`, `POST /auth/mfa/verify`, `POST /oauth/token`, `POST /oauth/revoke`, and `GET /discover/communities`.
- **Content type**: `application/json; charset=utf-8` for JSON bodies; raw bytes for attachment/image content.
- **Handle parameters**: path parameters containing a handle (`handle@server`) MUST be percent-encoded by the client (e.g., `bob%40server-b.example`).
- **Errors**: same JSON error shape and codes as federation ([04-federation-api.md](04-federation-api.md) §1.2), plus:
  - `503 host_unavailable` — a remote host server could not be reached.
  - `403 server_blocked` — local or host policy blocks federation with that server.
  - `403 registration_disabled` — registration is closed or the request fails the server's registration policy.
  - `403 timed_out` — the user is timed out and cannot perform this content action.
  - `409 owner_cannot_leave` — the owner must transfer ownership or delete the community.
  - `409 owner_has_communities` — account deletion requires transferring or deleting owned communities first.
  - `404 key_packages_unavailable` — no KeyPackage is available for a device.
- **Idempotency**: clients MUST send `Linoa-Idempotency-Key` (a client-generated ULID or random string 16–64 chars from `[A-Za-z0-9_-]`) on every **event-producing mutation**: community create/update/delete/transfer, join/leave, invite create/revoke, role/channel create/update/delete, member role/kick/ban/unban/timeout, message send/edit/delete, and reactions. Servers MUST honor it for at least 24 hours (RECOMMENDED 7 days): the same actor + key returns the original response; the same key with a different request body returns `409 conflict`. Idempotency keys are OPTIONAL on read-state updates, profile updates, push subscriptions, and read-only requests. See [07-sync-and-offline.md](07-sync-and-offline.md) §4.
- **Events in responses**: mutations return the canonical event(s) produced, e.g. `{ "event": { ... } }`. For semantic no-ops (duplicate reaction), `event` is `null`.
- **Remote operations**: writes to a remote-hosted community are forwarded to the host synchronously. If the host is unreachable, the home server returns `503 host_unavailable` and the client keeps the mutation in its outbox.

## 2. Auth and Account Security

### 2.1 Token Response Shape

Used by register, login (without MFA challenge), mfa/verify, and refresh:

```json
{
  "user": {
    "user_id": "usr_01JCKZ8Q4M2X9R7T3V5W6Y8B2D",
    "handle": "alice@server-a.example",
    "display_name": "Alice",
    "avatar": null,
    "bio": "",
    "created_at": "2026-12-17T00:00:00.000Z"
  },
  "device": {
    "device_id": "dev_01JCKZ8Q4M2X9R7T3V5W6Y8B9M",
    "name": "Web",
    "created_at": "2026-12-17T00:00:00.000Z"
  },
  "token_type": "Bearer",
  "access_token": "...",
  "refresh_token": "...",
  "expires_in": 900
}
```

### 2.2 `POST /auth/register` (none)

```json
{
  "handle": "alice",
  "password": "correct horse battery staple",
  "display_name": "Alice",
  "invite_code": null,
  "email": "alice@example.com"
}
```

- `handle` is the localpart on this home server. Registration may be disabled (`403 registration_disabled`), require a server registration invite code when `registration.mode = "invite"` (`403 invite_required` when absent; `403 invite_invalid` when unknown, revoked, expired, or exhausted), or succeed openly (`registration.mode = "open"`). The first account on a fresh server is always allowed and becomes the server administrator. Server-specific additional requirements (email verification, CAPTCHA/proof-of-work) may yield `400 invalid_request` with details.
- When the server enables proof-of-work protection (descriptor `registration.proof_of_work_required: true`, `proof_of_work_difficulty`), non-bootstrap registrations include `"pow": { "challenge_id": "pow_...", "nonce": "..." }`. Obtain a single-use challenge from `POST /api/v1/auth/pow/challenge` → `200 { "required", "challenge_id", "challenge", "difficulty", "expires_at" }`; the nonce must make `SHA-256(challenge + ":" + nonce)` have at least `difficulty` leading zero bits. Missing proof → `400 pow_required`; wrong, expired, or already-used proof → `400 pow_invalid`.
- When email verification is required (descriptor `registration.email_verification_required: true`), non-bootstrap registrations must include a valid `email` (`400 invalid_email` otherwise). The server creates an unverified account and emails a 6-digit code (15-minute expiry, max 5 attempts) instead of returning tokens: `201 { "verification_required": true, "handle": "alice@server-a.example", "email": "alice@example.com" }`. The client finishes with `POST /api/v1/auth/verify-email` `{ "handle", "code", "device_name"? }` → `200` token response shape (§2.1); `POST /api/v1/auth/verify-email/resend` `{ "handle" }` → `204` (rate-limited; suppressed for unknown/already-verified accounts). `POST /auth/login` returns `403 email_not_verified` until verification completes. The server must be configured with SMTP (`LINOA_SMTP_ADDR`, `LINOA_SMTP_FROM`, optional `LINOA_SMTP_USERNAME`/`LINOA_SMTP_PASSWORD`/`LINOA_SMTP_TLS`); if SMTP is unavailable, enabling the setting yields `400 email_unavailable` and registration yields `503 email_unavailable`.
- Response `201`: token response shape (§2.1), unless email verification is pending as above.

### 2.3 `POST /auth/login` (none)

```json
{
  "handle": "alice",
  "password": "correct horse battery staple",
  "device_name": "Linoa Desktop",
  "device_id": null
}
```

- `handle` may be the localpart or the full handle if its server equals this home server. Bot accounts cannot log in (`401 invalid credentials`); they authenticate with the long-lived Bearer token issued when the bot was created.
- If `device_id` is omitted, a new device is created using `device_name`. To reuse an existing device, clients pass `device_id` (verified to belong to the user; otherwise `403 forbidden`).
- Response `200`: token response shape, **or** an MFA challenge:

```json
{ "mfa_required": true, "mfa_token": "<opaque, valid 5 minutes>" }
```

- Failures: `401 unauthorized` (generic), `429 rate_limited`.

### 2.4 `POST /auth/mfa/verify` (none)

```json
{ "mfa_token": "...", "code": "123456" }
```

- `code` is a 6-digit TOTP code or a one-time recovery code.
- Response `200`: token response shape. The challenge token is single-use. Failures: `401 unauthorized`, `429 rate_limited`.

### 2.5 `POST /auth/refresh` (refresh token in body)

```json
{ "refresh_token": "..." }
```

- Response `200`: token response shape with a new access/refresh pair. The presented refresh token is invalidated (rotation); reuse revokes the session family.

### 2.6 `POST /auth/logout` (auth)

- Revokes the current session. Body optional: `{ "refresh_token": "..." }` to revoke a specific refresh token. Response `204`.

### 2.7 `POST /auth/password/change` (auth)

```json
{ "current_password": "...", "new_password": "..." }
```

- Changes the password; all other sessions of the user are revoked (the current session MAY be kept). Response `204`.

### 2.8 `POST /auth/recovery-codes` (auth)

- Rotates and returns ten new one-time recovery codes (old codes are invalidated):

```json
{ "recovery_codes": ["XXXX-XXXX-XXXX-XXXX", "..."] }
```

### 2.9 `POST /auth/recover` (none)

```json
{ "handle": "alice", "recovery_code": "XXXX-XXXX-XXXX-XXXX", "new_password": "..." }
```

- Resets the password using a recovery code and revokes all sessions of the account. Response `204`.
- Does NOT restore E2EE conversation history (keys live only on devices); clients MUST explain this before recovery ([08-e2ee.md](08-e2ee.md) §9).

### 2.10 TOTP MFA

| Method & Path | Auth | Body | Result |
|---|---|---|---|
| `POST /auth/mfa/totp/setup` | auth | `{}` | `200 { "secret": "<base32>", "otpauth_uri": "otpauth://..." }` (not yet enabled) |
| `POST /auth/mfa/totp/enable` | auth | `{ "code": "123456" }` | `200 { "recovery_codes": [...] }`; enables MFA for future logins |
| `POST /auth/mfa/totp/disable` | auth | `{ "password": "..." }` | `204`; disables MFA and invalidates recovery codes |

Server operators MUST be able to disable MFA or reset passwords for locked-out accounts via out-of-band server administration tooling.

### 2.11 Server Administration and First-Run Setup

The first account created on a fresh server becomes the **server administrator** and receives `is_server_admin: true` from `GET /api/v1/users/@me`. Server-level administration is separate from community ownership. On an existing server with users and no administrator, the earliest account is treated as administrator.

While first-run setup is pending, the server descriptor includes `setup_required: true`. Clients SHOULD present a first-run setup screen to the server administrator and call `POST /api/v1/server/setup` to complete it.

Server administration is presented as a standalone page separate from the chat client. The reference web client serves it at `/admin` (with sections for users, communities, server invites, and server settings) and only renders it for accounts with `is_server_admin: true`.

| Method & Path | Auth | Purpose |
|---|---|---|
| `GET /api/v1/server/setup` | server admin | Read current server settings and setup state. |
| `POST /api/v1/server/setup` | server admin | Apply initial settings and mark first-run setup completed. |
| `PATCH /api/v1/server/settings` | server admin | Update server settings later. |
| `GET /api/v1/server/users?q=&limit=` | server admin | List local accounts oldest-first: `200 { "users": [AdminUser...], "total": int }`. `q` filters by user ID, localpart/handle, or display name; `limit` defaults to 50 (max 200). |
| `GET /api/v1/server/communities?q=&limit=` | server admin | List communities hosted on this server: `200 { "communities": [AdminCommunity...], "total": int }`. `q` filters by community ID, handle, name, or owner. |
| `GET /api/v1/server/blocks` | server admin | List blocked federation servers: `200 { "blocks": [{ "server", "reason", "created_at" }...] }` |
| `POST /api/v1/server/blocks` | server admin | Block a federation peer (Idempotency-Key required): `{ "server": "server-b.example", "reason"?: string }` → `201 { "block": ... }`; incoming signed federation requests from the blocked server are rejected with `403 server_blocked`. |
| `DELETE /api/v1/server/blocks/{server}` | server admin | Remove a federation block → `204`. |
| `GET /api/v1/server/invites` | server admin | List server registration invites: `200 { "invites": [ServerInvite...] }` |
| `POST /api/v1/server/invites` | server admin | Create a registration invite (Idempotency-Key required): `{ "max_uses"?: int, "expires_at"?: timestamp, "note"?: string }` → `201 { "invite": ServerInvite }` |
| `DELETE /api/v1/server/invites/{invite_id}` | server admin | Revoke a registration invite → `204` |

`ServerInvite` shape:

```json
{
  "invite_id": "sinv_01JCKZ8Q4M2X9R7T3V5W6Y8BAB",
  "code": "<base64url secret>",
  "creator_handle": "alice@server-a.example",
  "note": "for bob",
  "max_uses": 1,
  "uses": 0,
  "expires_at": null,
  "revoked": false,
  "created_at": "2026-12-17T00:00:00.000Z",
  "url": "https://server-a.example/?invite=<code>"
}
```

- `url` is the canonical registration link for the server; opening it on a client switches to registration with the invite code prefilled.
- Creating an invite without `max_uses` makes it unlimited; `expires_at` must be in the future. Invite codes are secrets and must never be logged.

Request body for `POST /server/setup` and `PATCH /server/settings` (all fields optional; on setup, `display_name` is normally supplied):

```json
{
  "display_name": "My Linoa Server",
  "description": "A small self-hosted community",
  "registration_mode": "open",
  "directory_enabled": true,
  "pow_enabled": false,
  "email_verification_required": false
}
```

Response (same shape for all three endpoints):

```json
{
  "setup_required": false,
  "display_name": "My Linoa Server",
  "description": "A small self-hosted community",
  "registration_mode": "open",
  "directory_enabled": true,
  "pow_enabled": false,
  "email_verification_required": false,
  "email_verification_available": true
}
```

Validation and effects:

- `display_name`: 1–80 characters; `description`: ≤ 500 characters; `registration_mode`: `"open"` | `"invite"` | `"closed"`; `directory_enabled`: boolean; `pow_enabled`: boolean (require proof-of-work during new registrations; see §2.2); `email_verification_required`: boolean (require email verification during new registrations; only enableable when SMTP is configured; see §2.2). Invalid values → `400 invalid_request`; enabling email verification without SMTP → `400 email_unavailable`.
- Non-administrators receive `403 forbidden`.
- `POST /server/setup` always marks setup completed (`setup_required: false`); `PATCH /server/settings` does not change setup state.
- Settings take effect immediately and the server descriptor is rebuilt and re-signed: `display_name`, `description`, `registration.mode`, `setup_required`, and the `discovery.directory` feature flag (present iff `directory_enabled`) all reflect the stored settings.
- After the first account exists, `registration_mode` governs new registrations: `open` accepts anyone; `invite` requires a valid server registration invite code created via `/server/invites`; `closed` rejects all new registrations with `403 registration_disabled` (invites are not redeemable while closed). The bootstrap first account is always allowed.
- When `directory_enabled` is false, `GET /api/v1/discover/communities` returns `404 not_found`.

## 3. Users, Identity, and Devices

### 3.1 User Object

Public profile (returned in `GET /users/{handle}`, embedded in members, etc.):

```json
{
  "user_id": "usr_01JCKZ8Q4M2X9R7T3V5W6Y8B2D",
  "handle": "alice@server-a.example",
  "display_name": "Alice",
  "avatar": null,
  "bio": "",
  "home_server": "server-a.example",
  "identity_key": null
}
```

`GET /users/@me` returns the same plus private fields:

```json
{
  "...": "public fields",
  "dm_policy": "open",
  "email": null,
  "email_verified": false,
  "is_server_admin": false,
  "mfa_enabled": false
}
```

- `avatar`: `null` or MediaRef `{ attachment_id, content_type, size_bytes, sha256 }`.
- `dm_policy`: `"open"` | `"requests"` | `"closed"` (private; governs inbound E2EE envelopes — [08-e2ee.md](08-e2ee.md) §7).
- `email` (optional, private) and `email_verified`: local-only; email verification and email-based password reset are deployment extensions outside the core protocol.
- `is_server_admin`: `true` only for the server administrator (the bootstrap first account; see §2.11).
- `mfa_enabled`: `true` when TOTP MFA is enabled for the account.
- `identity_key`: `null` or `{ "key_id": "ikey_...", "alg": "ed25519", "public_key": "<base64url>" }`.

### 3.2 Endpoints

| Method & Path | Description |
|---|---|
| `GET /users/@me` | Current user with private fields. |
| `PATCH /users/@me` | Update `{ display_name?, bio?, avatar_attachment_id?, dm_policy? }`. Returns updated user. Profile changes are propagated to community hosts as `member.profile_updated` events (best-effort with retry). |
| `GET /users/{handle}` | Resolve a user profile (local or remote, cached). |
| `GET /users/{handle}/avatar` | Avatar image bytes (home server proxies remote avatars; safe headers per §7.4). |
| `PUT /users/@me/identity-key` | Register the user's master identity key (`{ "identity_key"?, "proof"? }` — [08-e2ee.md](08-e2ee.md) §4.2). |
| `DELETE /users/@me/identity-key` | Remove the registered identity key (204). |
| `DELETE /users/@me` | Delete the local account. Body `{ "password": "..." }`. Fails `409 owner_has_communities` if the user owns any community (transfer or delete first). Revokes all sessions/devices, deletes E2EE keys, sends leaves for remote memberships, permanently retires the handle, and tombstones the profile. Messages remain attributed to the tombstoned user unless individually deleted beforehand. `204`. |
| `GET /devices` | List devices and sessions: `{ devices: [{ device: Device, current: bool, last_seen_at, sessions: [{ session_id, created_at }] }] }`. |
| `DELETE /devices/{device_id}` | Revoke a device, all its sessions, and its E2EE keys/certificates. `204`. |

- `avatar_attachment_id`: an attachment uploaded to the home server via §7 (`POST /attachments` + content PUT). The server validates `image/png`, `image/jpeg`, or `image/webp` and ≤ 2 MiB, then stores the MediaRef as the user's `avatar`.
- `display_name` ≤ 64 chars; `bio` ≤ 500 chars.

### 3.3 Presence and Custom Status

Users have a presence preference (`online`, `idle`, `dnd`, `invisible`) and an optional custom status (`status_text` up to 128 characters, `status_emoji` up to 32 characters). Presence is computed per connection: a user is `offline` when they have no active gateway connection; `invisible` also appears as `offline` to others. `idle` and `dnd` are shown as-is while connected.

- `PATCH /users/@me` accepts `presence_status`, `status_text`, and `status_emoji` alongside profile fields. The response is the updated self user object.
- Member listings (`GET /communities/{id}/members`) include `profile.presence`, `profile.status_text`, and `profile.status_emoji` for local users. Public profiles (`GET /users/{handle}`) include `status_text` and `status_emoji`; custom status changes are propagated to hosted communities via `member.profile_updated` and to remote hosts best-effort.
- The gateway pushes `{ "op": "presence", "d": { "user_id", "handle", "presence", "status_text", "status_emoji" } }` to users who share at least one community with the user whenever their effective presence or status changes (connect/disconnect/status update). Clients update member lists and profile views from these frames.

## 4. Communities

### 4.1 Creation and Listing

`POST /communities` (Idempotency-Key required)

```json
{
  "name": "Gaming",
  "localpart": "gaming",
  "description": "A federated gaming community",
  "visibility": "public",
  "join_policy": "invite"
}
```

- Creates a community whose **host is the caller's home server**. `localpart` optional (server derives from `name` if omitted; must be free).
- Defaults: `visibility: "public"`, `join_policy: "invite"`.
- Emits `community.created` (`seq: 1`) and creates the `@everyone` role internally. A default channel MAY be created.
- Response `201`: `{ "community": <CommunityDescriptor>, "event": <CanonicalEvent> }`.

`GET /communities` → `200`:

```json
{
  "communities": [
    {
      "community_id": "com_01JCKZ8Q4M2X9R7T3V5W6Y8B3E",
      "handle": "gaming@server-a.example",
      "name": "Gaming",
      "icon": null,
      "authority": { "mode": "host", "host": "server-a.example", "replicas": [] },
      "member_count": 3,
      "latest_seq": 128,
      "local_last_applied_seq": 128,
      "is_remote": false
    }
  ]
}
```

- Includes communities hosted by the home server and remote communities where the user has an active membership. Pending join requests are NOT included; use the join request status endpoint.
- `latest_seq` is the home server's latest known sequence; `local_last_applied_seq` is its replica cursor (or the client-relevant applied position).

### 4.2 Resolution, Descriptor, Discovery

`GET /communities/resolve?handle=!gaming@server-a.example`

- Accepts `gaming@server-a.example` or `!gaming@server-a.example`.
- Resolves the host (WebFinger / by-handle endpoint) and returns `200 { "community": <CommunityDescriptor>, "joined": false }`.
- Errors: `404 not_found`, `403 server_blocked`, `503 host_unavailable`, `301 moved` (if host migrated — follow `moved_to`).

`GET /communities/{community_id}` → `200 { "community": <CommunityDescriptor>, "membership": <Member|null> }`.

- For authenticated viewers, `community.permissions` lists the viewer's effective community-wide permissions (for example `manage_channels`, `manage_roles`); non-members receive an empty list. Clients use this to show channel creation/deletion controls to owners and role holders with `manage_channels`.

`GET /discover/communities?q={query}&limit={n}&cursor={c}` (none, public)

- Lists `visibility: "public"` communities hosted on this home server ([01-identifiers-and-discovery.md](01-identifiers-and-discovery.md) §9). Returns `{ "communities": [ ...summaries... ], "next_cursor": null }`; `404` if the operator disabled the directory.

### 4.3 Joining and Leaving

`POST /communities/{community_id}/join` (Idempotency-Key required)

```json
{ "invite_code": null, "message": null }
```

- Local community (this server is host): applies host join policy directly.
- Remote community: home server executes `POST /federation/v1/communities/{id}/join` and relays the result:
  - `200 { "status": "joined", "community": <CommunityDescriptor> }`
  - `202 { "status": "pending", "request_id": "req_..." }`
  - `403 user_banned | invite_required | invite_invalid | join_denied | server_blocked`
  - `503 host_unavailable`

`GET /join-requests/{request_id}` → `200`:

```json
{
  "request_id": "req_01JCKZ8Q4M2X9R7T3V5W6Y8BBP",
  "community_id": "com_01JCKZ8Q4M2X9R7T3V5W6Y8B3E",
  "status": "pending",
  "community": null
}
```

`status`: `pending` | `joined` | `denied` (with `community` descriptor when joined). Only the requesting user may read their request.

`POST /communities/{community_id}/leave` (Idempotency-Key required) → `204`. Owner → `409 owner_cannot_leave` (transfer ownership or delete the community first).

### 4.4 Community Lifecycle

| Method & Path | Permission | Result |
|---|---|---|
| `PATCH /communities/{id}` | `manage_community` | Update `{ name?, description?, visibility?, join_policy?, icon_attachment_id? }` (`icon_attachment_id: ""` clears the icon). Emits `community.updated`. `200 { "community": ..., "membership": ..., "event": ... }`. |
| `POST /communities/{id}/transfer-ownership` | Owner | Body `{ "new_owner": "carol@server-c.example" }` (must be an active member). Emits `community.updated` with `changes.owner`. `200 { "event": ... }`. |
| `DELETE /communities/{id}` | Owner | Emits `community.deleted`. `200 { "event": ... }`. Terminal; host stops serving; participants mark deleted. |

### 4.5 Invites

| Method & Path | Permission | Result |
|---|---|---|
| `POST /communities/{id}/invites` | `create_invites` | Body `{ "max_uses"?: int, "expires_at"?: timestamp }` → `201 { "invite": { "invite_id", "code", "community_id", "max_uses", "uses", "expires_at", "created_at", "url": "https://<host>/invite/<code>" } }` |
| `GET /communities/{id}/invites` | `create_invites` or `manage_community` | `200 { "invites": [...] }` |
| `DELETE /communities/{id}/invites/{invite_id}` | `create_invites` or `manage_community` | `204` |
| `POST /invites/resolve` | member | Body `{ "host": "server-a.example", "code": "..." }` → `200 { "community": <CommunityDescriptor>, "invite_valid": true }`; errors `404 invite_invalid`, `403 server_blocked`, `503 host_unavailable`. |

Invite links: web `https://{host}/invite/{code}` and app `linoa://invite?host={server}&code={code}` ([01-identifiers-and-discovery.md](01-identifiers-and-discovery.md) §8). Invite codes require ≥128 bits of entropy and MUST NOT be logged.

### 4.6 Members and Moderation

`GET /communities/{community_id}/members?limit=100&after=<cursor>` →

```json
{
  "members": [
    {
      "user": {
        "user_id": "usr_01JCKZ8Q4M2X9R7T3V5W6Y8B2D",
        "handle": "bob@server-b.example",
        "profile": { "display_name": "Bob", "avatar": null }
      },
      "roles": ["rol_01JCKZ8Q4M2X9R7T3V5W6Y8B5G"],
      "home_server": "server-b.example",
      "joined_at": "2026-12-17T12:00:00.000Z",
      "timed_out_until": null
    }
  ],
  "next_cursor": null
}
```

For remote-hosted communities, the home server serves this from its replica state; member profiles are updated via `member.profile_updated` events and profile refreshes.

| Method & Path | Permission | Result |
|---|---|---|
| `PATCH /communities/{id}/members/{handle}` | `manage_roles` + hierarchy | Body `{ "roles": ["rol_...", ...] }` (full replacement). Emits `member.roles_updated`. `200 { "event": ... }`. |
| `DELETE /communities/{id}/members/{handle}?reason=...` | `moderate_members` + hierarchy | Kick. Emits `member.kicked`. `200 { "event": ... }`. |
| `POST /communities/{id}/bans` | `moderate_members` + hierarchy | Body `{ "user": "handle@server", "reason": null }`. Emits `member.banned`. `200 { "event": ... }`. |
| `DELETE /communities/{id}/bans/{handle}` | `moderate_members` + hierarchy | Unban. Emits `member.unbanned`. `200 { "event": ... }`. |
| `POST /communities/{id}/members/{handle}/timeout` | `moderate_members` + hierarchy | Body `{ "until": "2026-12-17T13:00:00.000Z" \| null, "reason": null }`. Emits `member.timed_out`. `200 { "event": ... }`. |

Hierarchy and anti-escalation rules are enforced by the host ([02-events.md](02-events.md) §7.2); violations yield `403 forbidden`. For remote-hosted communities, the home server forwards these actions to the host with signed federation requests and returns the host's canonical event.

### 4.7 Join Requests (Host Moderation)

| Method & Path | Permission | Result |
|---|---|---|
| `GET /communities/{id}/join-requests` | `manage_join_requests` or `moderate_members` | `200 { "join_requests": [{ "request_id", "user": { "handle", "profile" }, "message", "created_at" }] }` |
| `POST /communities/{id}/join-requests/{request_id}/approve` | same | Emits `member.joined`; `200 { "event": ... }`; notifies the home server. |
| `POST /communities/{id}/join-requests/{request_id}/deny` | same | Body `{ "reason": null }`. Marks denied, notifies the home server. `200 { "status": "denied" }`. |

(For remote-hosted communities, these are invoked on the host by the host's moderators; remote moderators reach them through their home server as forwarded operations.)

### 4.8 Roles

| Method & Path | Permission | Result |
|---|---|---|
| `GET /communities/{id}/roles` | member | `200 { "roles": [Role...] }` |
| `POST /communities/{id}/roles` | `manage_roles` + hierarchy | Body `{ "name", "color"?, "permissions"?, "position"?, "mentionable"? }` → `201 { "role": Role, "event": ... }` |
| `PATCH /communities/{id}/roles/{role_id}` | `manage_roles` + hierarchy | Partial changes → `200 { "role": Role, "event": ... }` |
| `DELETE /communities/{id}/roles/{role_id}` | `manage_roles` + hierarchy | → `200 { "event": ... }`; the `@everyone` role cannot be deleted (`403 forbidden`). |

### 4.9 Channels

| Method & Path | Permission | Result |
|---|---|---|
| `POST /communities/{id}/channels` | `manage_channels` | Body `{ "name", "topic"?, "category"?, "visibility"?, "allowed_roles"?, "overrides"?, "position"?, "slowmode_seconds"? }` → `201 { "channel": Channel, "event": ... }` |
| `PATCH /channels/{channel_id}` | `manage_channels` | Partial changes (including `overrides`) → `200 { "channel": Channel, "event": ... }` |
| `DELETE /channels/{channel_id}` | `manage_channels` | → `200 { "event": ... }`. The host MAY reject deleting the last channel (`409 conflict`). |
| `GET /communities/{id}/icon` | member | Community icon bytes (home proxy; safe headers §7.4). `404` if none. |

Channel `overrides` enable per-role channel permissions such as read-only announcement channels (e.g., deny `send_messages` for `@everyone`) — see [02-events.md](02-events.md) §6.2. Channels also carry `slowmode_seconds` (0–21600, `0` = off): when nonzero, members without `manage_messages` (and non-owners) may send at most one `message.created` per interval in that channel; faster attempts return `429 rate_limited` with `retry in Ns` in the message. Slow mode is included in `channel.created` / `channel.updated` events and federated to participants.

### 4.10 Custom Emoji and Stickers

Custom emoji and stickers are event-sourced community assets (no separate server-side asset table):

| Method & Path | Permission | Result |
|---|---|---|
| `GET /communities/{id}/assets` | member | `200 { "emojis": [CustomAsset...], "stickers": [CustomAsset...] }` |
| `POST /communities/{id}/assets` | `manage_community` | Body `{ "kind": "emoji"\|"sticker", "name", "attachment_id" }` → `201 { "asset": CustomAsset, "event": ... }` |
| `DELETE /communities/{id}/assets/{asset_id}` | `manage_community` | → `200 { "event": ... }` |
| `GET /communities/{id}/assets/{asset_id}/image` | member | Image bytes (home proxy; safe headers §7.4). `404` if unknown or deleted. |

Asset names are unique per kind within a community and match `^[a-z0-9_]{2,32}$`. Images must be PNG, JPEG, WebP, or GIF up to 512 KiB, uploaded through the attachment pipeline and bound to the asset event. State is derived by replaying extension events `x-linoa-assets.created` (payload `{"asset": {"asset_id", "kind", "name", "image": MediaRef}}`) and `x-linoa-assets.deleted` (payload `{"asset_id"}`), which are origin-signed and federated like other community events. Clients render `:name:` shortcodes inline as custom emoji; a message consisting solely of a sticker shortcode is displayed as a sticker. Remote moderators create and delete assets on the host through signed federation, and participant servers proxy image bytes from the host.

### 4.11 Moderation Reports

| Method & Path | Permission | Result |
|---|---|---|
| `POST /messages/{event_id}/report` | member who can view the channel | Body `{ "reason": "..." }` → `201 { "report": Report, "created": true }`; a duplicate report by the same user returns the existing report with `200` and `created: false` |
| `GET /communities/{id}/reports?status=open\|resolved\|dismissed\|all` | `manage_messages` | `200 { "reports": [Report...] }` (`open` by default); only reports for channels the moderator can view are returned |
| `PATCH /communities/{id}/reports/{report_id}` | `manage_messages` | Body `{ "status": "resolved"\|"dismissed"\|"open", "note"? }` → `200 { "report": Report }` |

Report reasons are 1–500 characters; resolution notes are optional up to 500 characters. Reports are private host-side moderation records (not community events) carrying a message snapshot (actor, current edited content or redacted flag, channel, attachment count), reporter, status, and resolution metadata. Deleted/redacted messages cannot be newly reported (`409 conflict`). When a member files or moderates reports for a remote-hosted community, the home server forwards the request to the host over signed federation; the host verifies the actor's home server, membership, channel visibility, and `manage_messages` permission. The reference client exposes a Report action on other members' messages and a Moderation reports queue in Community settings for moderators, with View message, Resolve, Dismiss, Reopen, and optional notes.

### 4.12 Incoming Webhooks

| Method & Path | Permission | Result |
|---|---|---|
| `GET /communities/{id}/webhooks` | `manage_community` | `200 { "webhooks": [Webhook...] }` for active webhooks; secret token/URL omitted |
| `POST /communities/{id}/webhooks` | `manage_community` | Body `{ "name", "channel_id" }` → `201 { "webhook": Webhook }` including the one-time secret `token` and `url` |
| `DELETE /communities/{id}/webhooks/{webhook_id}` | `manage_community` | → `204`; the webhook is revoked and can no longer post |
| `POST /api/v1/webhooks/{webhook_id}/{token}` | webhook secret token (public route) | Body `{ "content": "..." }` (JSON; `text/plain` body also accepted) → `201 { "event": <message.created Event> }` |

Webhook names are 1–64 characters; the target channel must belong to the community and be visible to the creator. Tokens are returned only once at creation and stored hashed. Executing a webhook on its host appends a host-signed `message.created` event whose actor is the virtual handle `wh_<ulid>@<host>` and whose payload additionally contains `webhook: {"webhook_id", "name"}`; content follows normal message limits and webhook messages carry no mentions or attachments. Revoked or mismatched webhook credentials return `401 invalid_webhook`; frozen or deleted channels are rejected. Remote managers create, list, and delete webhooks through the host over signed federation; the host verifies the actor's home server, membership, channel visibility, and `manage_community` permission. Clients render webhook messages with the webhook's name and a Webhook badge; moderators can still delete them like any other message.

### 4.13 Outgoing Webhooks

| Method & Path | Permission | Result |
|---|---|---|
| `GET /communities/{id}/outgoing-webhooks` | `manage_community` | `200 { "webhooks": [OutgoingWebhook...] }` for active webhooks; signing secret omitted |
| `POST /communities/{id}/outgoing-webhooks` | `manage_community` | Body `{ "name", "channel_id", "url" }` → `201 { "webhook": OutgoingWebhook }` including the one-time signing `secret` |
| `DELETE /communities/{id}/outgoing-webhooks/{webhook_id}` | `manage_community` | → `204`; the webhook is revoked and stops receiving deliveries |

Outgoing webhooks are host-side integrations that deliver `message.created` events from one channel to an external URL. Names are 1–64 characters and the URL must use `https` (plain `http` is accepted only for loopback hosts when the operator explicitly enables `LINOA_WEBHOOKS_ALLOW_PRIVATE=1` for development). Delivery connection attempts reject loopback/private/link-local/CGNAT addresses unless that development flag is set, and HTTP redirects are not followed. When a non-webhook-authored (`actor` not starting with `wh_`) message event is committed, the host enqueues a persistent delivery per webhook/event and a background worker POSTs JSON with `delivery_id`, `type`, community metadata, channel metadata, the canonical `event`, and a `message` summary (`event_id`, `seq`, `actor`, `display_name`, `content`, `reply_to`, `attachment_count`, `created_at`). Requests include `X-Linoa-Delivery`, `X-Linoa-Webhook`, and `X-Linoa-Signature: sha256=<hex HMAC-SHA256(secret, raw body)>`. Failed deliveries retry with exponential backoff up to 5 attempts. Remote managers create, list, and delete outgoing webhooks through the host over signed federation, while execution and delivery happen on the host. External services can combine an outgoing webhook with an incoming webhook URL to implement bots.

### 4.14 Bot Accounts

| Method & Path | Permission | Result |
|---|---|---|
| `GET /server/bots` | server administrator | `200 { "bots": [User...] }` for active bot accounts |
| `POST /server/bots` | server administrator | Body `{ "handle", "display_name" }` → `201 { "bot": User, "access_token", "refresh_token", "device_id", "expires_at" }` |
| `DELETE /server/bots/{user_id}` | server administrator | → `204`; revokes sessions and devices, removes community memberships, and soft-deletes the bot (rejected with `409 owner_has_communities` if the bot still owns communities) |

Bot accounts are server-managed users with `is_bot: true` in user, token, and member profile responses. Creating a bot reserves the localpart, creates a device named "Bot API", and issues a long-lived (365-day) session returned only once at creation. Bot access tokens authenticate against the normal Client API and gateway like a user token, so bots can join communities and send messages through standard endpoints. `POST /auth/login` always rejects bot accounts with `401 invalid credentials` (bots cannot use password login or interactive session refresh flows implicitly; operators store the issued token). Deleting a bot revokes all sessions and devices, leaves its communities, and marks it deleted; the handle is removed from member lists. Clients display a `BOT` badge next to bot-authored messages and in member lists/profiles. Bot flags are local to the home server in this reference implementation; interoperability of bot identity over federation remains future work.

### 4.15 Bot Slash Commands

| Method & Path | Permission | Result |
|---|---|---|
| `GET /bots/@me/commands` | bot token | `200 { "commands": [BotCommand...] }` for the calling bot |
| `PUT /bots/@me/commands/{name}` | bot token | Body `{ "description", "args_hint"? }` → `201 { "command": BotCommand }` when created, `200` when updated |
| `DELETE /bots/@me/commands/{name}` | bot token | → `204`; removes the registration |
| `GET /communities/{id}/commands` | community member | `200 { "commands": [BotCommand...] }` from active bot accounts that are members of the community |

Command names are 1–32 lowercase letters, digits, hyphens, or underscores; descriptions are 1–100 characters; `args_hint` is optional and at most 64 characters. Commands are stored per bot account (`command_id: "cmd_..."`) and `PUT` upserts by bot and name. The community listing requires membership and returns each command with a `bot` summary (`user_id`, `handle`, `display_name`, `avatar`). Slash commands are a discovery and autocomplete convention: the reference client fetches commands for the selected community and shows matching suggestions when the composer input begins with `/` followed by an optional name fragment; selecting a suggestion inserts `/name ` (with a trailing space). Invoking `/name args` sends a normal message that the bot observes through the gateway or API; execution semantics are bot-defined. Registered commands are server-local; cross-server federated command discovery remains future work.

### 4.16 Integrity Checkpoints and Equivocation Proofs

| Method & Path | Permission | Result |
|---|---|---|
| `GET /communities/{id}/checkpoint` | community member | `200 { "checkpoint": CommunityCheckpoint }` (host-signed checkpoint known by the caller's server; signed fresh on the host) |
| `GET /communities/{id}/equivocation` | community member | `200 { "proofs": [EquivocationProof...] }` recorded for that community |
| `GET /server/equivocation` | server administrator | `200 { "proofs": [EquivocationProof...] }` across all known communities |
| `POST /server/checkpoints/sync` | server administrator | Runs a checkpoint refresh/gossip pass → `200 { "synced": n, "proofs": [EquivocationProof...] }` |

An `EquivocationProof` contains `proof_id`, `community_id`, `host`, `seq`, `event_id_a`, `event_hash_a`, `event_id_b`, `event_hash_b`, `checkpoint_a_json`, `checkpoint_b_json`, `detected_at`, and `source_server`. The standalone admin System page lists proofs and provides a **Verify now** action that calls the sync endpoint. Checkpoint wire format and gossip rules are defined in [04-federation-api.md](04-federation-api.md) §6.7.

## 5. Messages and Reactions

### 5.1 `GET /channels/{channel_id}/messages`

Query: `before_seq` (optional), `after_seq` (optional), `limit` (default 50, max 200). Only one of `before_seq` / `after_seq` may be supplied.

- Returns **channel-scoped canonical events** for this channel (`message.created`, `message.edited`, `message.deleted`, `reaction.added`, `reaction.removed`, `channel.updated`, `channel.deleted`) in ascending `seq` order.
- With `after_seq`: events with `seq > after_seq`, ascending (forward pagination).
- With `before_seq`: up to `limit` events immediately preceding `before_seq`, returned ascending (scrollback).
- With neither: the latest `limit` events, ascending.
- Response: `{ "events": [...], "has_more": bool, "latest_seq": int }`. Only events the caller can view are returned; users who cannot view the channel get `403 forbidden`.
- **Lazy loading**: history is fetched on demand, not eagerly for every channel. The home server serves from its replica, or fetches from the host's channel history endpoint ([04-federation-api.md](04-federation-api.md) §6.5.1) when it does not cache that channel. Channel events are not contiguous in community `seq` with each other; use the returned events' `seq` values as channel cursors.

### 5.2 `POST /channels/{channel_id}/messages`

Headers: `Linoa-Idempotency-Key` (required).

```json
{
  "content": "Hello from Server B!",
  "reply_to": null,
  "attachments": [],
  "mentions": [],
  "mention_roles": [],
  "mention_everyone": false,
  "forwarded_from": {
    "event_id": "evt_01...",
    "author": "alice@server-a.example",
    "display_name": "Alice",
    "channel_name": "general",
    "community_name": "Linoa Test",
    "created_at": "2026-12-19T02:00:00Z"
  },
  "actor_signature": {
    "key_id": "ikey_01...",
    "alg": "ed25519",
    "value": "<base64url>"
  }
}
```

- `forwarded_from` is optional display metadata attached when a client forwards an existing message; it is client-supplied and bounded (`event_id` ≤128 chars, normalized `author` handle, non-empty `display_name` ≤64 chars, optional channel/community names ≤100 chars, RFC 3339 `created_at`). It is included in the canonical payload, preserved through federation, and rendered as a "Forwarded from" label; it does not grant any authority or bypass `send_messages`.
- `actor_signature` is optional; when supplied, it MUST sign the actor core ([02-events.md](02-events.md) §2.3) over the exact canonical message payload. The home server verifies it, forwards it for remote communities, and the host preserves it in the canonical event.
- Response `201 { "event": <CanonicalEvent> }`.
- The home server validates limits/membership, ensures referenced attachments are registered/uploaded to the host for remote communities, submits the candidate event (allocating `origin_epoch`/`origin_seq` and signing `origin_signature`; forwarding `actor_signature` if provided), and returns the host's canonical event.
- Errors: `403 forbidden` (no permission / not a member / invalid actor signature), `403 timed_out`, `404 not_found`, `503 host_unavailable`, `429 rate_limited`, `400 invalid_request` (e.g., non-mentionable role, invalid mention).

### 5.3 `PATCH /messages/{event_id}`

Headers: `Linoa-Idempotency-Key` (required). Body `{ "content": "edited text", "actor_signature"?: ActorSignature }`. If present, the actor signature signs `{ "target_event_id": "<event_id>", "content": "<edited text>" }`.

- Author only. Response `200 { "event": <message.edited Event> }`. Errors: `404 not_found`, `409 conflict` (deleted message), `403 forbidden`, `403 timed_out`, `503 host_unavailable`.

### 5.4 `DELETE /messages/{event_id}`

Headers: `Linoa-Idempotency-Key` (required). Optional body `{ "actor_signature"?: ActorSignature }` signing `{ "target_event_id": "<event_id>" }`.

- Author or `manage_messages` (with hierarchy). Response `200 { "event": <message.deleted Event> }`.
- Deleting triggers verifiable redaction on all replicas ([02-events.md](02-events.md) §4). Deleting an already-deleted message returns the original deletion result (idempotent).

### 5.5 Reactions

| Method & Path | Description |
|---|---|
| `PUT /messages/{event_id}/reactions/{emoji}` | Add reaction. `emoji` is percent-encoded Unicode. Optional body `{ "actor_signature"?: ActorSignature }` signing `{ "target_event_id": "<event_id>", "emoji": "<emoji>" }`. Response `200 { "event": <reaction.added \| null> }`. |
| `DELETE /messages/{event_id}/reactions/{emoji}` | Remove the caller's reaction. Optional body `{ "actor_signature"?: ActorSignature }` over the same actor core. Response `200 { "event": <reaction.removed \| null> }`. |

Requires `add_reactions` and channel visibility; timed-out users get `403 timed_out`. Both are idempotent (`event: null` when no change).

### 5.6 Message Search

`GET /search?q={query}&community_id={id}&channel_id={id}&limit={n}` → `200 { "results": [SearchResult] }`.

- Searches non-redacted messages in channels visible to the caller (current edited content or attachment filenames), newest first.
- `q` supports optional space-separated filters in addition to free-text terms: `from:<localpart|handle>`, `in:<channel_name|channel_id>` (with optional `#`), `has:attachment|file|image|video|audio`, `before:<YYYY-MM-DD|RFC3339>`, `after:<YYYY-MM-DD|RFC3339>`. Filters may be combined; free text is optional when a filter is present.
- Date-only `after:` is inclusive from 00:00 UTC; `before:` is exclusive.
- Invalid filter values return `400 invalid_request`.

### 5.7 Saved Messages

| Method & Path | Description |
|---|---|
| `GET /bookmarks` | List the caller's saved messages (visible, non-deleted), newest saved first: `{ "bookmarks": [{ "event_id", "community_id", "community_name", "channel_id", "channel_name", "actor", "content", "created_at", "bookmarked_at" }] }`. |
| `PUT /messages/{event_id}/bookmark` | Save a visible message → `200 { "bookmarked": true }` (idempotent). |
| `DELETE /messages/{event_id}/bookmark` | Remove a saved message → `200 { "bookmarked": false }` (idempotent). |

Bookmarks are per-user and stored on the home server; they are not federated and do not create community events.

### 5.8 Community Stream Catch-Up

`GET /communities/{community_id}/events?since={seq}&limit={n}`

Serves the user's **community stream** from the home server's replica for cursor recovery:

```json
{
  "events": [
    { "event_id": "evt_...", "seq": 127, "type": "member.roles_updated", "...": "..." },
    { "community_id": "com_01JCKZ8Q4M2X9R7T3V5W6Y8B3E", "seq": 128, "type": "redacted" }
  ],
  "latest_seq": 128,
  "history_floor_seq": 0,
  "has_more": false
}
```

- Community-scoped events, role/member events, and channel metadata events (`channel.created`, `channel.updated`, `channel.deleted`) are returned in full; message and reaction events are returned as redacted stubs (`{community_id, seq, type:"redacted"}`) in this stream, keeping the community cursor contiguous without loading channel content. Channel content is fetched via §5.1.
- `latest_seq` is the home server's applied cursor for the community.

### 5.9 Scheduled Messages

The reference server supports persistent client-scheduled messages. A scheduled message is stored on the home server and sent by a background worker at `scheduled_for`; permissions, slow mode, mentions, and attachments are validated again at send time.

| Method & Path | Description |
|---|---|
| `POST /channels/{channel_id}/scheduled-messages` | Body `{ "content", "reply_to"?, "attachments"?, "mentions"?, "mention_roles"?, "mention_everyone"?, "forwarded_from"?, "scheduled_for": "<RFC 3339>" }` → `201 { "scheduled_message": ScheduledMessage }`. `scheduled_for` must be in the future (more than 1 second) and at most 365 days ahead; users may have at most 100 pending scheduled messages. |
| `GET /scheduled-messages?channel_id={id}` | List the caller's pending scheduled messages (optionally filtered by channel), ascending by scheduled time: `200 { "scheduled_messages": [ScheduledMessage...] }`. |
| `DELETE /scheduled-messages/{schedule_id}` | Cancel a pending scheduled message owned by the caller → `204` (`404 not_found` otherwise). |

`ScheduledMessage` includes `schedule_id` (`sch_...`), `channel_id`, `channel_name`, `community_id`, `scheduled_for`, `created_at`, `content`, optional `reply_to`, `attachments`, and mention summary fields. If delivery temporarily fails (`429 rate_limited`, `503 host_unavailable`, or `409 origin_seq_conflict`), the worker retries with a short delay up to 10 attempts; permanent failures drop the pending entry.

### 5.10 Message Edit History

`GET /messages/{event_id}/history` (viewable channel member) → `200 { "message_id", "deleted": false, "versions": [{ "event_id", "content", "created_at", "kind": "original" | "edit" }...] }`.

- Returns the original `message.created` payload and every non-redacted `message.edited` payload targeting it in ascending sequence order.
- If the message was deleted/redacted, returns `{ "message_id", "deleted": true, "versions": [] }` so deleted content is never exposed.
- Editing still appends canonical `message.edited` events; this endpoint is read-only and does not create events.

## 6. Read State

- `PUT /channels/{channel_id}/read` body `{ "last_read_seq": 128 }` → `204`. Stored on the home server per user; must reference a known `seq` (clamped or rejected with `400 invalid_request` if it exceeds the known latest).
- `GET /read-states?community_id=com_...` → `200 { "read_states": [{ "channel_id": "chn_...", "last_read_seq": 120, "updated_at": "..." }] }`.
- Updating read state pushes `read_state` to the user's other gateway sessions. Read state is not shared with the host or other servers in v0.2.

## 7. Attachments, Avatars, and Media

### 7.1 `POST /attachments`

```json
{
  "filename": "screenshot.png",
  "content_type": "image/png",
  "size_bytes": 20480,
  "sha256": "9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08"
}
```

- Response `201 { "attachment_id": "att_...", "upload_url": "/api/v1/attachments/att_.../content", "expires_at": "..." }`. The `attachment_id` is minted by the home server. Pending uploads expire (default 1 hour).

### 7.2 `PUT /attachments/{attachment_id}/content`

- Raw bytes body; `Content-Type` matches the registered type. Server verifies size and SHA-256. Response `204`.

### 7.3 `GET /attachments/{attachment_id}`

- Returns the bytes (`Content-Type`, `Content-Length`). Requires authentication; the caller must be able to view a channel where the attachment is referenced by a live (non-deleted) message, or be the uploader before it is referenced. The home server proxies/fetches from the host and never exposes the client directly to the host. Deleted attachments return `404`.

### 7.4 Media Response Headers

All attachment/image bytes served to clients (attachments, avatars, icons) MUST carry:

- `X-Content-Type-Options: nosniff`
- `Content-Disposition: attachment` (with safely encoded filename when available)
- `Content-Security-Policy: default-src 'none'; sandbox` (or be served from a separate origin)

Clients MUST treat media as untrusted: render images via blob/object URLs, never as HTML, and never auto-open active content.

## 8. Push Notifications (Wake-Up Model)

Linoa uses a **content-free wake-up** push model: push messages never contain message content, sender identity, or community/channel identifiers, because push providers are third parties and private conversations are E2EE. A push only wakes the client, which then syncs via the gateway or REST.

### 8.1 Subscriptions

| Method & Path | Purpose |
|---|---|
| `POST /push/subscriptions` | Register a device push endpoint. Body `{ "device_id", "provider", "endpoint"?, "token"?, "keys"? }` → `201 { "subscription": { "subscription_id": "psh_...", "provider", "device_id", "created_at" } }` |
| `GET /push/subscriptions` | List the user's push subscriptions. |
| `DELETE /push/subscriptions/{subscription_id}` | Remove a subscription (`204`). |

- `provider`: `"unifiedpush"` (RECOMMENDED for self-hosted deployments; `endpoint` is the subscriber URL), `"webpush"` (`endpoint` + `keys`), `"apns"` / `"fcm"` (`token`, dispatched via the server operator's configured relay), or `"x-<vendor>"`.
- Providers requiring a central relay (APNs/FCM) are optional; a self-hosted server without such credentials can still use UnifiedPush/WebPush or rely on the gateway while the app is running.
- Outbound push endpoints are subject to SSRF protections ([10-security-considerations.md](10-security-considerations.md) §2.3).

### 8.2 Wake Payload

When the server decides a user should be notified (new event in a community they can view, a new E2EE envelope in their mailbox, etc.), it sends a wake-up to each active subscription:

```json
{ "push_id": "psh_01JCKZ8Q4M2X9R7T3V5W6Y8BHW", "type": "wake" }
```

- No content, sender, community, or channel metadata may be included. Provider-specific envelopes (e.g., WebPush encryption, APNs/FCM wrappers) are adapter details.
- Servers MUST rate-limit and coalesce wake-ups per device (e.g., at most one every few seconds, with backoff for quiet channels) and MUST NOT include notification text.
- On wake, the client reconnects/syncs (gateway `subscribe`/`subscribe_channel`, envelope mailbox pull) to discover what changed. Notification preferences (mutes, mentions) are server-side settings or client-side filters; their detailed storage is implementation-defined in v0.2. The Linoa reference server provides `GET/PUT /api/v1/users/@me/notification-prefs` with `{communities, channels, threads}` maps to `all`/`mentions`/`none` plus optional `quiet_hours` (`{enabled, start: "HH:MM", end: "HH:MM", timezone_offset_minutes, allow_mentions}`); omitted `threads`/`quiet_hours` fields in `PUT` preserve the stored values. Thread entries override channel/community levels for messages with `reply_to` equal to the thread root, quiet hours suppress content-free push wakes within the local-time window (mentions may break through when `allow_mentions` is true), and the client mirrors the same filtering for notification sounds/browser notifications.
- **Mobile push relay bridge (reference implementation):** when the operator configures `LINOA_PUSH_RELAY_URL` (https, or loopback http for development) and optional `LINOA_PUSH_RELAY_SECRET`, `apns`/`fcm` subscriptions with a device `token` are delivered by POSTing content-free JSON `{ "provider": "apns"|"fcm", "token": "<device token>", "push_id": "psh_...", "type": "wake" }` to the relay URL with `X-Linoa-Provider` and, when a secret is set, `X-Linoa-Relay-Signature: sha256=<hex HMAC-SHA256(secret, raw body)>`. A relay `404`/`410` removes the subscription. Provider-specific APNs/FCM credentials and delivery live in the operator's relay, keeping the Linoa server free of vendor credentials; without a configured relay, `apns`/`fcm` subscriptions are ignored while Web Push and UnifiedPush continue to work.

## 9. E2EE Endpoints (Profile Summary)

Normative details are in [08-e2ee.md](08-e2ee.md).

| Method & Path | Purpose |
|---|---|
| `PUT /devices/{device_id}/key` | Publish the device's public MLS signing key: `{ "identity_key": "<base64url Ed25519 public key>" }` → `200 { "device_id", "device_key_id", "identity_key" }` (`dkey_...` is minted/reused by the home server). |
| `PUT /devices/{device_id}/key-packages` | Publish opaque MLS KeyPackages: `{ "key_packages": ["<base64url>", ...], "last_resort_key_package"?: "<base64url>" }` → `204` |
| `PUT /devices/{device_id}/certificate` | Publish the identity-key cross-signature certificate for the device: `{ "identity_cert": { ... } }` → `204` |
| `GET /e2ee/users/{handle}` | Device list with `device_key_id`, `identity_key`, `identity_cert`, `key_package_count`, `last_resort_available` (does NOT return or consume KeyPackages). |
| `POST /e2ee/users/{handle}/key-packages/claim` | Claim one-time KeyPackage(s): `{ "device_id", "count"?: 1, "claim_id"?: "clm_..." }` → `200 { "claim_id", "device_id", "key_packages": [...], "last_resort": false }`. Idempotent per `claim_id`; `404 key_packages_unavailable` if none. |
| `POST /e2ee/envelopes` | Send an encrypted envelope to its sequencer (Idempotency-Key required): `{ "conversation_id", "sequencer", "sender_device_id", "recipients", "epoch", "content_type", "ciphertext" }` → `202 { "envelope_id", "sequencer", "envelope_seq" }` |
| `GET /e2ee/envelopes?since={cursor}&limit={n}` | Pull accepted inbound envelopes from the caller's mailbox: `{ "envelopes": [...], "next_cursor": "..." }` |
| `POST /e2ee/envelopes/ack` | Acknowledge envelopes for the session's device: `{ "envelope_ids": [...] }` → `204` |
| `GET /e2ee/requests` | List quarantined DM requests (when `dm_policy = "requests"`): `{ "requests": [{ "handle", "sender_server", "envelope_count", "first_received_at" }] }` |
| `POST /e2ee/requests/{handle}/accept` | Move that sender's quarantined envelopes to the mailbox and allowlist the peer → `204` |
| `POST /e2ee/requests/{handle}/reject` | Delete quarantined envelopes and block the peer → `204` |
| `POST /e2ee/peers/{handle}/block` | Block future envelopes from a peer (server rejects with `dm_blocked`) → `204` |
| `DELETE /e2ee/peers/{handle}/block` | Unblock a peer → `204` |

## 10. Gateway

Real-time events, channel subscriptions, typing, and read-state sync use the WebSocket gateway at `wss://<server>/gateway/v1`. See [06-gateway.md](06-gateway.md).

## 11. OAuth 2.0 Third-Party Applications

External clients and integrations can connect to a user's Linoa account through OAuth 2.0 Authorization Code + PKCE. Sessions created this way are scoped bearer tokens rather than first-party login sessions: they are tied to a device created for the app, can be listed and revoked by the user, and cannot call account-security, server-administration, bot-management, or OAuth-management routes.

Servers advertise support with the `oauth.pkce` feature flag ([09-versioning-and-extensions.md](09-versioning-and-extensions.md) §3).

### 11.1 Scopes

| Scope | Allows |
|---|---|
| `profile` | Read user profiles (`GET /users/*`, including `/users/@me`). |
| `read` | Read communities, channels, messages, members, search, bookmarks, notification preferences, and other non-security GET endpoints. |
| `write` | Perform mutations: send/edit/delete messages, reactions, read state, bookmarks, profile changes, community/channel/member operations allowed by the user's permissions. |
| `gateway` | Connect to the WebSocket gateway ([06-gateway.md](06-gateway.md)) as the app device. |
| `e2ee` | Use E2EE endpoints: `/e2ee/*`, `PUT /users/@me/identity-key`, and device key/key-package/certificate endpoints. |

Scope enforcement rules:

- OAuth tokens MUST NOT access `/api/v1/auth/*`, `/api/v1/server/*`, `/api/v1/bots/*`, or `/api/v1/oauth/*`, and MUST NOT call `DELETE /users/@me` or `DELETE /devices/*`. These require a first-party session.
- `GET`/`HEAD` on `/users/*` requires `profile` or `read` (except `/users/@me/notification-prefs`, which requires `read`). Other `GET`/`HEAD` requests require `read`. All other methods require `write`.
- E2EE routes and device key endpoints require `e2ee`.
- Gateway connections require `gateway`.
- Insufficient scope returns `403 insufficient_scope` using the normal API error shape.

### 11.2 App Management (first-party session)

Apps are owned by the user who registers them. Redirect URIs MUST be exact-match registered values, at most 5 per app, using `https`, loopback `http` (`localhost`, `127.0.0.1`, `::1`), or `linoa://`; fragments and userinfo are rejected. PKCE with `S256` is mandatory for every app.

| Method & Path | Request / Response |
|---|---|
| `GET /oauth/apps` | `200 { "apps": [{ "app_id", "name", "description", "client_id", "client_type", "redirect_uris", "scopes", "created_at" }] }` |
| `POST /oauth/apps` | `{ "name", "description"?, "redirect_uris": [...], "scopes"?: [...], "client_type"?: "public" or "confidential" }` → `201 { "app": {...}, "client_secret": "csec_..." or null }`. The secret is returned once for confidential clients; public clients use PKCE only. Omitted/empty `scopes` means all supported scopes. |
| `DELETE /oauth/apps/{app_id}` | `204`. Revokes the app, all of its tokens and app devices, removes its KeyPackages, and discards pending authorization codes. |
| `GET /oauth/connected` | `200 { "connections": [{ "token_id", "app_id", "name", "description", "client_id", "scopes", "created_at", "expires_at", "last_used_at"? }] }` |
| `DELETE /oauth/connected/{token_id}` | `204`. Revokes the token pair and its app device, removes its KeyPackages, and revokes sessions for that device. |

### 11.3 Authorization Code Flow

1. The external app generates a PKCE `code_verifier` (43–128 chars from `[A-Za-z0-9._~-]`) and `code_challenge = base64url(SHA-256(verifier))` (43 base64url chars), then opens the user's browser at:

```
https://<server>/oauth/authorize?
  response_type=code&client_id=...&redirect_uri=...&scope=profile+read&
  state=...&code_challenge=...&code_challenge_method=S256
```

2. If not signed in, the Linoa web client signs the user in and shows a consent screen. `GET /oauth/authorize` (auth) validates the request and returns:

```json
{
  "app": { "app_id": "app_...", "name": "...", "description": "...", "client_id": "cid_...", "client_type": "public", "owner_handle": "alice@server-a.example" },
  "redirect_uri": "https://app.example/callback",
  "scopes": ["profile", "read"],
  "scope_descriptions": { "profile": "...", "read": "..." },
  "scope": "profile read",
  "state": "...",
  "requested_by": "alice@server-a.example"
}
```

   Requested scopes default to the app's registered scopes when `scope` is omitted, and MUST be a subset of the app's registered scopes. An unregistered `redirect_uri`, revoked/unknown `client_id`, unsupported scope, missing PKCE, or non-`S256` method yields `400 invalid_request` before any consent UI or redirect.

3. `POST /oauth/authorize` (auth) with the same fields plus `"decision": "approve" | "deny"`:

- Approve: `200 { "redirect_url": "<redirect_uri>?code=<single-use code>&state=<state>" }`. The code expires in 5 minutes and is consumed atomically on first exchange.
- Deny: `200 { "redirect_url": "<redirect_uri>?error=access_denied&error_description=...&state=<state>" }`.

4. The app exchanges the code at `POST /oauth/token` (`application/x-www-form-urlencoded` or JSON; `client_id`/`client_secret` may also be supplied via HTTP Basic):

```json
{
  "grant_type": "authorization_code",
  "code": "...",
  "redirect_uri": "https://app.example/callback",
  "client_id": "cid_...",
  "client_secret": "csec_...",
  "code_verifier": "..."
}
```

   Success (`200`, `Cache-Control: no-store`):

```json
{
  "access_token": "...",
  "token_type": "Bearer",
  "expires_in": 3600,
  "refresh_token": "...",
  "scope": "profile read",
  "app_id": "app_..."
}
```

   Access tokens last 1 hour; refresh tokens last 30 days. Each successful authorization creates a device named `App: <app name>` for the app.

5. Refresh with `grant_type=refresh_token` and the current `refresh_token` (plus client authentication). Tokens rotate on every refresh; replaying a previously used refresh token revokes the token family and its app device, returning `400 invalid_grant`.

6. Revoke a token with `POST /oauth/revoke` (`token` = access or refresh token, optional `client_id`). The endpoint returns `200` even for unknown tokens; when `client_id` is supplied and does not match the token's app, it returns `400 invalid_client`.

Token/revoke endpoint errors use the OAuth error shape `{ "error": "...", "error_description": "..." }` with `invalid_request` (`400`), `invalid_client` (`401`), `invalid_grant` (`400`), `unsupported_grant_type` (`400`), or `server_error` (`500`). The token and revoke endpoints are public and MUST NOT require a Linoa session.

### 11.4 Client Behavior

- The consent screen MUST clearly show the app name, developer handle (when available), destination host, and every requested scope with a human-readable description before the user approves.
- Users can review and revoke connected apps from the client's Apps & integrations screen (Connected apps), and revoke an app's access immediately.
- Tokens MUST be stored by third-party clients using platform-appropriate secure storage; access tokens are bearer credentials and MUST only be sent over HTTPS (loopback development excepted).

## 12. Reserved (Not in v0.2)

- Bot command execution engines and federated command discovery (bot accounts and client slash-command registration/autocomplete are implemented as extensions; see §4.14 and §4.15).
- Separate container threads (the reference implementation uses reply-based thread views as an extension).
- Rich presence and federated typing.
- Community archive (distinct from deletion).
- Account migration between home servers.
