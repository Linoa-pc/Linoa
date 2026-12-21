# 04 — Federation API

This document defines server-to-server communication for **host-based federation** (v0.2): how a participant (home) server joins its users to a remote community, submits events, receives visibility-filtered event streams, catches up, lazily fetches channel history, exchanges attachments, enforces policy, and how a community migrates to a new host.

All endpoints are under `/federation/v1` on the server named in the request. Every request MUST be authenticated with the server request signature described in [03-authentication.md](03-authentication.md) §2. Requests MUST use HTTPS.

## 1. Conventions

### 1.1 Content Type and Encoding

- Request and response bodies are UTF-8 JSON (`application/json`) unless stated otherwise (attachment/image content is raw bytes).
- Unknown JSON fields MUST be ignored.
- Timestamps are RFC 3339 UTC with millisecond precision unless stated otherwise.

### 1.2 Error Format

All error responses have the body:

```json
{
  "error": {
    "code": "forbidden",
    "message": "Missing permission: send_messages",
    "retry_after_ms": null
  }
}
```

| HTTP | `code` | Meaning |
|---|---|---|
| 301 | `moved` | Community migrated to another host; body includes `moved_to: { community_id, handle, host }` ([01](01-identifiers-and-discovery.md) §5.2). |
| 400 | `invalid_request` | Malformed body, unknown event type, failed validation |
| 400 | `version_unsupported` | No supported protocol version (`Linoa-Version` header or negotiation) |
| 401 | `unauthorized` | Missing/invalid signature, unknown/revoked/out-of-validity key, timestamp outside window, replay |
| 403 | `forbidden` | Caller is authenticated but not allowed to perform this action |
| 403 | `not_member` | Caller's server has no member in the community (pull/submit/leave scope) |
| 403 | `server_blocked` | Caller's server is blocked by host policy (or host blocked by home-server policy) |
| 403 | `user_banned` | The joining user is banned from the community |
| 403 | `invite_required` | Community join policy is `invite` and no invite code was supplied |
| 403 | `invite_invalid` | Invite code is unknown, expired, revoked, or exhausted |
| 403 | `join_denied` | Join request was denied by a moderator |
| 403 | `timed_out` | The actor is timed out and cannot perform this content action |
| 403 | `dm_blocked` | Recipient's DM policy or blocklist rejects the sender (E2EE delivery) |
| 404 | `not_found` | Community, channel, message, user, attachment, or request not found |
| 404 | `key_packages_unavailable` | No KeyPackage is available for the requested device |
| 409 | `conflict` | State conflict (editing/deleting a deleted message, invalid state change) |
| 409 | `origin_seq_conflict` | `(origin_server, origin_epoch, origin_seq)` already used with a different candidate; origin server must rotate its `origin_epoch` |
| 409 | `owner_cannot_leave` | The owner must transfer ownership or delete the community before leaving |
| 413 | `payload_too_large` | Body exceeds advertised or configured limits |
| 429 | `rate_limited` | Rate limit exceeded; honor `Retry-After` / `retry_after_ms` |
| 500 | `internal_error` | Unexpected server error |
| 503 | `host_unavailable` | Temporary unavailability; retry with backoff |

`message` is human-readable and MUST NOT be relied on by automated logic; `code` is normative.

### 1.3 Endpoint Summary

| Method & Path | Purpose | Caller |
|---|---|---|
| `GET /federation/v1/communities/{community_id}` | Community descriptor | Any server |
| `GET /federation/v1/communities/by-handle/{localpart}` | Resolve community by localpart on host | Any server |
| `GET /federation/v1/invites/{code}` | Resolve an invite code to a community preview | Any server |
| `POST /federation/v1/communities/{community_id}/join` | Request membership for a local user | User's home server |
| `GET /federation/v1/communities/{community_id}/join-requests/{request_id}` | Check join request status | Requesting home server |
| `POST /federation/v1/communities/{community_id}/leave` | Remove a local user | User's home server |
| `POST /federation/v1/communities/{community_id}/events` | Submit a candidate event for a local actor | Actor's home server |
| `GET /federation/v1/communities/{community_id}/events?since=` | Pull the visibility-filtered community stream (events + stubs) | Participant server |
| `GET /federation/v1/communities/{community_id}/channels/{channel_id}/events` | Pull history of one channel (audience only) | Participant server |
| `POST /federation/v1/inbox` | Push delivery of events/stubs and notifications | Host server (or any server for notifications) |
| `GET /federation/v1/users/{localpart}` | Public actor profile | Any server |
| `GET /federation/v1/users/{localpart}/avatar` | Actor avatar bytes | Any server |
| `POST /federation/v1/communities/{id}/attachments` | Register attachment metadata | Uploading home server |
| `PUT /federation/v1/communities/{id}/attachments/{attachment_id}/content` | Upload attachment bytes | Uploading home server |
| `GET /federation/v1/communities/{id}/attachments/{attachment_id}` | Download attachment bytes (audience only) | Participant/uploader server |
| `GET /federation/v1/communities/{id}/icon` | Community icon bytes | Any server (rate-limited; see §7.5) |

E2EE federation endpoints (`/users/{localpart}/e2ee`, key-package claims, envelope submit/deliver) are specified in [08-e2ee.md](08-e2ee.md).

