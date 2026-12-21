# 07 — Synchronization, Ordering, and Offline Behavior

This document defines how ordering, cursors, retries, idempotency, visibility stubs, lazy channel loading, and offline operation work across the three tiers of Linoa:

```
Host server (canonical log, seq)
   └── Participant servers (replicas, last_applied_seq, per-channel caches)
          └── Clients (local store, community cursor, channel caches, outbox)
```

## 1. Ordering Model

- Each community has a single total order: `seq = 1, 2, 3, ...`, contiguous, assigned only by the host server ([02-events.md](02-events.md) §3).
- Every state change in a community is a canonical event in this order. There is no other ordering source: `created_at` is informational, and client clocks are never trusted for ordering.
- **Every recipient stream preserves contiguity using redacted stubs** ([04-federation-api.md](04-federation-api.md) §2.1): a position the recipient should not or has not subscribed to receive is represented by `{ "community_id", "seq", "type": "redacted" }`. A gap at a receiver (`seq > last_applied_seq + 1`) therefore always means missing stream items, never a deleted sequence number and never a hidden channel event.
- **Channel history is a filtered, non-contiguous view** of the log: `GET /channels/{id}/messages` and the federation channel history endpoint return only events of that channel, so their `seq` values are not consecutive. Channel views have their own cursors/ranges, separate from the community cursor (§2).
- Future replicated authority modes may replace how `seq` is agreed, but clients and participants treat it as an opaque monotonic order token.

## 2. Cursors

| Tier | Cursor | Meaning |
|---|---|---|
| Host | per-target delivery queue position | last `seq` enqueued/acknowledged for a delivery target |
| Participant server | `last_applied_seq` per community | highest contiguous community `seq` applied, counting full events **and** stubs |
| Participant server | per-channel cache state | cached channel event ranges for channels in its audience; no requirement to hold all channels |
| Client | `community_applied_seq` per community | highest contiguous community `seq` applied, counting full community events **and** stubs |
| Client | per-channel loaded state | channel events fetched via REST (history ranges) and live channel subscription position (`channel_last_seq`) |

- **Community cursor and channel cursors are distinct.** A client's `community_applied_seq` can be completely current (only stubs for channel events) while a channel has never been loaded. Opening a channel loads its history via `GET /api/v1/channels/{id}/messages` and sets the channel's live position from the highest `seq` fetched.
- Cursors MUST be persisted durably (crash-safe) before dependent state or acknowledgements are considered complete.
- Community cursors are per community; there is no global cursor across communities.
- When a user joins a new community, the client's community cursor starts at `history_floor_seq` (or `0` if available) and syncs forward.

## 3. Host-Side Synchronization

The host is the source of truth for its community log.

1. On accepting an event, the host atomically persists the canonical event with `seq` and its signatures.
2. It computes, for each delivery target, the visibility-filtered stream (§2.3 of [04-federation-api.md](04-federation-api.md)): full canonical events for community-scoped events and for channel events where the target is in the channel audience; redacted stubs otherwise.
3. It enqueues delivery to every current delivery target and tracks per-target delivery state (queued, delivering, last delivered `seq`, retry count) durably across restarts.
4. It serves pull requests (`since=seq`) as the same per-caller visibility-filtered stream, and serves channel history only to callers in the channel audience.

Delivery is at-least-once. The host never assumes push succeeded: pull is always available as recovery and always returns a contiguous stream including stubs.

## 4. Event Submission Idempotency (End-to-End)

A user action (e.g., sending a message) must produce at most one canonical event, even across client retries, home-server retries, network failures, and backup restores.

### 4.1 Client → Home Server

- The client attaches `Linoa-Idempotency-Key` to each event-producing mutation ([05-client-api.md](05-client-api.md) §1). The key is generated once when the logical action is created and reused on every retry of that action.
- The home server persists a record per `(actor, idempotency_key)` containing the request fingerprint and the eventual response/result.
  - Same key + same request while in progress → wait for / return the same result (do not start a second action).
  - Same key + same request after completion → return the stored response.
  - Same key + different request → `409 conflict`.
  - Retention: at least 24 hours (RECOMMENDED 7 days).
- A message send action is "complete" when the home server has a canonical event (or a definitive non-retryable error) for it.

### 4.2 Home Server → Host: Origin Epoch and `origin_seq`

