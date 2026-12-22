# 11 — Linoa Voice: Voice & Video Signaling Profile

Linoa Voice carries real-time voice and video calls for community channels as WebRTC mesh sessions whose signaling travels over Linoa Protocol. Media flows directly between participants (peer-to-peer WebRTC, DTLS-SRTP); Linoa Server only relays signaling metadata and never inspects or mixes media in this profile.

## 1. Scope

Normative in v0.2 (feature `voice.webrtc`):

- Ephemeral, **host-authoritative** voice rooms keyed by `channel_id` within a community.
- Client↔home-server signaling over the WebSocket gateway.
- Home-server ↔ host-server signaling relay for remote community members (clients still connect only to their home server).
- Mesh WebRTC negotiation (offer/answer/ICE) carried as opaque signaling payloads.
- Membership and channel-visibility authorization enforced by the community host on join and on every relayed message.

Not in this profile (reserved):

- SFU media routing, TURN credential issuance, server-side recording.
- DM calls via the Linoa Voice room model (the reference client implements 1:1 and group E2EE DM mesh calls by exchanging invite/accept/offer/answer/ICE signals inside MLS application messages, using a deterministic server-less full-mesh negotiation where the lexicographically smaller handle initiates each peer connection; a server-side DM room identity and SFU remain future work).
- E2EE media (insertable streams). Clients MAY implement speaking detection locally (as the reference web client does) and screen sharing by replacing or adding the outbound video track using the existing offer/answer signaling; no additional server signaling is required for this basic mode.
- Durable room history/presence: room state is in-memory and lost on host restart; clients rejoin.

## 2. Room Model

- A room exists per `channel_id` while at least one participant is present.
- Participants are identified by full handle (`localpart@server`); the host derives `home_server` from the handle. One active voice presence per handle is kept (a second join replaces the first).
- A join is authorized only if the participant is a member of the community and can view the channel (public, allowed role, `manage_channels`, or owner).
- Room state is ephemeral. The host is the community's authority host; remote communities are joined through the caller's home server.

## 3. Gateway Signaling (Client ↔ Home Server)

All frames use the gateway envelope `{ "op": "...", "d": { ... } }`.

| Direction | Op | Payload | Meaning |
|---|---|---|---|
| C→S | `voice.join` | `{ "channel_id", "video"?: false }` | Request to join the channel's room (client has acquired local media first) |
| S→C | `voice.joined` | `{ "channel_id", "peers": [{ "handle", "video" }] }` | Join accepted; `peers` lists existing participants (excluding self) |
| S→C | `voice.peer_joined` | `{ "channel_id", "peer": { "handle", "video" } }` | Another participant joined |
| S→C | `voice.peer_left` | `{ "channel_id", "handle" }` | A participant left or disconnected |
| C→S | `voice.signal` | `{ "channel_id", "to": "<handle>", "data": <opaque JSON> }` | Relay one WebRTC signaling payload to a peer |
| S→C | `voice.signal` | `{ "channel_id", "from": "<handle>", "data": <opaque JSON> }` | Relayed signaling payload |
| C→S | `voice.leave` | `{ "channel_id" }` | Leave the room |
| S→C | `voice.left` | `{ "channel_id" }` | Left (also sent after gateway cleanup) |

- `data` is opaque to servers (typically `{ "type": "offer" | "answer" | "candidate", ... }`) and MUST be valid JSON of at most 64 KiB.
- Closing the gateway connection implicitly leaves all joined rooms, unless the same user has already rejoined a room on another active connection (the server MUST NOT let a stale connection's cleanup remove the newer membership). Clients SHOULD keep local WebRTC media alive through a transient gateway outage and rejoin on reconnect.
- Errors use the gateway `error` frame with `code` (`not_member`, `forbidden`, `not_found`, `invalid_request`, `host_unavailable`) and `channel_id`.

## 4. Federation Relay (Home Server ↔ Host)

Participant home servers call the host with signed S2S requests:

| Method & Path | Body | Response |
|---|---|---|
| `POST /federation/v1/voice/join` | `VoiceJoinRequest` | `200 { "channel_id", "peers": [...] }` |
| `POST /federation/v1/voice/signal` | `VoiceSignalRequest` | `204` |
| `POST /federation/v1/voice/leave` | `VoiceLeaveRequest` | `204` |
| `POST /federation/v1/voice/events` (host → participant home) | `VoiceEventsRequest` | `202 { "accepted": true }` |

- Join/signal/leave require the calling server (`Linoa-Server`) to equal the server part of the participant/sender handle.
- `voice/events` requires the caller to be the community's host; each event targets a local user handle and carries a pre-built gateway frame (size-limited, valid JSON). Frames for unknown/offline local users are dropped.
- Delivery of `voice.peer_joined`, `voice.peer_left`, and `voice.signal` to remote participants is best-effort (no durable queue); clients detect missing peers by timeout or rejoin.

## 5. WebRTC Negotiation (Mesh)

- The **new joiner** initiates an offer to every existing peer in `voice.joined.peers`. Existing peers answer.
- ICE candidates are exchanged through `voice.signal` and may arrive before the remote description; clients buffer them.
- Clients acquire media before sending `voice.join` and include audio tracks (and video when `video: true`). Media streams are rendered per peer.
- STUN/TURN is deployment/client configuration. Servers do not proxy media. Deployments across restrictive NATs SHOULD provide a TURN service and configure it in clients. Implementations MAY additionally expose an authenticated endpoint that returns deployment ICE servers with short-lived TURN credentials (the Linoa reference server provides `GET /api/v1/voice/ice-servers` using coturn REST-style HMAC-SHA1 credentials).
- Media uses WebRTC's mandatory DTLS-SRTP transport encryption. Additional end-to-end media encryption (insertable streams) is reserved.
- Screen sharing: a client can capture a display video track and either replace its camera video sender track (`RTCRtpSender.replaceTrack`) when already sending video, or add the track and send a new offer through the normal `voice.signal` flow. Servers treat these frames as opaque signaling.
- Client UX (reference web client): an active call occupies roughly 70% of the channel area with the selected chat in the remaining ~30%; the call stage can be toggled full screen, and any participant video or shared-screen tile can be clicked to open a full-screen stream viewer.

## 6. Recovery and Limitations

- The host room membership is in-memory: a host restart drops all rooms. Clients receive a gateway error/gap, rebuild peer connections, and rejoin.
- If the host is unreachable, remote joins and relays fail with `503 host_unavailable`.
- Signaling frames are not persisted; the call is live-only.
