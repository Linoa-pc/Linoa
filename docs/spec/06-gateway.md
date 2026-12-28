# 06 — Gateway (Real-Time WebSocket Protocol)

The gateway carries real-time events and redacted stubs, ephemeral signals (typing), and multi-device read-state updates between a Linoa Client and its **home server**.

```
wss://<home-server>/gateway/v1
```

Clients connect only to their home server's gateway. The gateway does not replace REST: all mutations are made over the Client API, and REST catch-up is used to recover gaps. Channel content is streamed only for channels the client explicitly subscribes to (lazy loading); for other channels, or channels the user cannot view, the community stream carries **redacted stubs** that preserve sequence contiguity.

## 1. Connection Lifecycle

1. Client opens a WebSocket connection (TLS `wss://`).
2. Server sends `hello`.
3. Client MUST send `identify` within 30 seconds with its access token and device ID.
4. Server sends `ready` listing the user's active memberships and their latest known sequence numbers.
5. Client sends `subscribe` for each community it wants to track, with its local **community cursor** (`since_seq`).
6. The server replays the community stream (community-scoped events in full, channel-scoped positions as stubs unless subscribed), then streams live.
7. For channels currently visible on screen, the client sends `subscribe_channel` (with an optional channel cursor) to receive full channel events.
8. Heartbeats keep the connection alive.

## 2. Frame Format

All frames are UTF-8 JSON text frames:

```json
{ "op": "<operation>", "d": { } }
```

Unknown operations and unknown fields in `d` MUST be ignored. Binary frames are not used in v0.2.

## 3. Operations Summary

| Direction | `op` | Purpose |
|---|---|---|
| S→C | `hello` | Connection accepted; heartbeat interval |
| C→S | `identify` | Authenticate the connection |
| S→C | `ready` | Authentication succeeded; session and memberships |
| C→S | `subscribe` | Subscribe to a community stream from a cursor |
| S→C | `subscribed` | Community subscription acknowledged; replay begins |
| C→S | `unsubscribe` | Stop receiving a community |
| S→C | `unsubscribed` | Unsubscribe acknowledged |
| C→S | `subscribe_channel` | Receive full events for one channel (visible channels only) |
| S→C | `subscribed_channel` | Channel subscription acknowledged; replay begins |
| C→S | `unsubscribe_channel` | Stop receiving full events for a channel (reverts to stubs) |
| S→C | `unsubscribed_channel` | Channel unsubscribe acknowledged |
| S→C | `event` | A canonical event **or** a redacted stub |
| C→S | `heartbeat` / S→C `heartbeat_ack` | Liveness |
| C→S | `typing` / S→C `typing` | Ephemeral typing indicator (home-server local) |
| S→C | `read_state` | Another session updated read state |
| S→C | `presence` | A shared-community user's presence or custom status changed |
| S→C | `error` | Non-fatal operation error |

## 4. Operations

### 4.1 `hello` (S→C)

```json
{ "op": "hello", "d": { "gateway_version": "v1", "heartbeat_interval_ms": 30000, "server_time": "2026-12-17T12:00:00.000Z" } }
```

### 4.2 `identify` (C→S) and `ready` (S→C)

```json
{
  "op": "identify",
  "d": {
    "token": "<access_token>",
    "device_id": "dev_01JCKZ8Q4M2X9R7T3V5W6Y8B9M",
    "client": { "name": "linoa-web", "version": "0.3.0" }
  }
}
```

- The token MUST be sent in the `identify` frame, never in the URL query string.
- On failure the server sends `error` (`unauthorized`) and closes with code 4000 (or 4004 for an expired token).

`ready`:

```json
{
  "op": "ready",
  "d": {
    "session_id": "ses_01JCKZ8Q4M2X9R7T3V5W6Y8BAN",
    "user": {
      "user_id": "usr_01JCKZ8Q4M2X9R7T3V5W6Y8B2D",
      "handle": "alice@server-a.example",
      "display_name": "Alice",
      "avatar": null
    },
    "communities": [
      {
        "community_id": "com_01JCKZ8Q4M2X9R7T3V5W6Y8B3E",
        "latest_seq": 128
      }
    ]
  }
}
```

- `communities` lists the user's active memberships and the home server's latest known sequence for each.

### 4.3 `subscribe` (C→S) and `subscribed` (S→C) — Community Stream

```json
{ "op": "subscribe", "d": { "community_id": "com_01JCKZ8Q4M2X9R7T3V5W6Y8B3E", "since_seq": 120 } }
```

- `since_seq` (optional): the last community `seq` the client has durably applied (including stubs).
  - If provided, the server replays all stream items with `seq > since_seq` in ascending order, then streams live seamlessly.
  - If omitted, only items with `seq` greater than the server's current `latest_seq` are sent (live only).
- `subscribed`:

```json
{ "op": "subscribed", "d": { "community_id": "com_01JCKZ8Q4M2X9R7T3V5W6Y8B3E", "latest_seq": 128, "replaying": true } }
```