- Each server maintains a durable **origin epoch** (`ep_<ULID>`) and a durable `origin_seq` counter, starting at 1 within the epoch.
- For each logical event it originates (including host-generated events when the server is the authority), the server allocates a new `(origin_epoch, origin_seq)` before submitting, persists the mapping from its local outbox/idempotency record to that pair, and signs `origin_signature` over the candidate core ([02-events.md](02-events.md) §2.2).
- Retries of the same submission MUST reuse the same `origin_epoch`, `origin_seq`, and identical candidate content (`payload_sha256` and core fields).
- The host deduplicates on `(origin_server, origin_epoch, origin_seq)`:
  - existing event with matching candidate core → `200` returning the existing canonical event (same `event_id` and `seq`; even if the event has since been redacted, matching is done on the core including `payload_sha256`),
  - existing event with different core → `409 origin_seq_conflict`,
  - otherwise → validate and append (`201`).
- **Dedupe retention**: the host MUST retain the dedupe mapping for an origin epoch for at least **90 days after that epoch's last submission** (and for the whole time the epoch is active). This retention is independent of `history_floor_seq`: pruning old event content does not permit reusing old submission identities.

### 4.3 Backup Restore and Epoch Rotation

If a server is restored from an older backup, its `origin_seq` counter may move backwards and reuse sequence numbers with different content.

1. The host responds `409 origin_seq_conflict` to the conflicting submission.
2. On receiving `origin_seq_conflict`, the origin server MUST rotate its epoch: generate a new `origin_epoch` (`ep_<ULID>`), reset `origin_seq` to 1, persist both atomically, and retry its pending submissions under the new epoch (allocating fresh sequence numbers).
3. Because `(origin_server, origin_epoch, origin_seq)` is unique, the server can never get stuck in a permanent conflict loop, and events accepted under the old epoch keep their identities.
4. Operators restoring a backup SHOULD proactively rotate the epoch as part of the restore procedure.
5. Logical duplication caveat: submissions that actually succeeded at the host after the backup point but whose results were lost in the restore may be retried under the new epoch. Users/operators should be aware that a disaster-recovery restore can duplicate a small number of recently sent events; MLS and message UIs tolerate duplicates arising from such recovery as distinct events.

## 5. Participant Server Synchronization

### 5.1 State

For every community with at least one local member, a participant server durably stores:

- the community descriptor (refreshed as events arrive),
- all community-scoped events (full),
- channel-scoped events (full) for channels where it currently has audience (at least one local member can view the channel),
- `last_applied_seq` (covering full events and stubs),
- a buffer of out-of-order items received ahead of a gap,
- per-channel history caches with their fetched ranges,
- membership mappings for local users and outbound submission records,
- the current channel-audience computation derived from applied membership/role/channel events.

### 5.2 Apply Loop

1. Items arrive from the inbox (`POST /federation/v1/inbox`) and/or a pull stream. Each item is a canonical event or a redacted stub.
2. Verify the host signature/authority and handle the contiguous rule:
   - **stub** (`type: "redacted"`): if `seq == last_applied_seq + 1`, advance `last_applied_seq = seq`; do not store content. If `seq > last_applied_seq + 1`, buffer and pull the gap.
   - **canonical event**: verify signatures (authority + origin per [02-events.md](02-events.md) §2.5); dedupe by `event_id`; if `seq == last_applied_seq + 1`, apply (update materialized state, audience, deliver to subscribed local clients), advance cursor, and continue with contiguous buffered items; if `seq > last_applied_seq + 1`, buffer and pull; if `seq <= last_applied_seq`, ignore.
3. Client gateway streams receive full channel events only for channels where the local user can view and is subscribed; other positions become stubs.

### 5.3 Audience Changes and Lazy Channel History

- The participant recomputes channel audiences when it applies membership, role, or channel visibility events.
- **Gaining audience**: the participant may lazily fetch that channel's history via `GET /federation/v1/communities/{id}/channels/{channel_id}/events` when a local user requests it (or proactively in the background). Channel history events are stored in the per-channel cache with their `seq` values; they do not change the community cursor.
- **Losing audience**: the participant MUST stop serving the channel to local users and to federation peers, and SHOULD purge its cached channel content and blobs for that channel.
- A participant MUST NOT serve channel content to a local user who cannot view the channel, and MUST NOT serve channel content to any remote server for channels where it is not in the audience.

