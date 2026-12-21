# 02 — Events and Community State

A Linoa community is an **append-only event log**. Every change to community state — messages, edits, reactions, membership, channels, roles, settings — is an immutable event finalized and authority-signed by the host. State is derived by applying events in `seq` order.

## 1. Event Envelope

```json
{
  "event_id": "evt_01JCKZ8Q4M2X9R7T3V5W6Y8B6H",
  "community_id": "com_01JCKZ8Q4M2X9R7T3V5W6Y8B3E",
  "seq": 42,
  "type": "message.created",
  "actor": "bob@server-b.example",
  "origin_server": "server-b.example",
  "origin_epoch": "ep_01JCKZ8Q4M2X9R7T3V5W6Y8BEV",
  "origin_seq": 57,
  "channel_id": "chn_01JCKZ8Q4M2X9R7T3V5W6Y8B4F",
  "created_at": "2026-12-17T12:00:00.000Z",
  "payload": {
    "content": "Hello from Server B!",
    "reply_to": null,
    "attachments": [],
    "mentions": [],
    "mention_roles": [],
    "mention_everyone": false
  },
  "payload_sha256": "6f0a4e3e7e5f1e2b7b1c9d0a8f6e5d4c3b2a1908f7e6d5c4b3a291807f6e5d4c",
  "origin_signature": {
    "signer": "server-b.example",
    "key_id": "key_01JCKZ8Q4M2X9R7T3V5W6Y8BDT",
    "alg": "ed25519",
    "value": "<base64url-ed25519-signature>"
  },
  "signatures": [
    {
      "role": "authority",
      "signer": "server-a.example",
      "key_id": "key_01JCKZ8Q4M2X9R7T3V5W6Y8BDR",
      "alg": "ed25519",
      "value": "<base64url-ed25519-signature>"
    }
  ]
}
```

| Field | Type | Description |
|---|---|---|
| `event_id` | string `evt_<ULID>` | Globally unique event ID, minted by the host. For `message.created`, this is also the message ID. |
| `community_id` | string `com_<ULID>` | Community this event belongs to. |
| `seq` | integer ≥ 1 | Host-assigned position in the community log. Contiguous: starts at 1 and increments by exactly 1 per accepted event. |
| `type` | string | Event type (§5). `redacted` is reserved and MUST NOT be used for canonical events. |
| `actor` | handle | The user on whose behalf the event occurs. `system@<host>` is reserved for host-policy actions. |
| `origin_server` | server name | The server that originated the event: the actor's home server, or the authority host for host-originated events. |
| `origin_epoch` | string `ep_<ULID>` | Identifies the origin server's `origin_seq` counter namespace (§3.2). |
| `origin_seq` | integer ≥ 1 | Strictly increasing within `(origin_server, origin_epoch)`, assigned by the origin server. |
| `channel_id` | string `chn_<ULID>` \| null | Present for channel-scoped events; omitted or `null` for community-scoped events. |
| `created_at` | RFC 3339 UTC, ms precision | Time the origin server first accepted the candidate event. Ordering MUST use `seq`, not `created_at`. |
| `payload` | object | Type-specific body (§5), or exactly `{"redacted": true}` after redaction (§4). |
| `payload_sha256` | string, 64 lowercase hex | SHA-256 of the JCS canonicalization (RFC 8785) of the **original, unredacted payload**. Committed to by the signatures. |
| `origin_signature` | signature object | Signature by `origin_server` over the origin core (§2.2). REQUIRED on every canonical event. |
| `actor_signature` | signature object, optional | Signature by the actor's registered identity key over the actor core (§2.3). Reserved/optional in v0.2; verified when present. |
| `causality` | object | **Reserved.** Not emitted in v0.2. Reserved for future replicated authority. Peers MUST ignore it if present. |
| `signatures` | array | Authority (and future replica) signatures over the authority core (§2.4). v0.2 host mode: exactly one entry with `role: "authority"` and `signer = authority.host`. |