**What the community stream contains** (every `seq` position exactly once, in strictly increasing order):

- **Community-scoped events** in full: `community.*`, `role.*`, `member.*`, `channel.created`, `channel.updated`, `channel.deleted`.
- **Channel-scoped events** (`message.*`, `reaction.*`):
  - for channels this connection has **subscribed** via `subscribe_channel` AND the user can view → in full;
  - for all other channel-scoped positions (unsubscribed channels, or channels the user cannot view) → a **redacted stub**:

```json
{ "community_id": "com_01JCKZ8Q4M2X9R7T3V5W6Y8B3E", "seq": 128, "type": "redacted" }
```

- Stubs carry only `community_id`, `seq`, and `type: "redacted"`. They preserve the contiguous cursor without revealing content, channel, actor, or event type.
- Server serialization guarantees that replay and live traffic for a community are ordered and non-overlapping per connection: if a channel subscription starts mid-replay, the server sends each `seq` position once with the representation appropriate at send time.
- **Replay bound**: if `latest_seq - since_seq > limits.gateway_replay_max`, the server MUST NOT replay; it sends `error` with code `replay_too_large` and `latest_seq`, and the client catches up via REST (`GET /api/v1/communities/{id}/events?since=`) before subscribing again.
- Errors: `not_found`, `not_member`, `replay_too_large`.

### 4.4 `unsubscribe` / `unsubscribed`

```json
{ "op": "unsubscribe", "d": { "community_id": "com_01JCKZ8Q4M2X9R7T3V5W6Y8B3E" } }
```

Server acknowledges with `{ "op": "unsubscribed", "d": { "community_id": "..." } }` and stops sending that community's stream (and drops its channel subscriptions). Events already in flight may arrive; clients dedupe by `event_id` / `seq`.

### 4.5 `subscribe_channel` (C→S) and `subscribed_channel` (S→C) — Channel Stream

```json
{ "op": "subscribe_channel", "d": { "channel_id": "chn_01JCKZ8Q4M2X9R7T3V5W6Y8B4F", "since_seq": 350 } }
```

- The client MUST already be subscribed to the channel's community on this connection.
- The user MUST be able to view the channel; otherwise the server responds `error` (`forbidden`) and does NOT subscribe.
- `since_seq` (optional): the last channel-scoped event `seq` the client has applied for this channel from live streaming. If provided, the server replays channel-scoped canonical events of this channel with `seq > since_seq` (ascending) up to the current position, then streams live. If omitted, only new live channel events are sent.
  - Note: history before the subscription is normally loaded via REST `GET /api/v1/channels/{channel_id}/messages` (lazy loading). The client then sets `since_seq` to the highest `seq` seen in that history before subscribing, so no events are skipped between the REST page and the live stream.
- `subscribed_channel`:

```json
{ "op": "subscribed_channel", "d": { "channel_id": "chn_01JCKZ8Q4M2X9R7T3V5W6Y8B4F", "latest_seq": 355, "replaying": true } }
```

- While the channel is subscribed, the community stream delivers this channel's canonical events **in full** (instead of stubs) at their community `seq`. There is still exactly one frame per `seq`.
- **Replay bound**: if `latest_seq - since_seq` exceeds `limits.gateway_replay_max`, the server responds `error` with code `replay_too_large`, `channel_id`, and `latest_seq`; the client catches up via `GET /api/v1/channels/{channel_id}/messages?after_seq=...`.
- If the user loses view permission (role change, channel visibility change), the server MUST immediately stop delivering full events for that channel, revert it to stubs, and send `error` (`forbidden`, `channel_id`). Clients MUST drop cached channel content they can no longer view.
- Errors: `not_found`, `not_member`, `forbidden`, `replay_too_large`.

### 4.6 `unsubscribe_channel` / `unsubscribed_channel`

```json
{ "op": "unsubscribe_channel", "d": { "channel_id": "chn_01JCKZ8Q4M2X9R7T3V5W6Y8B4F" } }
```

After `unsubscribed_channel`, future channel-scoped positions for that channel are delivered in the community stream as redacted stubs again.

### 4.7 `event` (S→C)

```json
{ "op": "event", "d": { "event": { "event_id": "evt_...", "seq": 128, "type": "message.created", "...": "..." } } }
```

or a stub:

```json
{ "op": "event", "d": { "event": { "community_id": "com_...", "seq": 128, "type": "redacted" } } }
```

- **Ordering**: per community and connection, `event` frames cover strictly increasing `seq` positions (full events or stubs), with no duplicates and no gaps within a live subscription stream. Different communities are not ordered relative to each other.
- **Delivery guarantee**: at-least-once across reconnects (replay can resend). Clients MUST:
  - handle stubs by advancing their community cursor (`seq`) without materializing content;
  - dedupe canonical events by `event_id`; ignore any item with `seq <= last_applied_seq`;
  - if `seq > last_applied_seq + 1`, pause and perform REST catch-up (`GET /api/v1/communities/{id}/events?since=`) before continuing;
  - for canonical events, apply them in `seq` order (verify signature where required by the client model).