## 2. Host-Based Federation Model and Visibility

- The **host server** (`authority.host`) is the single writer and authority for the community: it validates submissions, assigns `seq` and `event_id`, signs canonical events, stores the canonical log, and decides membership.
- A **participant server** is any other server with at least one local user who is a member. It submits events originated by its local users, maintains a replica of the community for its local members, and delivers events to connected clients.

### 2.1 Redacted Stubs

Community sequence numbers are contiguous and every recipient observes every `seq` position. To avoid leaking content of channels a recipient cannot see (or has not subscribed to), such positions are sent as **redacted stubs**:

```json
{ "community_id": "com_01JCKZ8Q4M2X9R7T3V5W6Y8B3E", "seq": 128, "type": "redacted" }
```

- A stub is **not** a canonical event: it has no `event_id`, `actor`, payload, or signature, and it MUST NOT be stored as an event. It occupies a sequence position only.
- Receivers MUST validate that stubs arrive in contiguous sequence order and advance their cursor; they MUST NOT interpret stubs as content or errors.
- `redacted` is a reserved type; canonical events never have this type.

### 2.2 Channel Audience

For a channel `C`, the **audience** is the set of participant servers that have at least one local member who can view `C` (per [02-events.md](02-events.md) §6.2: `public` channels → all members; `restricted` channels → owner, `manage_channels` holders, and holders of roles in `allowed_roles`). The host computes audience from authoritative membership and roles.

### 2.3 Per-Target Streams

For every delivery target server, the host produces a **visibility-filtered stream** in `seq` order:

- Community-scoped events (`community.*`, `role.*`, `member.*`, and channel metadata events `channel.created`/`channel.updated`/`channel.deleted`? — see below) are delivered **in full** to every participant: membership, roles, and channel metadata are needed by all members to compute state. (Channel metadata includes channel names and visibility settings; restricted channel *content* is what is protected. Implementations that consider restricted channel metadata sensitive should note that the channel list is already visible to members in the descriptor; clients hide restricted channels from users without view access.)
- Channel-scoped **content** events (`message.*`, `reaction.*`) for channel `C` are delivered in full if the target server is in `C`'s audience; otherwise a redacted stub is delivered at that `seq`.
- When a server's audience for a channel changes (a local member gains or loses a role), the host applies the new audience to subsequent deliveries. A server that gains access can pull the channel's history via §6.5; a server that loses access MUST stop serving that channel and SHOULD purge its cached content.
- Host storage always holds the full canonical log.

### 2.4 Participant Replica Scope

A participant server maintains:

- all community-scoped events (full),
- channel-scoped events (full) for channels where it currently has audience,
- `last_applied_seq` for the community (advancing over full events and stubs alike),
- outbound submission records, per-channel history caches for local users,
- membership mappings for local users.

A participant server SHOULD lazily fetch a channel's history from the host when a local user first opens it (or when audience is newly gained), rather than eagerly replicating all channels.

## 3. Event Delivery and Stub Handling on Receivers

(Referenced from §2; endpoint details in §6.)

- Inbox deliveries and pull responses contain an `events` array whose items are either canonical events or redacted stubs, ordered by `seq` and representing a contiguous range for the community.
- Participants MUST:
  1. Verify the request signature and that the sender is the community's authority host (or, for full history pulls, the current authority host).
  2. For each item:
     - **stub**: verify `seq == last_applied_seq + 1` (otherwise gap → pull), advance `last_applied_seq`; do not store content.
     - **canonical event**: verify authority signature and origin signature (with the origin-unverified caveat in [02-events.md](02-events.md) §2.5), dedupe by `event_id`, apply only if contiguous (`seq == last_applied_seq + 1`), else buffer and pull the gap.
  3. Never serve channel content to local users who cannot view that channel; never serve channel content for which the server is not in the audience to any remote peer.

## 4. Join Flow (Cross-Server Membership)

This implements the sequence where Bob (whose home is Server B) joins the Gaming community hosted on Server A.

```
Bob (client)        Server B (home)              Server A (host)
    │                    │                            │
    │ POST /communities/{id}/join                      │
    │──────────────────►│                            │
    │                    │ resolve community descriptor │
    │                    │───────────────────────────►│ GET /communities/{id}
    │                    │◄───────────────────────────│ 200 descriptor
    │                    │ signed POST /join          │
    │                    │───────────────────────────►│ policy check
    │                    │◄───────────────────────────│ 200 joined | 202 pending
    │                    │                            │ (member.joined event, seq++)
    │ 200/202 status     │                            │
    │◄───────────────────│                            │
    │                    │ push inbox: member.joined  │
    │                    │◄───────────────────────────│ POST /inbox (Server B)
    │                    │ pull community stream      │
    │                    │───────────────────────────►│ GET /events?since=
    │                    │◄───────────────────────────│ events + stubs (per audience)
```

### 4.1 Step-by-Step