### 5.4 Startup and Recovery

On startup, and whenever a participant reconnects after being offline or receives any item with a gap, it MUST pull the community stream from `since = last_applied_seq` until caught up. It SHOULD also perform a periodic pull while the host is reachable to guarantee convergence even if every push was lost. Stubs in the stream keep the cursor continuous.

### 5.5 Host Unavailability (v0.2)

While the host is unreachable:

- **Reads**: participants continue serving community events and cached channel history from their replica/local state. Channels not yet cached may be unavailable until the host returns.
- **Writes**: submission attempts fail (`503 host_unavailable` from the home server to the client, or an internal retry state). Clients keep the mutation in their outbox and retry later. The home server MUST NOT report a write as complete until the host has accepted it and returned a canonical event. A home server MAY hold an accepted submission internally and retry, but it MUST still report the client's request as pending/failed until the host confirms; client idempotency and `(origin_epoch, origin_seq)` prevent duplicates either way.
- **Membership changes** (joins/leaves) also require the host and fail with `host_unavailable` while it is down.
- When the host returns, the participant pulls the missed stream; queued client writes replay.
- If the host was gone long enough that `history_floor_seq` advanced beyond the participant's cursor, the participant handles the gap as in §6.5 of [04-federation-api.md](04-federation-api.md): it records the floor and resets its replica from available history.

## 6. Client Synchronization

### 6.1 Local Store

A client maintains a durable local store containing at least:

- communities, channels, roles, members (materialized from community events, or rebuilt from the event stream),
- community events keyed by `(community_id, seq)` with a unique index on `event_id`,
- `community_applied_seq` per community,
- channel history caches (events keyed by `(channel_id, seq)`, plus loaded ranges and `channel_last_seq` per channel the user has opened),
- the **outbox**: pending mutations with idempotency keys and request bodies,
- read cursors per channel and drafts.

### 6.2 Initial Sync (No Eager Full-History Download)

1. Authenticate; open the gateway and `identify`.
2. `GET /api/v1/communities` to obtain memberships and descriptors.
3. For each community, sync the **community stream** from the local cursor (or `history_floor_seq`) via `GET /api/v1/communities/{id}/events` paginated until `has_more` is false, or via gateway `subscribe` if within the replay bound. This yields all community-scoped events and redacted stubs for channel-scoped positions, and establishes `community_applied_seq`. **No channel content is fetched in this phase.**
4. Subscribe to each community on the gateway with `since_seq = community_applied_seq`.
5. When the user opens a channel (or a client preloads a subset of visible channels):
   - Fetch the latest page via `GET /api/v1/channels/{id}/messages?limit=...` (scrollback with `before_seq` as needed).
   - Then call `subscribe_channel` with `channel_id` and `since_seq` = the highest channel event `seq` received from history (if there is a gap between history and live, the server replays within the replay bound or returns `replay_too_large`, prompting `after_seq` pagination).
6. Persist events and cursors only after durable storage (apply in order).

### 6.3 Live Sync

- The community stream (`event` frames) advances `community_applied_seq` for both canonical community events and stubs. Stubs are recorded only as cursor advancement.
- Full channel events arrive for channels with an active `subscribe_channel` and appear in both the community stream position and the channel cache. If the user cannot view a channel, its events arrive only as stubs.
- For each incoming item:
  - ignore if `seq <= community_applied_seq`;
  - if `seq == community_applied_seq + 1`: apply (full events) or advance cursor (stubs);
  - if `seq > community_applied_seq + 1`: pause and perform REST catch-up on the community stream from `community_applied_seq` before continuing.
- For a channel subscription gap (`channel_last_seq` vs incoming full channel event): use `GET /api/v1/channels/{id}/messages?after_seq=` or re-subscribe with `since_seq`.
- Materialize community state in `seq` order: create → edit → delete; reaction add/remove as set operations; channel/role/member changes in order; redaction applied on `message.deleted`.

### 6.4 Offline Operation

When the client is offline (no network, home server unreachable, or host unavailable for remote communities):