Unknown top-level fields MUST be ignored by receivers and preserved when relaying stored events verbatim.

## 2. Canonical Form and Signatures

Signatures commit to the **payload hash**, never to the payload bytes directly. This is what makes verifiable redaction (§4) possible: replacing the payload with the redaction marker leaves `payload_sha256` and all signatures intact.

Three signature roles exist. All use **Ed25519**, with signatures encoded as base64url without padding. Signature inputs are the **JCS canonicalization (RFC 8785)** of the stated object, encoded as UTF-8. In all cores, `channel_id` MUST be present and normalized to `null` when the event is community-scoped.

### 2.1 Signature Object Shapes

```json
{
  "signer": "server-b.example",
  "key_id": "key_01...",
  "alg": "ed25519",
  "value": "<base64url>"
}
```

Authority entries in `signatures[]` additionally carry `"role": "authority"` (future replicated mode may add other roles such as `"replica"`).

### 2.2 Origin Signature (`origin_signature`)

Made by the **origin server** (the actor's home server, or the host for host-originated events) when the candidate event is created. Signed object:

```json
{
  "kind": "linoa.origin_signature.v1",
  "type": "message.created",
  "actor": "bob@server-b.example",
  "origin_server": "server-b.example",
  "origin_epoch": "ep_01...",
  "origin_seq": 57,
  "channel_id": "chn_01...",
  "created_at": "2026-12-17T12:00:00.000Z",
  "payload_sha256": "<64 hex>"
}
```

- `origin_signature.signer` MUST equal `origin_server`; its `key_id` identifies a key in that server's descriptor history.
- The host MUST verify `origin_signature` and that `payload_sha256 == SHA-256(JCS(payload))` before accepting a submission ([04-federation-api.md](04-federation-api.md) §5).
- **Anti-fabrication**: for **content events** (`message.created`, `message.edited`, `reaction.added`, `reaction.removed`, and author-issued `message.deleted`), the host MUST require that `origin_server` equals the server part of `actor` and that `origin_signature.signer` equals `origin_server`. A host therefore cannot fabricate content attributed to a remote user without that user's home server key. Host-originated moderation/policy `message.deleted` events (actor is a host-local moderator or `system@<host>`) have `origin_server = host`.
- For **authority events** (`community.*`, `channel.*`, `role.*`, `member.*`), the host normally originates the event itself (`origin_server = host`, `origin_signature` by host), possibly with a remote user as `actor` (e.g., `member.joined`, or a remote moderator's action). If a remote actor's home server submits such a candidate event, the host validates permissions and adds the authority signature; `origin_server` is then that home server and `origin_signature` its signature.

### 2.3 Actor Signature (`actor_signature`, optional)

If the actor has registered an identity key ([08-e2ee.md](08-e2ee.md) §4), the client SHOULD sign content events with it and home servers SHOULD forward the signature. The signed object commits to the client-known event intent so a client can sign *before* submitting; server-assigned ordering fields (`event_id`, `community_id`, `seq`, `origin_server`, `origin_epoch`, `origin_seq`, `created_at`) are deliberately excluded:

```json
{
  "kind": "linoa.actor_signature.v1",
  "type": "message.created",
  "actor": "bob@server-b.example",
  "channel_id": "chn_01...",
  "payload_sha256": "<64 hex>"
}
```

- `channel_id` binds the signature to the channel (and therefore to the community); content events are always channel-scoped. `payload_sha256` binds it to the exact content, so later edits or different payloads cannot reuse the signature.
- `actor_signature.key_id` MUST match the actor's currently registered identity key (`ikey_...`). Shape: `{ "key_id": "ikey_...", "alg": "ed25519", "value": "<base64url>" }` (no `signer` member; the key ID identifies the actor's identity key).
- When present, the home server and host MUST verify it; the host preserves it in the canonical event. When absent, `actor_signature` in the signed authority core is `null`.
- The authority signature still binds the complete canonical event, including `origin_signature` and `actor_signature`; receivers verify the actor signature against the canonical event's `type`, `actor`, `channel_id`, and `payload_sha256`.
- Only content events (`message.created`, `message.edited`, `message.deleted`, `reaction.added`, `reaction.removed`) may carry `actor_signature`.
- v0.2 keeps this OPTIONAL; deployments MAY require it for users that have published an identity key.

### 2.4 Authority Signature (`signatures[]`, role `authority`)

Made by the community's authority host after validation, finalization (`event_id`, `seq`, `community_id`), and assembly of the canonical event. Signed object:

```json
{
  "kind": "linoa.event_signature.v1",
  "event_id": "evt_01...",
  "community_id": "com_01...",
  "seq": 42,
  "type": "message.created",
  "actor": "bob@server-b.example",
  "origin_server": "server-b.example",
  "origin_epoch": "ep_01...",
  "origin_seq": 57,
  "channel_id": "chn_01...",
  "created_at": "2026-12-17T12:00:00.000Z",
  "payload_sha256": "<64 hex>",
  "origin_signature": { "signer": "...", "key_id": "...", "alg": "ed25519", "value": "..." },
  "actor_signature": null
}
```

- In v0.2 host mode, `signatures[]` MUST contain exactly one entry with `role: "authority"`, and its `signer` MUST equal `authority.host`.
- The signed core binds `origin_signature` and `actor_signature`, so the authority attests to the complete event frame.

### 2.5 Event Verification Procedure

A receiver (participant server or client) validates a canonical event as follows:

1. **Envelope/type checks**: ID formats, `channel_id` presence rules, payload size/shape.
2. **Payload integrity or redaction**:
   - Compute `SHA-256(JCS(payload))`. If it equals `payload_sha256`, the payload is authentic (present).
   - Else, if `payload` is exactly `{"redacted": true}`, the event is a validly **redacted** event; content is unavailable.
   - Otherwise reject the event (payload tampered or invalid).
3. **Authority signature**: verify the `authority` entry over the authority core (§2.4) using the authority host's key from its descriptor key history (§3.3 of [03-authentication.md](03-authentication.md)), checking validity windows/revocation.
4. **Origin signature**: verify `origin_signature` over the origin core (§2.2) using `origin_server`'s descriptor key history; check `origin_signature.signer == origin_server`.
   - Peers SHOULD cache descriptors/key histories of origin servers they encounter. If `origin_server` is unreachable and no trusted key is cached, the participant MAY store the event as **origin-unverified** (authority-signed) and retry verification later; clients MUST NOT present such an event as origin-verified. Hosts MUST always verify origin signatures at acceptance time.
5. **Actor signature**: if `actor_signature` is present, fetch/validate the actor's identity key and verify it over the actor core (§2.3); reject if invalid.
6. **Actor/origin class rules** of §2.2 (host enforces at acceptance; participants/clients MAY rely on the host's authority signature for class checks but SHOULD verify `origin_signature` for anti-fabrication).

## 3. Ordering, Sequencing, and Origin Epochs

1. `seq` is scoped to a community and starts at `1`. The first event (`community.created`) has `seq: 1`.
2. The host assigns `seq` and `event_id` atomically with appending the event. No event is visible at a given `seq` to one peer and a different event at the same `seq` to another.
3. Requests that result in a no-op MUST NOT consume a `seq` number.
4. Events are ordered by `seq` everywhere. `created_at` is informational.
5. **Visibility stubs**: per-recipient streams preserve contiguous `seq` using redacted stubs ([04-federation-api.md](04-federation-api.md) §3, [06-gateway.md](06-gateway.md)). Stubs have the shape `{"community_id", "seq", "type": "redacted"}` and occupy a sequence position without revealing or containing an event.
6. **Origin submission identity**: `(origin_server, origin_epoch, origin_seq)` uniquely identifies a candidate submission. The origin server persists its current `origin_epoch` and a monotonically increasing `origin_seq` counter.
   - On **backup restore** where the counter may have rewound, the first conflicting submission yields `409 origin_seq_conflict` from the host; the origin server MUST then generate a new `origin_epoch`, reset `origin_seq` to 1, persist both, and retry its pending submissions under the new epoch ([07-sync-and-offline.md](07-sync-and-offline.md) §4.2). Operators restoring backups SHOULD rotate the epoch proactively.
   - Hosts MUST retain the dedupe mapping for `(origin_server, origin_epoch, origin_seq)` for at least **90 days** after the epoch's last submission (and for the entire time the epoch is active), independent of `history_floor_seq`.

## 4. Deletion and Verifiable Redaction

Message content must be removable from replicas and backfills without breaking signatures.

### 4.1 Redaction Rules

When `message.deleted` (target `T`, the `message.created` event ID) is applied, the host and every participant server MUST:

1. Replace the `payload` of the target `message.created` event **and of every `message.edited` event whose `target_event_id == T`** with exactly `{"redacted": true}`. Keep `payload_sha256`, `origin_signature`, `actor_signature`, `signatures`, and all envelope fields unchanged. Both signatures remain verifiable because they commit to `payload_sha256` (§2.5).
2. Delete attachment blobs referenced by the target message from their storage (host storage, participant caches, home-server media caches) unless the same `attachment_id` is referenced by another live message (implementations SHOULD make attachments single-use). Subsequent `GET` of a deleted attachment returns `404`.
3. Never serve the original content again, including in pull/backfill responses.

- The `message.deleted` event itself carries no sensitive content and is not redacted.
- `message.edited` and `message.deleted` submissions targeting an already-deleted message are rejected (`409`). Deletion is terminal.
- **Host-policy erasure**: an operator may need to erase a message without a member moderator (e.g., legal/GDPR request). The host MAY emit `message.deleted` with `actor = system@<host>`, `origin_server = host` (origin-signed by the host), which triggers the same redaction on all replicas.
- **Verification of redacted events**: verifiers accept `{"redacted": true}` as a redacted marker and validate signatures over `payload_sha256`. Any other payload that does not hash to `payload_sha256` is invalid. Redaction is therefore verifiable as "content withheld, hash committed"; an attacker cannot substitute different content because that would require a SHA-256 collision.
- A redacted `message.created` materializes as an unavailable/deleted message. A redacted `message.edited` is ignored for state (it only exists for deleted messages).
- Deletion causes redaction but cannot retract copies already read by users or stored in backups; hosts SHOULD document backup retention and purge backups on a schedule consistent with their erasure policy.

## 5. Event Types (v0.2)

### 5.1 Community and Channels

| Type | Scope | Authorized actor | Payload |
|---|---|---|---|
| `community.created` | community | Creator (first member, becomes owner) | §5.1.1 |
| `community.updated` | community | `manage_community` (owner-only for `owner` change) | `{ "changes": { "name"?, "description"?, "icon"?, "visibility"?, "join_policy"?, "owner"? } }` |
| `community.deleted` | community | Owner (or `system@<host>`) | `{}` |
| `community.authority_changed` | community | Old authority host (with new host `accept_signature`) | §5.1.2 |
| `channel.created` | channel | `manage_channels` | `{ "channel": Channel }` |
| `channel.updated` | channel | `manage_channels` | `{ "changes": { "name"?, "topic"?, "category"?, "position"?, "visibility"?, "allowed_roles"?, "overrides"? } }` |
| `channel.deleted` | channel | `manage_channels` | `{}` |

- `community.created` MUST be `seq: 1`. Descriptor fields derive from it and the host: `owner = actor`, `authority = { "mode": "host", "host": origin_server, "replicas": [] }`, and `@everyone` role is created implicitly (no `role.created` event for it).
- `community.updated` with `changes.owner` performs ownership transfer: actor MUST be the current owner and the new owner MUST be an active member. `icon` is a MediaRef or `null` (uploaded via the community attachment pipeline).
- `community.deleted` is terminal: the host MUST reject all further events for the community, stop federation delivery, and participants MUST mark the community deleted and stop serving it. `system@<host>` is permitted when a host operator removes a community under policy.
- **Channel/role IDs**: for `channel.created`/`role.created` candidate submissions, the payload carries a candidate `channel_id`/`role_id`; the host validates uniqueness and MAY replace it with a host-minted ID. The canonical event always contains authoritative IDs.

#### 5.1.1 `community.created` Payload

```json
{
  "name": "Gaming",
  "description": "A federated gaming community",
  "visibility": "public",
  "join_policy": "open"
}
```

#### 5.1.2 `community.authority_changed` Payload

```json
{
  "new_authority": { "mode": "host", "host": "server-b.example", "replicas": [] },
  "last_seq_before": 499,
  "last_event_id_before": "evt_01JCKZ8Q4M2X9R7T3V5W6Y8B6H",
  "accept_signature": {
    "signer": "server-b.example",
    "key_id": "key_01JCKZ8Q4M2X9R7T3V5W6Y8BDU",
    "alg": "ed25519",
    "value": "<signature by the new host>"
  }
}
```

- `last_seq_before` is the `seq` of the final event before the migration; the `community.authority_changed` event itself has `seq = last_seq_before + 1` and is the last event signed by the old host.
- `accept_signature` is the new host's Ed25519 signature over the JCS of:

```json
{
  "kind": "linoa.authority_accept.v1",
  "community_id": "com_01...",
  "from_host": "server-a.example",
  "new_host": "server-b.example",
  "last_seq_before": 499,
  "last_event_id_before": "evt_01..."
}
```

- After this event, the new host becomes the sole authority and continues at `seq = last_seq_before + 2`. See [04-federation-api.md](04-federation-api.md) §12 for the full migration procedure.

### 5.2 Roles

| Type | Scope | Authorized actor | Payload |
|---|---|---|---|
| `role.created` | community | `manage_roles` (hierarchy rules §7.2) | `{ "role": Role }` |
| `role.updated` | community | `manage_roles` (hierarchy rules §7.2) | `{ "role_id": "rol_...", "changes": { "name"?, "color"?, "position"?, "permissions"?, "mentionable"? } }` |
| `role.deleted` | community | `manage_roles` (hierarchy rules §7.2) | `{ "role_id": "rol_..." }` |

The `@everyone` role (`community.everyone_role_id`) cannot be deleted, its position is fixed at 0, and only the owner may update it.

### 5.3 Membership and Profile

| Type | Scope | Authorized actor | Payload |
|---|---|---|---|
| `member.joined` | community | Joining user (host-originated after policy/approval) | `{ "user": "bob@server-b.example", "profile": Profile, "via": "open" \| "invite" \| "approval" }` |
| `member.left` | community | Leaving user | `{ "user": "bob@server-b.example" }` (`user` = `actor`) |
| `member.kicked` | community | `moderate_members` + hierarchy | `{ "user": "bob@server-b.example", "reason": null }` |
| `member.banned` | community | `moderate_members` + hierarchy | `{ "user": "bob@server-b.example", "reason": null }` |
| `member.unbanned` | community | `moderate_members` + hierarchy | `{ "user": "bob@server-b.example" }` |
| `member.roles_updated` | community | `manage_roles` + hierarchy | `{ "user": "bob@server-b.example", "roles": ["rol_..."] }` |
| `member.timed_out` | community | `moderate_members` + hierarchy | `{ "user": "bob@server-b.example", "until": "2026-12-17T13:00:00.000Z" \| null, "reason": null }` |
| `member.profile_updated` | community | The user themself (origin-signed by home server) | `{ "user": "bob@server-b.example", "profile": Profile }` |

Rules:

- `Profile` is `{ "display_name": "Bob", "avatar": null | MediaRef }`.
- `member.joined` is emitted by the host only after the join policy is satisfied ([04-federation-api.md](04-federation-api.md) §4). Remote home servers use the profile snapshot.
- `member.roles_updated.roles` is the complete replacement set of assigned role IDs, excluding `everyone_role_id`. Every listed role MUST exist in the community. The host validates hierarchy and no-escalation rules (§7.2).
- A banned user cannot rejoin until `member.unbanned`; unban does not re-add membership.
- The owner cannot be kicked, banned, or timed out.
- **Timeout (`member.timed_out`)**: while `now < until`, the host rejects submissions from that user for `message.created`, `message.edited`, `reaction.added`, and `reaction.removed` with `403 timed_out`. `until: null` clears the timeout early; otherwise it lapses automatically at `until` with no additional event. Authors may still delete their own messages.
- **Profile updates (`member.profile_updated`)**: the user's home server pushes profile changes (display name, avatar) by submitting this event to every host where the user is a member; the host accepts only when `actor == payload.user` and origin-signed by the actor's home server. This keeps member lists current across servers in addition to the actor profile endpoint.
- Home servers of remote users MUST honor `member.kicked` and `member.banned` by revoking local access immediately.

### 5.4 Messages and Reactions

| Type | Scope | Authorized actor | Payload |
|---|---|---|---|
| `message.created` | channel | `send_messages` on a visible channel, not timed out | §5.4.1 |
| `message.edited` | channel | Original author only, not timed out | `{ "target_event_id": "evt_...", "content": "edited text" }` |
| `message.deleted` | channel | Original author, `manage_messages` (+ hierarchy), or host `system@<host>` | `{ "target_event_id": "evt_..." }` |
| `reaction.added` | channel | `add_reactions` on a visible channel, not timed out | `{ "target_event_id": "evt_...", "emoji": "🔥" }` |
| `reaction.removed` | channel | Author of the reaction, not timed out | `{ "target_event_id": "evt_...", "emoji": "🔥" }` |

#### 5.4.1 `message.created` Payload

```json
{
  "content": "Hello from Server B!",
  "reply_to": null,
  "attachments": [],
  "mentions": [],
  "mention_roles": [],
  "mention_everyone": false
}
```

| Field | Rules |
|---|---|
| `content` | UTF-8 string, at most `limits.max_message_chars` characters. MAY be empty only if `attachments` is non-empty. Treated as plain text in v0.2; clients MUST NOT render it as raw HTML. |
| `reply_to` | Optional `evt_` ID of a `message.created` event in the same channel. |
| `attachments` | Optional array (≤ `limits.max_attachments_per_message`) of attachment metadata §5.4.2. Requires `attach_files`. |
| `mentions` | Optional array of user handles (≤ 25). Handles need not be community members. |
| `mention_roles` | Optional array of role IDs (≤ 25). Each role MUST exist and have `mentionable: true` (or the actor holds `manage_roles`); otherwise the submission is rejected (`400 invalid_request`). |
| `mention_everyone` | Optional boolean (default `false`). `true` requires the `mention_everyone` permission. |

#### 5.4.2 Attachment Metadata

```json
{
  "attachment_id": "att_01JCKZ8Q4M2X9R7T3V5W6Y8B7J",
  "filename": "screenshot.png",
  "content_type": "image/png",
  "size_bytes": 20480,
  "sha256": "9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08"
}
```

`sha256` is lowercase hexadecimal. The host verifies that each referenced attachment was registered and uploaded for this community by a server authorized to act for the actor ([04-federation-api.md](04-federation-api.md) §7) and that metadata matches.

#### 5.4.3 Message Rules

- `message.edited` / `message.deleted` / reactions MUST reference a `message.created` (or its current state) in the same channel.
- Editing or deleting an already deleted message is rejected (`409` on submission; clients ignore). Deletion is terminal and triggers redaction (§4).
- Multiple edits are allowed; the latest edit in `seq` order wins. The message retains its original `event_id`.
- Reactions use set semantics keyed by `(target_event_id, actor, emoji)`. Duplicates/no-ops produce no event and return `event: null`.
- `emoji` is a single Unicode emoji grapheme cluster (≤ 64 bytes UTF-8). Custom emoji are not supported in v0.2.
- Typing indicators, presence, and read state are **not** events.

## 6. Objects

### 6.1 MediaRef

```json
{
  "attachment_id": "att_01JCKZ8Q4M2X9R7T3V5W6Y8B7J",
  "content_type": "image/png",
  "size_bytes": 20480,
  "sha256": "9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08"
}
```

Used for user avatars (`image/png`, `image/jpeg`, `image/webp`, ≤ 2 MiB) and community icons (same constraints). Served only through Linoa media endpoints with safe headers; never as external URLs.

### 6.2 Channel

```json
{
  "channel_id": "chn_01JCKZ8Q4M2X9R7T3V5W6Y8B4F",
  "name": "general",
  "topic": null,
  "category": null,
  "position": 0,
  "visibility": "public",
  "allowed_roles": [],
  "overrides": [
    { "role_id": "rol_01JCKZ8Q4M2X9R7T3V5W6Y8B5G", "allow": [], "deny": ["send_messages"] }
  ]
}
```

- `name`: 1–64 characters, no leading/trailing whitespace.
- `visibility`: `"public"` (visible to all members) or `"restricted"` (visible only to the community owner, holders of `manage_channels`, and members holding at least one role listed in `allowed_roles`).
- `allowed_roles`: role IDs allowed to view a restricted channel. Overrides do not grant or remove channel visibility.
- `overrides`: optional array of per-role permission adjustments. Each entry targets one `role_id`; `allow` and `deny` may contain only channel-scoped permissions: `send_messages`, `attach_files`, `add_reactions`, `manage_messages`. At most one override per role.
- `position`: non-negative integer used for client-side ordering.

**Channel permission computation** for actor `u` on channel `c`:

1. If `u` is the owner → all permissions.
2. Otherwise, for each role `r` held by `u` (including `@everyone`), compute contribution:
   `contrib(r) = (permissions(r) ∪ allow(override_c(r))) \ deny(override_c(r))`
   where a missing override contributes empty allow/deny.
3. `effective(u, c) = ∪ contrib(r)` over all held roles.
4. View access is separate: `can_view(u, c)` is true iff `c.visibility == "public"`, or `u` is owner, or `u` holds `manage_channels`, or `c.allowed_roles` intersects `u`'s roles.

### 6.3 Role

```json
{
  "role_id": "rol_01JCKZ8Q4M2X9R7T3V5W6Y8B5G",
  "name": "Moderator",
  "color": "#ff8800",
  "position": 2,
  "permissions": ["moderate_members", "manage_messages"],
  "mentionable": true
}
```

- `color`: `#RRGGBB` or `null`.
- `position`: non-negative integer; higher = more senior. The `@everyone` role has `position: 0`. Positions determine hierarchy enforcement (§7.2) and display order.
- `permissions`: array of permission names from §7.
- `mentionable`: whether members may include this role in `mention_roles`.

### 6.4 Member (API projection)

```json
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
```

## 7. Permissions and Role Hierarchy

### 7.1 Permission Catalog

| Permission | Grants |
|---|---|
| `manage_community` | Edit community settings (`community.updated`, except ownership transfer) |
| `manage_channels` | Create, update, delete channels; view restricted channels |
| `manage_roles` | Create, update, delete roles; assign roles to members (subject to hierarchy §7.2) |
| `moderate_members` | Kick, ban, unban, and time out members (subject to hierarchy §7.2) |
| `manage_join_requests` | Approve or deny pending join requests |
| `manage_messages` | Delete messages authored by lower-ranked members (subject to hierarchy §7.2) |
| `create_invites` | Create and revoke invites |
| `send_messages` | Submit `message.created` |
| `attach_files` | Include attachments in `message.created` |
| `add_reactions` | Submit `reaction.added` / `reaction.removed` |
| `mention_everyone` | Set `mention_everyone: true` in a message |

Community-wide permissions for actor `u`: owner → all; otherwise union of permissions of `@everyone` and all roles assigned to `u`. Channel-scoped permissions use the channel computation in §6.2.

`@everyone` default permissions: `["send_messages", "attach_files", "add_reactions"]`. Unknown permission strings MUST be ignored when evaluating permissions and preserved when storing.

### 7.2 Role Hierarchy and Anti-Escalation Rules

Let **rank(u)** be the maximum `position` among `u`'s assigned roles (0 if none), and let the owner have rank greater than every role.

The host MUST enforce all of the following on event acceptance:

1. **Role management (`manage_roles`)**:
   - An actor may create, update, or delete a role only if that role's `position` is **strictly lower** than `rank(actor)` (owner excepted). A new role's `position` must also be strictly lower than `rank(actor)`.
   - An actor may assign or remove roles only if the target role's `position` is **strictly lower** than `rank(actor)`, and the actor may not modify their own assigned roles to gain rank (an actor cannot assign themselves a role with `position >= rank(actor)`).
   - **No privilege escalation**: an actor may not grant a role permissions, nor assign a role, containing any permission the actor does not themselves hold at community level. The resulting permission set must be a subset of the actor's effective community permissions (owner excepted).
   - Only the owner may update the `@everyone` role.
2. **Moderation (`moderate_members`)**:
   - Kick, ban, unban, and timeout affect only targets with `rank(target) < rank(actor)`; the owner can never be moderated.
   - An actor can never moderate themselves with these actions (leaving is separate).
3. **Message management (`manage_messages`)**:
   - An actor may delete another member's message only if `rank(author) < rank(actor)` (owner excepted). Authors may always delete their own messages.
4. The owner implicitly holds all permissions and bypasses hierarchy restrictions.

These rules are part of event validation (§8) and MUST be applied to host-originated and submitted events alike.

## 8. Acceptance Rules (Host Validation)

When the host considers an event (locally produced or submitted by a participant server), it MUST verify:

1. The actor is authenticated to act (local session, or signed submission from the actor's home server with valid `origin_signature`).
2. `payload_sha256` matches the submitted payload, and `origin_signature` is valid (and `actor_signature` if present).
3. For content events, the actor-home/origin constraints of §2.2 hold.
4. The actor is a member (or the event is `community.created` / `member.joined` / `community.authority_changed` by the old host) and is not timed out when content submission is involved.
5. The actor holds the required permission for the event type, target channel, and target member, including all hierarchy and anti-escalation rules in §7.2.
6. The target channel, role, message, or user exists, belongs to the community, and (for messages) is not deleted where the operation requires a live message.
7. The payload conforms to the type's schema and the host's advertised limits, including mention validation (§5.4.1).
8. For channel-scoped events on a restricted channel, the actor can view the channel.
9. The community is not deleted, and (after migration) the host is the current authority.
10. `type` is a supported canonical event type (`redacted` is reserved and rejected as an event type). Unknown/extension types are rejected at submission; see §10.

## 9. History Visibility

- All community members can read all **available** history of every channel they can view, regardless of when they joined. There is no per-member `visible_from_seq` in v0.2.
- The host may limit available history community-wide via `history_floor_seq` (pruning older events). Events below the floor are permanently unavailable; redaction (§4) is separate from pruning.
- Content of channels a user cannot view is never delivered to that user's server (stubs only); a user who gains access later can read the available history of that channel.

## 10. Unknown and Extension Event Types

- Event types not defined in this document MUST be namespaced as `x-<vendor>-<name>` (e.g., `x-linoa-polls-poll.created`) or use a reverse-domain prefix (`com.example.feature`). The type `redacted` is reserved for visibility stubs.
- Participant servers and relays MUST accept, store, and serve unknown event types as part of the log; they MUST NOT reject a batch containing them.
- Clients MUST ignore event types they do not understand without breaking the channel or community view.
- Unknown event types still consume `seq` numbers and MUST carry the same signature/hash fields as any canonical event (hosts validate origin signature and payload hash for them like any other type).