1. **Bob requests to join.** Bob's client calls `POST /api/v1/communities/{community_id}/join` on Server B. Server B resolves the community to the host (Server A) if not cached, and generates a `request_id` (`req_<ULID>`).
2. **Server B authenticates Bob and signs the request.** Server B signs a `POST /federation/v1/communities/{community_id}/join` request with its server key. Server B MUST NOT submit a join for a handle not belonging to it.
3. **Server A checks policy** (§4.3).
4. **Server A approves or defers.** On approval, Server A appends a `member.joined` event (actor = Bob, `via` = `"open"` | `"invite"` | `"approval"`, with Bob's profile snapshot), adds Server B to the delivery targets, and returns `200` with the community descriptor. If approval by a moderator is required, Server A records a pending join request and returns `202`.
5. **Server B and Server A synchronize membership.** Server B stores the membership, begins replicating the community stream (with visibility stubs as needed), and makes the community available to Bob's clients. Server A pushes `member.joined` (and subsequent events/stubs) to Server B's inbox; Server B can also pull from the host.
6. **Bob uses the community from Server B's account.** Bob's identity and home server do not change. All his submissions and reads go through Server B.

### 4.2 `POST /federation/v1/communities/{community_id}/join`

Request body:

```json
{
  "request_id": "req_01JCKZ8Q4M2X9R7T3V5W6Y8BBP",
  "user": {
    "user_id": "usr_01JCKZ8Q4M2X9R7T3V5W6Y8B2D",
    "handle": "bob@server-b.example",
    "profile": {
      "display_name": "Bob",
      "avatar": null
    }
  },
  "invite_code": null,
  "message": null
}
```

- `request_id` is generated by the calling home server. Retries with the same `request_id` and identical content MUST return the same outcome (idempotent). A different body with an existing `request_id` yields `409 conflict`.
- `user.handle`'s server part MUST equal the calling `Linoa-Server`; otherwise `403 forbidden`.
- `invite_code`: required when `join_policy` is `"invite"`.
- `message`: optional short note to moderators for `approval` communities (≤ 500 chars).

Responses:

| Outcome | Status | Body |
|---|---|---|
| Joined immediately | `200` | `{ "status": "joined", "community": <CommunityDescriptor> }` |
| Pending moderation | `202` | `{ "status": "pending", "request_id": "req_..." }` |
| Already a member (retry) | `200` | `{ "status": "joined", "community": <CommunityDescriptor> }` |
| Blocked / banned / invite problem | `403` | Error with `server_blocked`, `user_banned`, `invite_required`, or `invite_invalid` |

The response is returned only after the host has durably recorded the membership (and, when joined, the `member.joined` event). Server B MUST treat `200 joined` as authoritative.

### 4.3 Host Join Policy Checks

In order:

1. Is the calling server blocked by host policy (blocklist, or not on an allowlist when `federation.policy = allowlist`)? → `403 server_blocked`.
2. Is the user banned from the community? → `403 user_banned`.
3. Is the user already a member? → `200 joined` (return current descriptor).
4. Apply `join_policy`:
   - **`open`**: accept immediately, emit `member.joined` with `via: "open"`.
   - **`invite`**: validate `invite_code` exists, belongs to this community, is not revoked, not expired, and has uses remaining (decrement uses atomically). On failure → `403 invite_required` (absent) or `403 invite_invalid`. On success emit `member.joined` with `via: "invite"`.
   - **`approval`**: create (or reuse pending) join request, notify moderators, return `202 pending`. A moderator approves via `POST /api/v1/communities/{id}/join-requests/{request_id}/approve` on the host → host emits `member.joined` with `via: "approval"` and sends a `join.approved` notification to Server B's inbox; or denies → request marked denied and a `join.denied` notification is sent.

### 4.4 Join Request Status

`GET /federation/v1/communities/{community_id}/join-requests/{request_id}`

- Caller MUST be the home server that created the request; otherwise `403 forbidden`.
- Response:

```json
{
  "request_id": "req_01JCKZ8Q4M2X9R7T3V5W6Y8BBP",
  "community_id": "com_01JCKZ8Q4M2X9R7T3V5W6Y8B3E",
  "user": "bob@server-b.example",
  "status": "pending",
  "created_at": "2026-12-17T12:00:00.000Z",
  "community": null
}
```

`status` is `"pending"`, `"joined"`, or `"denied"`. When `"joined"`, `community` SHOULD contain the community descriptor. Hosts SHOULD retain request records for at least 7 days; pending requests are retained until resolved or denied/expired by host policy.

### 4.5 Notification Delivery

When a pending request is resolved, the host SHOULD push a notification to the requesting home server via `POST /federation/v1/inbox`:

```json
{
  "delivery_id": "dlv_01JCKZ8Q4M2X9R7T3V5W6Y8BCQ",
  "notifications": [
    {
      "notification_id": "ntf_01JCKZ8Q4M2X9R7T3V5W6Y8BXX",
      "type": "join.approved",
      "community_id": "com_01JCKZ8Q4M2X9R7T3V5W6Y8B3E",
      "request_id": "req_01JCKZ8Q4M2X9R7T3V5W6Y8BBP",
      "user": "bob@server-b.example"
    }
  ]
}
```

- `type` is `"join.approved"` or `"join.denied"` (optionally with `"reason"` for denial).
- Notifications are best-effort; home servers MUST reconcile pending requests by polling the status endpoint (e.g., on reconnect and periodically while a request is pending) or by observing `member.joined` events.

### 4.6 After Joining

- The host adds the home server to the community's delivery targets and emits `member.joined`.
- The participant pulls the community stream from `history_floor_seq + 1` (or from its cursor) to build its replica; the host sends community-scoped events in full and channel-scoped events in full or as stubs according to the participant's channel audiences.
- All members can read all available history of channels they can view; the only history limit is the community-wide `history_floor_seq` ([02-events.md](02-events.md) §9).

## 5. Leave and Removal

### 5.1 `POST /federation/v1/communities/{community_id}/leave`

Request:

```json
{
  "user": { "user_id": "usr_...", "handle": "bob@server-b.example" }
}
```

- Caller MUST be the home server of `user.handle`.
- If the user is the community owner → `409 owner_cannot_leave` (transfer ownership or delete the community first).
- If the user is not a member → `204` (idempotent).
- Otherwise the host emits `member.left` (actor = user) and returns `204`.

### 5.2 Host-Initiated Removal

- Moderators on the host (or via host Client API acting on remote handles) emit `member.kicked`, `member.banned`, `member.timed_out`, or `member.roles_updated` events, subject to the hierarchy rules in [02-events.md](02-events.md) §7.2.
- The affected user's home server MUST apply these events: for kick/ban it revokes local access immediately, rejects further submissions for that user locally, and informs the user.
- A home server MAY apply additional local restrictions (hide the community, block the host server) without affecting canonical community state.

### 5.3 Delivery Target Lifecycle

- A server is a **delivery target** for a community while it has at least one local member with active membership. Pending join requests and banned users do not make a server a target.
- For membership-removal events (`member.left`, `member.kicked`, `member.banned`) the affected user's home server MUST be included in the targets for **that event** even if it loses its last member, so it learns of the removal.
- After the removal event is delivered (or queued), the host MAY stop targeting that server. Subsequent submissions and pulls from a server with no members fail with `403 not_member`.

## 6. Event Submission, Delivery, and Catch-Up

### 6.1 `POST /federation/v1/communities/{community_id}/events`

The home server of an actor submits a candidate event to the host. The host is the sole authority that validates, assigns `event_id`/`seq`, signs, and appends the event.

Request body (candidate event):

```json
{
  "type": "message.created",
  "actor": "bob@server-b.example",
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
  "payload_sha256": "<64 hex SHA-256 of JCS(payload)>",
  "origin_signature": {
    "signer": "server-b.example",
    "key_id": "key_01JCKZ8Q4M2X9R7T3V5W6Y8BDT",
    "alg": "ed25519",
    "value": "<base64url>"
  },
  "actor_signature": null
}
```

- The host derives `origin_server` from the verified `Linoa-Server` header; `origin_signature.signer` MUST equal `origin_server`.
- `origin_epoch`/`origin_seq` identify the submission within the origin server's counter namespace (§3 of [02-events.md](02-events.md)); retries MUST reuse the same pair and identical candidate content.
- For **content events** (`message.created`, `message.edited`, `reaction.added`, `reaction.removed`, author-issued `message.deleted`), `actor`'s server part MUST equal `origin_server`.
- For **authority events** (`community.*`, `channel.*`, `role.*`, `member.*`), a remote home server may submit a candidate for its own actor (the host validates permissions) or the host may originate the event itself.

### 6.2 Host Processing

1. Authenticate the request and authorize the caller ([03-authentication.md](03-authentication.md) §4).
2. Verify `payload_sha256 == SHA-256(JCS(payload))` and verify `origin_signature` over the origin core ([02-events.md](02-events.md) §2.2) using the caller's key. If `actor_signature` is present, verify it against the actor's registered identity key.
3. **Idempotency / dedupe check** on `(origin_server, origin_epoch, origin_seq)`:
   - If an event already exists for that key and the candidate's core fields (`type`, `actor`, `channel_id`, `created_at`, `payload_sha256`) match → return `200` with the existing canonical event (even if its payload has since been redacted).
   - If an event exists but the core differs → `409 origin_seq_conflict`. The origin server MUST rotate its `origin_epoch` and retry ([07-sync-and-offline.md](07-sync-and-offline.md) §4.2).
4. Validate type, membership, timeout, permissions/hierarchy, payload schema/limits, mentions, and attachment references ([02-events.md](02-events.md) §7–8).
5. If the submission is a semantic no-op (e.g., reaction already present/absent) → do not assign `seq`; return `200 { "event": null }`.
6. Otherwise, atomically assign `event_id` (ULID) and next `seq`, build the canonical event (preserving `origin_signature`/`actor_signature`), add the authority signature, append to the log, and enqueue per-target inbox deliveries (§6.3).

Responses:

| Outcome | Status | Body |
|---|---|---|
| Accepted (new) | `201` | `{ "event": <CanonicalEvent> }` |
| Duplicate of an already-accepted submission | `200` | `{ "event": <ExistingCanonicalEvent> }` |
| Semantic no-op | `200` | `{ "event": null }` |
| Origin sequence conflict | `409` | Error `origin_seq_conflict` |
| Validation / permission error | 4xx | Error (§1.2) |

The home server MUST treat the returned canonical event as authoritative and deliver it to the originating client / local replica. The host MUST retain dedupe records for at least **90 days** after an origin epoch's last submission (and while the epoch is active), independent of `history_floor_seq`.

### 6.3 Push Delivery (`POST /federation/v1/inbox`)

Request body:

```json
{
  "delivery_id": "dlv_01JCKZ8Q4M2X9R7T3V5W6Y8BCQ",
  "community_id": "com_01JCKZ8Q4M2X9R7T3V5W6Y8B3E",
  "events": [
    { "event_id": "evt_...", "seq": 127, "type": "message.created", "...": "..." },
    { "community_id": "com_01JCKZ8Q4M2X9R7T3V5W6Y8B3E", "seq": 128, "type": "redacted" }
  ],
  "notifications": []
}
```

- `events` and `notifications` are optional arrays; at least one MUST be present. `community_id` is required when `events` is present. Events/stubs in `events` are ordered by `seq` and contiguous (no gaps); they are computed for the receiving target according to §2.3 (canonical events or redacted stubs).
- The sender MUST be the authority host for the events. A receiver MUST verify the request signature and reject events claiming a different authority than its cached `authority.host` (`403 forbidden`).
- Notifications may be sent by the host to a requesting home server without an existing community membership.
- Receiver responds `202 { "accepted": true }` once the payload is durably stored in its inbox/replica buffer. It MUST be idempotent by `event_id` / `seq`.
- Application rules (contiguous apply, gap pull, stub handling, signature verification) are in §3.

### 6.4 Host Delivery Queue and Retries

- The host enqueues an inbox delivery per delivery target. Deliveries are attempted asynchronously and MUST NOT block event acceptance.
- Retries use exponential backoff with jitter. Recommended schedule: immediate, 5 s, 15 s, 60 s, 5 min, 30 min, 2 h, 6 h; the host MAY stop wall-clock retries after a configurable period (RECOMMENDED ≥ 24 h) and rely on pull convergence.
- A target that responds `4xx` (other than `429`) indicates a permanent failure for that delivery; the host SHOULD log it and stop retrying that batch (the target can still pull once it recovers). `429` and `5xx`/network errors are retried.
- Delivery is not required for the host's own users.

### 6.5 Pull Catch-Up

`GET /federation/v1/communities/{community_id}/events?since={seq}&limit={n}`

- `since` (integer, default `0`): return stream items with `seq > since`.
- `limit` (integer, default `100`, max `limits.events_page_max`): page size.
- Caller MUST be a participant server (has at least one local member) or the host; otherwise `403 not_member`.
- Response items are computed for the **caller's current channel audiences**: canonical community events and audience channel events in full, other channel-scoped positions as redacted stubs. The stream is contiguous with respect to `seq`.

```json
{
  "events": [
    { "event_id": "evt_...", "seq": 127, "type": "message.created", "...": "..." },
    { "community_id": "com_01JCKZ8Q4M2X9R7T3V5W6Y8B3E", "seq": 128, "type": "redacted" }
  ],
  "latest_seq": 128,
  "history_floor_seq": 0,
  "has_more": false
}
```

- Only positions with `seq > max(since, history_floor_seq - 1)` are returned. If `since + 1 < history_floor_seq`, earlier history is permanently unavailable; the receiver records the gap floor and resets its replica state accordingly.
- Pagination: if `has_more` is true, request again with `since` = the `seq` of the last returned item.
- Pull is the authoritative recovery mechanism. Participants SHOULD pull from their `last_applied_seq` on startup, after a delivery gap, and periodically while behind.

#### 6.5.1 Channel History Pull (Audience Only)

`GET /federation/v1/communities/{community_id}/channels/{channel_id}/events?after_seq=&before_seq=&limit=`

- Caller MUST be a participant server with at least one local member who can view `channel_id` (i.e., the caller is in the channel's audience); otherwise `403 not_member` (or `403 forbidden`).
- Parameters mirror the client messages endpoint:
  - `after_seq`: return channel-scoped canonical events in this channel with `seq > after_seq`, ascending.
  - `before_seq`: return up to `limit` channel-scoped events immediately before `before_seq`, ascending.
  - neither: latest `limit` channel-scoped events, ascending.
  - Only one of `after_seq`/`before_seq` may be supplied. `limit` default 50, max 200.
- Response: `{ "events": [CanonicalEvent...], "has_more": bool, "latest_seq": <caller community latest_seq> }`.
- Channel-scoped events in the response include `message.*`, `reaction.*`, `channel.*` for that channel, and are not contiguous in `seq` across the community (only events of this channel). This endpoint is for lazy history loading and backfill after gaining channel access; it does not advance the community cursor.

### 6.6 Convergence Guarantee

For any accepted event at sequence `N` and any active participant server with cursor `C < N`, the server will eventually apply the position as long as it remains a participant and events are above `history_floor_seq`, because push delivers it (with retries while reachable) or the participant pulls from its cursor on reconnect/startup/periodic sync. Visibility stubs are included in the stream and never create gaps.

### 6.7 Signed Checkpoints and Equivocation Gossip (Reference Extension)

To let participants detect a host presenting conflicting logs, the reference server implements host-signed log checkpoints:

```json
{
  "kind": "linoa.community_checkpoint.v1",
  "community_id": "com_...",
  "signer": "server-a.example",
  "key_id": "key_...",
  "alg": "ed25519",
  "seq": 42,
  "event_id": "evt_...",
  "event_hash": "<lowercase hex SHA-256>",
  "created_at": "2026-12-21T00:00:00.000Z",
  "signature": "<base64url Ed25519 signature over JCS of all fields except signature>"
}
```

- `event_hash` is `SHA-256(JCS({event_id, community_id, seq, type, actor, origin_server, origin_epoch, origin_seq, created_at, payload_sha256}))` over the canonical event at `seq` using only immutable fields (redaction does not change `payload_sha256`). An empty log (seq 0) uses `SHA-256("linoa-empty-log:" + community_id)` with an empty `event_id`.
- `GET /federation/v1/communities/{community_id}/checkpoint` returns `{ "checkpoint": CommunityCheckpoint }`. On the host this signs a fresh checkpoint of the current head; on a participant it returns the latest host-signed checkpoint the server has recorded. Callers must be the host or a server with a member in the community.
- `GET /federation/v1/communities/{community_id}/checkpoints` returns `{ "checkpoints": [CommunityCheckpoint...] }` of checkpoints recorded by that server, allowing participants to exchange observations with one another (pull gossip).
- Receivers verify the checkpoint signature against the signer's descriptor key and confirm the signer is the community's authority host. They persist observations keyed by canonical checkpoint hash. If two signed checkpoints from the same host for the same `community_id` and `seq` disagree on `event_id` or `event_hash`, or if the local replica event at `seq` has a different integrity hash, the server records a durable **equivocation proof** (`proof_id: "eqv_..."`) containing both observations. Background workers periodically refresh checkpoints and pull peers' checkpoints.
- Checkpoints and proofs are an extension in the reference implementation; a global transparency log or non-repudiation gossip network remains future work.

## 7. Attachments (Federated)

Attachments are uploaded by the actor's home server to the community host. Clients upload to their home server; the home server forwards to the host when referenced by a message or a community icon.

### 7.1 `POST /federation/v1/communities/{community_id}/attachments`

Register metadata before uploading bytes:

```json
{
  "attachment_id": "att_01JCKZ8Q4M2X9R7T3V5W6Y8B7J",
  "filename": "screenshot.png",
  "content_type": "image/png",
  "size_bytes": 20480,
  "sha256": "9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08"
}
```

- `attachment_id` is minted by the calling home server.
- Validation: `size_bytes <= limits.max_attachment_bytes`; `sha256` is 64 lowercase hex; `filename` ≤ 255 characters; `content_type` is a valid media type. The host records the attachment as pending, owned by the calling server (the **uploader server**).
- Response `201 { "attachment_id": "att_...", "expires_at": "..." }`. Pending un-uploaded attachments expire (default 1 hour).

### 7.2 `PUT /federation/v1/communities/{community_id}/attachments/{attachment_id}/content`

- Body: raw bytes (`Content-Type` equals the registered type).
- The host verifies size and SHA-256 against the registered metadata, stores the bytes, marks the attachment uploaded, and returns `204`. Repeating the upload with identical content is idempotent. Mismatched bytes → `400 invalid_request`.

### 7.3 `GET /federation/v1/communities/{community_id}/attachments/{attachment_id}`

Authorization (enforced by the host):

- The caller server MUST be the uploader, **or** the caller MUST be in the audience of at least one channel containing a live (non-deleted) `message.created` event whose `attachments` reference `attachment_id`.
- After the referencing message is deleted (redaction §4 of [02-events.md](02-events.md)), blobs are deleted and the endpoint returns `404`.
- Unknown / unreferenced / not-authorized → `404 not_found` or `403 forbidden`.

Response requirements (also apply to the home server's client-facing proxy `GET /api/v1/attachments/{attachment_id}`):

- Return the exact registered `Content-Type` and `Content-Length`.
- MUST include `X-Content-Type-Options: nosniff`.
- MUST include `Content-Disposition: attachment` (with a safely encoded `filename` when known).
- MUST include `Content-Security-Policy: default-src 'none'; sandbox` (or serve media from a separate origin) so that uploaded HTML/SVG cannot execute as the API origin.
- Clients MUST treat attachment bytes as untrusted: render images via blob/object URLs, never inject into the page DOM as HTML, and never auto-open active content.

### 7.4 Reference Rules

- A `message.created` event referencing attachments MUST reference attachments registered and uploaded by the **same server** that submits the event (the actor's home server), with metadata matching; the host verifies before accepting the event.
- A `community.updated` event setting `icon` MUST reference an image attachment uploaded through this pipeline (types `image/png`, `image/jpeg`, `image/webp`, ≤ 2 MiB).
- The uploading home server MUST ensure the host has the attachment before submitting the referencing event. If the host is unreachable, the submission fails with `host_unavailable` and is retried by the client outbox.
- Unreferenced attachments SHOULD be garbage-collected after a retention period (hosts SHOULD reference-count or restrict to single-use to keep deletion/redaction simple).

### 7.5 User Avatars and Community Icons

- Avatars are MediaRefs hosted on the user's home server. Clients upload via `POST /api/v1/attachments` + content PUT, then set `avatar_attachment_id` through `PATCH /api/v1/users/@me`. Other servers fetch bytes via `GET /federation/v1/users/{localpart}/avatar`; clients fetch via their home server's proxy `GET /api/v1/users/{handle}/avatar`. Image types: `image/png`, `image/jpeg`, `image/webp`, ≤ 2 MiB.
- Community icons are MediaRefs hosted on the host server and follow the same upload/validation rules; bytes are served via `GET /federation/v1/communities/{id}/icon` and the home-server proxy `GET /api/v1/communities/{id}/icon`. Any authenticated server (and any client through its home proxy, subject to community visibility) may fetch an icon.

## 8. Server Policy: Allowlists and Blocklists

Servers enforce federation policy at the server level. User-level blocking is a local/client preference in v0.2 (plus the E2EE peer blocklist in [08-e2ee.md](08-e2ee.md) §7) and is not a community ban.

### 8.1 Host-Side Policy

- **Blocklist**: the host rejects all federation requests from blocked servers (`403 server_blocked`), including join, leave, submit, pull, channel history, attachments, and E2EE relay.
- **Allowlist mode** (`federation.policy = "allowlist"`): only listed servers may interact; others are treated as blocked.
- **Blocking is not banning**: blocking a server does NOT emit `member.banned` events and does NOT change canonical membership. Existing members from the blocked server are **suspended** for the duration of the block: their home server cannot sync or submit (it receives `403 server_blocked`), and the host does not deliver to that server. When the block is lifted, existing memberships resume automatically. Individual bans remain separate (`member.banned` / `member.unbanned`).
- The host MUST NOT deliver to blocked servers. The blocked home server, on receiving `403 server_blocked`, MUST mark the community unavailable for its local users, stop syncing/retrying that community, and surface the error to affected users; it SHOULD periodically re-probe (with backoff) so service resumes after an unblock.

### 8.2 Home-Server Policy

- A home server MAY block a host server or a specific community. It MUST then reject local join requests (`server_blocked`), stop syncing that community, and MAY hide it from local users.
- A home server MAY enforce its own allowlist of federated hosts and local content rules; these are local policy choices and do not alter canonical community state.
- Server-level blocks also apply to E2EE delivery: envelopes from/to blocked servers are rejected (`403 server_blocked`).

### 8.3 Failure Behavior

- If a home server receives `403 server_blocked` from a host, it MUST surface the error to the affected user (C2S `server_blocked`) and stop retrying (except periodic re-probing).
- Pending outbox items for a blocked community MUST fail with a non-retryable error locally until/unless access resumes.

## 9. Invite Resolution

`GET /federation/v1/invites/{code}`

- Any authenticated server may call this on the host. Invite codes are secrets; hosts MUST rate-limit resolution attempts per caller and globally.
- Valid response `200`:

```json
{
  "invite": {
    "community_id": "com_01JCKZ8Q4M2X9R7T3V5W6Y8B3E",
    "handle": "gaming@server-a.example",
    "valid": true,
    "expires_at": null,
    "community": { "community_id": "com_...", "name": "Gaming", "...": "filtered descriptor (non-member view)" }
  }
}
```

- Unknown, revoked, expired, or exhausted code → `404` with error code `invite_invalid`.
- The community preview is the same filtered descriptor a non-member receives from `GET /federation/v1/communities/{id}`.

## 10. Community Descriptor Access

`GET /federation/v1/communities/{community_id}` — see [01-identifiers-and-discovery.md](01-identifiers-and-discovery.md) §7.4.

- Any authenticated server may fetch the descriptor.
- Non-member callers receive a filtered descriptor: public channels only, no restricted channel details, no membership list. `latest_seq`, `history_floor_seq`, `member_count`, `authority`, `join_policy`, `visibility`, and roles are included so the community can be previewed and joined.
- Participant servers receive the full descriptor.
- After a host migration, the old host responds `301 moved` (see §12); peers and home servers follow to the new host.

## 11. Moderation Across Servers

| Action | Where performed | Event | Effect on remote home server |
|---|---|---|---|
| Kick | Host (moderator via host Client API; hierarchies apply) | `member.kicked` | Revokes local access immediately |
| Ban | Host | `member.banned` | Revokes access; blocks rejoin (`user_banned`) |
| Unban | Host | `member.unbanned` | User may request to join again |
| Timeout | Host | `member.timed_out` | Home server/Host reject content submissions until `until` (`403 timed_out`) |
| Role change | Host | `member.roles_updated` | Home server updates cached roles; visibility/stubs recalculated by host |
| Message delete | Host, author's home server (author), or host `system` erasure | `message.deleted` | Redacts payload + deletes attachments on all replicas (§4 of [02](02-events.md)) |
| Profile update | User's home server | `member.profile_updated` | Host and replicas update member profile |

- Host moderators act on remote handles through the host's Client API; the host emits canonical events (see [05-client-api.md](05-client-api.md)).
- A home server MUST NOT fabricate moderation events for a remote-hosted community; it can only apply local policy (hide, locally block, or leave).
- Cross-server moderation is visibility-based: all participant servers and their members see the same canonical moderation events and the same resulting state. Role hierarchy and anti-escalation rules ([02-events.md](02-events.md) §7.2) are enforced by the host.

## 12. Host Migration (Authority Transfer)

A community can move to a new host server without losing its ID, history, or members. The process is operator-driven and authenticated by the old host's authority signature plus the new host's acceptance signature.

### 12.1 Migration Record

Before any state change, the new host signs the acceptance statement ([02-events.md](02-events.md) §5.1.2):

```json
{
  "kind": "linoa.authority_accept.v1",
  "community_id": "com_...",
  "from_host": "server-a.example",
  "new_host": "server-b.example",
  "last_seq_before": 499,
  "last_event_id_before": "evt_..."
}
```

The signature (key `key_...` from the new host) is returned to the old host out-of-band (operator process).

### 12.2 Procedure

1. **Preflight**: the new host verifies the target localpart is free, has capacity, and is willing to host the community. Both operators agree on the migration.
2. **Freeze**: the old host pauses accepting community submissions/moderation writes and snapshots `last_seq_before = L` and `last_event_id_before = E` (the last canonical event before migration).
3. **Acceptance**: the new host signs the acceptance statement for `(community_id, from_host, new_host, L, E)` and returns `accept_signature`.
4. **Export**: the old host produces a **community export**:

```json
{
  "format": "linoa-community-export/1",
  "exported_at": "2026-12-17T12:00:00.000Z",
  "community": { "...": "descriptor snapshot (authority = old host)" },
  "history_floor_seq": 0,
  "latest_seq": 499,
  "events": [ "canonical events (redacted where applicable), ascending seq" ]
}
```

   The export contains the canonical event log from the retained floor through `L`, with current redaction applied (deleted content and its attachments MUST NOT be included). Attachments/images needed by live events SHOULD be exported or transferred via the attachment endpoints (implementation-defined transfer, e.g., an operator archive or fetching from the old host).
5. **Commit event**: the old host appends `community.authority_changed` at `seq = L + 1` (the last event it signs) with payload `{ "new_authority": { "mode": "host", "host": new_host, "replicas": [] }, "last_seq_before": L, "last_event_id_before": E, "accept_signature": ... }` and delivers it to all current delivery targets (using the normal queue; this event is community-scoped and delivered to every target).
6. **Cut-over**: the old host stops acting as authority for the community. For subsequent federation requests about this community (descriptor, by-handle, events, channel history, submissions), it MUST respond `301` with error code `moved` and `moved_to: { community_id, handle: "<localpart>@<new_host>", host: new_host }`. Old WebFinger resolution SHOULD likewise point to the new host. The old host retains its key history and (per its retention policy) a read-only archive.
7. **Import**: the new host runs the import:
   - verifies every event's authority and origin signatures (and its own key history/continuity),
   - verifies `community.authority_changed` is present at `seq = L + 1` with a valid old-host authority signature and its own valid `accept_signature`,
   - creates the community under the same `community_id` with handle `<localpart>@<new_host>`, `authority.host = new_host`, `migrated_from = old_host`, `latest_seq = L + 1`, inheriting `history_floor_seq`,
   - reconstructs channels, roles, memberships, bans, and invites from the log,
   - begins serving the community as authority and continues sequence numbering at `L + 2`.
8. **Participant switch**: participant servers that applied `community.authority_changed` verify `accept_signature` against the new host's descriptor key, fetch the new host's descriptor, confirm it describes the same `community_id` with `latest_seq >= L + 1`, update their cached authority and community handle (`localpart@new_host`), and pull from the new host starting at `since = L + 1`. Participants that missed the event pull from the old host up to `L + 1` (receiving the event), or follow the `moved` response to the new host and verify the `authority_changed` event there.
9. **Clients**: home servers update cached community metadata (`handle`, `authority`) and notify connected clients (e.g., a refreshed community descriptor / `community.authority_changed` event pushed through the normal stream). `community_id` and channel IDs are unchanged, so client data and cursors remain valid.

### 12.3 Failure Handling

- If any step before step 5 fails, the old host unfreezes and resumes service; no authority change occurred.
- The commit point is the append of `community.authority_changed` (step 5). If the new host cannot complete import after the commit, the community is unavailable until the new host finishes or operators restore from the exported log; the old host MUST NOT silently resume authority because participants may already have switched.
- If the old host's domain is lost after migration, the new host and participants continue operating under the new host; the community ID and `migrated_from` preserve continuity.

## 13. Ephemeral Signals

Typing indicators are not events and are not persisted. In v0.2, typing signals are handled only within the user's home server's gateway: the home server relays `typing` frames to its own connected sessions of users who are members of the community and can view the channel. Cross-server typing relay is not supported in v0.2 (reserved). Presence is not federated.

## 14. E2EE Federation Endpoints

See [08-e2ee.md](08-e2ee.md):

- `GET /federation/v1/users/{localpart}/e2ee` — device list and KeyPackage counts (no consumption).
- `POST /federation/v1/users/{localpart}/e2ee/key-packages/claim` — idempotent one-time KeyPackage claim (`claim_id`).
- `POST /federation/v1/e2ee/envelopes` — submit an encrypted envelope to its sequencer.
- `POST /federation/v1/e2ee/deliver` — sequencer fan-out to recipient home servers (DM policy enforced).