- **Reads** are served from the local store (community state + channels that have been loaded).
- **Writes** are appended to the outbox and shown optimistically where appropriate (e.g., pending message). Each outbox entry records its idempotency key at creation time.
- **Flush order**: on reconnect, the client first catches up on inbound streams (so state and cursors are current), then flushes the outbox FIFO per channel (and per community for community-scoped actions), preserving the order of actions by the same user in the same channel. Independent channels may be flushed concurrently.
- **Retries**: network errors, `429`, `503 host_unavailable`, and `5xx` are retryable with exponential backoff and jitter. `401` triggers a token refresh then retry with the same idempotency key. `400`, `403` (including `timed_out`, `forbidden`, `server_blocked`), `404`, and `409` are non-retryable: mark the entry failed, roll back its optimistic effect, and surface the error to the user.
- **Durability**: the outbox MUST survive app restarts.
- **Push wake-ups**: a wake-up contains no content ([05-client-api.md](05-client-api.md) §8); it only prompts the client to run the same sync/outbox flush logic.

### 6.5 Optimistic UI and Reconciliation

- A local pending message is rendered immediately and marked pending.
- When the server responds with the canonical event (`201`/`200`), the client replaces the pending item with the canonical event (by `event_id`), removes the outbox entry, and advances state from the canonical event.
- If the response is lost, the client retries with the same idempotency key; the server returns the original canonical event; no duplicate is created. If the gateway delivers the canonical event first, the client dedupes by `event_id`.
- Pending edits/deletes/reactions are stored as outbox entries associated with the target `event_id`; the ordered flush applies them after the target's creation is confirmed. If the target creation fails permanently, dependent entries for that target are failed locally.
- On receiving `message.deleted` (or applying redaction from a stream/replay), the client MUST immediately hide/redact the content and drop cached attachment blobs for that message.

### 6.6 Conflict Semantics

| Operation | Resolution |
|---|---|
| Send message | Append-only; no conflict. Duplicate sends prevented by idempotency key and `(origin_epoch, origin_seq)`. |
| Edit message | Last edit by `seq` wins. Editing a deleted message is rejected (`409`). |
| Delete message | Terminal; repeated deletes are idempotent; triggers redaction on all replicas. |
| Reaction | Set semantics keyed by `(message, actor, emoji)`; duplicates/no-ops yield `event: null`. |
| Roles/channels/membership | Host-validated including hierarchy; stale or unauthorized changes are rejected (`403`/`404`/`409`), and the client refreshes state from the stream. |
| Timeout | Host rejects content submissions while active (`403 timed_out`); expires by timestamp without an event. |

## 7. Multi-Device Behavior

- The home server's event stream is shared by all devices/sessions of a user within a community. Each device keeps its own local store, cursors, channel caches, and outbox.
- Read state is stored on the home server and pushed to other sessions via the gateway `read_state` frame.
- Drafts and unsent outbox entries are local to the device in v0.2.
- Device revocation (`DELETE /devices/{device_id}`) invalidates sessions and E2EE device keys immediately; the revoked device's client receives `401`/gateway close 4000 on its next request.
- Push subscriptions are per device; waking one device does not alter others.

## 8. Convergence Summary

| Failure | Recovery |
|---|---|
| Host → participant push lost | Participant pulls the community stream (events + stubs) from `last_applied_seq` on gap, reconnect, startup, or periodically. |
| Host down | Participants serve reads from replicas/caches; writes fail with `host_unavailable` and stay in client outbox; sync resumes when host returns. |
| Participant down | Host retries inbox delivery with backoff; participant pulls from its cursor on startup. |
| Client offline | Reads from local store; writes queued in outbox and replayed with idempotency keys. |
| Gateway disconnect | Client reconnects, identifies, re-subscribes community stream with `since_seq`; channel via history + `subscribe_channel`; REST fallback if replay too large. |
| Hidden/unsubscribed channel events | Delivered as contiguous redacted stubs; cursor advances without content and without REST catch-up loops. |
| Duplicate deliveries | Deduplicated by `event_id` (and by `seq`/idempotent state application). |
| Lost HTTP response after server commit | Retry with the same idempotency key (client→home) or same `(origin_epoch, origin_seq)` (home→host) returns the original result. |
| Server restored from old backup | Host returns `409 origin_seq_conflict`; origin server rotates `origin_epoch` and retries under fresh sequence numbers. |
| Host migration | Participants follow `community.authority_changed`; old host returns `301 moved`; pulls continue from the new host at the same `seq`. |