- Events are only sent for communities the user is a member of. After a user is removed (kick/ban/leave), the server sends any pending membership-removal event, then may terminate the community subscription and send an `error`/`unsubscribed` for it.

### 4.8 `heartbeat` (C→S) and `heartbeat_ack` (S→C)

- The client MUST send `{ "op": "heartbeat", "d": {} }` every `heartbeat_interval_ms` (a small random jitter is RECOMMENDED).
- The server replies with `{ "op": "heartbeat_ack", "d": { "server_time": "..." } }`.
- If the server receives no heartbeat within `2 × heartbeat_interval_ms`, it closes with 4002. If the client receives no ack for two intervals, it closes and reconnects.

### 4.9 `typing` (C→S and S→C)

Client:

```json
{ "op": "typing", "d": { "channel_id": "chn_01JCKZ8Q4M2X9R7T3V5W6Y8B4F" } }
```

Server broadcasts to other connected sessions **hosted on the same home server** for users who are members of the community and can view the channel:

```json
{ "op": "typing", "d": { "channel_id": "chn_01JCKZ8Q4M2X9R7T3V5W6Y8B4F", "actor": "bob@server-b.example", "expires_at": "2026-12-17T12:00:06.000Z" } }
```

- Typing is ephemeral: not persisted, not acknowledged, not replayed, and **not federated** in v0.2 (typing indicators are visible only to other sessions connected to the same home server as the sender; the home server relays them locally for its own members who can view the channel. Cross-server typing is reserved).
- Servers SHOULD rate-limit typing frames (e.g., forward at most once per 3 seconds per user/channel) and MUST only relay for channels the actor can view and send to.
- Clients send `typing` when the user starts/stops typing or periodically while actively typing (recommended every ~5 seconds); indicators expire after ~6 seconds.

### 4.9.1 `presence` (S→C)

```json
{ "op": "presence", "d": { "user_id": "usr_...", "handle": "alice@server-a.example", "presence": "online", "status_text": "Focus mode", "status_emoji": "🎧" } }
```

- `presence` is one of `online`, `idle`, `dnd`, or `offline` (effective presence; `invisible` users appear `offline` to others).
- Sent to sessions of users who share at least one community with the subject when the subject connects, disconnects, or updates their presence preference or custom status. Presence is local to the home server in v0.2 and is not federated.

### 4.10 `read_state` (S→C)

```json
{ "op": "read_state", "d": { "channel_id": "chn_01JCKZ8Q4M2X9R7T3V5W6Y8B4F", "last_read_seq": 128 } }
```

Sent to the user's other sessions when one session updates read state via `PUT /channels/{channel_id}/read`.

### 4.11 `error` (S→C)

```json
{ "op": "error", "d": { "code": "replay_too_large", "message": "...", "community_id": "com_...", "latest_seq": 128 } }
```

- Non-fatal errors refer to a specific operation; the connection stays open. Fatal errors are followed by a close.

## 5. Close Codes

| Code | Meaning | Client action |
|---|---|---|
| 4000 | Authentication failed / identify timeout | Re-authenticate, do not reconnect blindly |
| 4001 | Invalid frame or protocol violation | Fix client; reconnect with backoff |
| 4002 | Heartbeat timeout | Reconnect with backoff |
| 4003 | Rate limited | Reconnect after `Retry-After` |
| 4004 | Access token expired | Refresh token, reconnect, re-identify |
| 4005 | Server restarting / shutting down | Reconnect with jittered backoff |

## 6. Reconnect and Catch-Up

On any disconnection the client reconnects, identifies, and re-subscribes each community with `since_seq = community_applied_seq` (from its local store). For the channel currently open, it reloads history via REST if needed and calls `subscribe_channel` with the highest channel `seq` it has applied (or without `since_seq` after fetching history).

- If community replay succeeds, the client applies events/stubs and is caught up.
- If `replay_too_large`, the client pages through `GET /api/v1/communities/{id}/events?since=...` (events + stubs) until `has_more` is false, applies them, then subscribes with the new cursor.
- For a channel gap, the client uses `GET /api/v1/channels/{id}/messages?after_seq=...` (paginated) or re-subscribes with `since_seq`.
- Replays are idempotent: clients dedupe by `event_id` and compare `seq`.

The gateway is an optimization for latency, not the source of truth: a client that cannot use the gateway can still sync entirely via the REST endpoints (community stream + channel history).

## 7. Security Notes

- TLS (`wss://`) is REQUIRED except on loopback development addresses.
- The access token MUST NOT appear in URLs, logs, or query strings.
- Connections are per user/device; a server SHOULD cap concurrent connections per user and per IP and close idle unauthenticated connections after 30 seconds.
- Channel subscriptions are checked against channel visibility on subscribe and revoked immediately if visibility is lost. Servers MUST NOT send full channel events to sessions whose user cannot view the channel.
- The gateway never accepts state mutations other than ephemeral typing; all writes go through the Client API with its permission checks and idempotency.
