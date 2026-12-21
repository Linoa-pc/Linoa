# Linoa Protocol v0.2 — Overview

| | |
|---|---|
| **Specification** | Linoa Protocol |
| **Version** | 0.2 (draft) |
| **Date** | 2026-12-17 |
| **Maintainer** | Studio NØSa |
| **License** | AGPL-3.0 (part of the Linoa repository) |
| **Status** | Draft — not yet implemented |
| **Supersedes** | v0.1 (draft) — see the changelog in [README.md](README.md) |

## Abstract

Linoa is a federated, self-hostable communication platform. This document defines **Linoa Protocol v0.2**, the common wire specification that any Linoa Server, Linoa Client, or Linoa Federation implementation follows.

The protocol is **independent of any particular server implementation**. Linoa Server is the reference implementation, but any third party may implement the protocol in another language or architecture.

## 1. Scope

Linoa Protocol v0.2 specifies:

- **Identity and discovery** — user and community handles, object identifiers, WebFinger discovery, server descriptors with key history, public directory endpoints, invite links.
- **Events** — the immutable, host-signed event log that is the single source of truth for a community, with origin signatures, payload-hash commitments, and verifiable redaction.
- **Visibility and ordering** — contiguous community sequence numbers preserved for every recipient via redacted stubs; per-channel visibility and lazy loading.
- **Authentication** — server keys with rotation history and recovery, signed server-to-server requests, client sessions, devices, account security (password change, recovery codes, optional TOTP MFA).
- **Federation** — host-based federation: cross-server membership, event submission, delivery, catch-up, visibility filtering, cross-server moderation, server allow/block policy, attachments, host migration (authority transfer).
- **Client API** — the REST API between a Linoa Client and its home server, including push notification subscriptions.
- **Gateway** — the real-time WebSocket protocol with community and per-channel subscriptions.
- **Synchronization and offline behavior** — ordering, cursors, retries, idempotency, outbox semantics, origin epochs and backup-restore recovery.
- **End-to-end encryption profile** — the E2EE trust model, device keys, identity keys, KeyPackage claiming, DM consent policy, a per-conversation sequencer for MLS commit ordering, and encrypted envelopes.
- **Versioning and extension points** — capability negotiation and the hooks reserved for a future replicated (distributed) community authority.

### 1.1 Out of Scope for v0.2

- **Voice & Video signaling and media transport** (Linoa Voice, [11-voice.md](11-voice.md)): WebRTC mesh signaling for community channels, host-authoritative voice rooms, and home-server federation relay.
- **Distributed (multi-writer) community replication.** v0.2 defines `authority.mode = "host"` and host-to-host migration (`community.authority_changed`); replicated authority (`"replicated"`) remains reserved.
- **Server-side message search.** Clients search their local cache; a search endpoint is reserved.
- **Account migration between home servers.** Identity keys and stable user IDs are reserved to make it possible later, but no migration protocol is defined.
- **Rich presence, threads-as-containers, webhooks/bots.** (Custom emoji and stickers are implemented as an extension; see [05-client-api.md](05-client-api.md) §4.10.)
- **Encrypted attachments in DMs and E2EE community channels** (reserved; design hooks defined).
- **Host equivocation proofs** (checkpoints / transparent log gossip). Recognized as a future concern.

## 2. Design Principles

Linoa is built on five principles. The protocol implements them as follows:

| Principle | Protocol mechanism |
|---|---|
| **Decentralization** | Any server can host communities and users; there is no global registry or central broker. DNS + WebFinger + server descriptors are the only discovery roots. Discovery directories are server-local and optional. |
| **Privacy** | Clients connect only to their home server; the home server is the network egress (remote servers never see client IP addresses). Private conversations are end-to-end encrypted and relayed as opaque envelopes. Push notifications carry no content. |
| **Self-hosting** | A single server binary with a hostname, TLS, and a persistent store is a complete, interoperable Linoa node. No external service is required. |
| **Interoperability** | All state is a signed event log exchanged over a small, versioned HTTPS API. Unknown fields and extension event types are tolerated. |
| **Open Source** | The specification, schemas, and reference implementations are public under AGPL-3.0. |

## 3. Relationship to Other Protocols

Linoa Protocol is an **independent specification**. It borrows proven ideas from ActivityPub (WebFinger, actor discovery, server-to-server delivery), Matrix (federation, event DAG concepts, room state), and AT Protocol (portable identity concepts), and uses **MLS (RFC 9420)** for group end-to-end encryption. It does not claim wire compatibility with any of them.

## 4. Architecture

### 4.1 Component Responsibilities

| Component | Responsibility |
|---|---|
| **Linoa Client** | UI, local cache and local encryption, notifications (via wake-up push), offline outbox. Talks only to its home server. |
| **Linoa Server** | Authentication, data storage, permission enforcement, community authority, client API and gateway, push dispatch. |
| **Linoa Federation** | Server-to-server authentication, discovery, event submission, delivery queues, catch-up synchronization, moderation and policy enforcement between servers. |
| **Linoa Voice** (future) | Audio/video media transport (WebRTC, TURN relay, SFU). Signaling will be carried over Linoa Protocol. |
| **Linoa Protocol** | The common specification defined in this directory. All implementations conform to it. |

### 4.2 Server Roles

For any given community, servers take one of two roles:

- **Host server** — the server that holds authority over the community (`authority.host`). It owns the canonical event log, membership, roles, invites, and moderation state, assigns sequence numbers, and signs every canonical event.
- **Participant server** — a non-host server that has at least one local user who is a member of the community. It submits events to the host on behalf of its users, keeps a replica of the community's event stream for its local members (see §4.3 on visibility), and delivers events to its connected clients.

A user's **home server** (where their account lives) determines which server they authenticate to. A user's home server never changes when they join a community hosted elsewhere.

For E2EE conversations, the home server of the conversation's creator acts as the **sequencer** (delivery service) that orders encrypted envelopes (see [08-e2ee.md](08-e2ee.md)).

### 4.3 Host-Based Federation (v0.2)

```
  Alice @ server-a.example          Bob @ server-b.example     Carol @ server-c.example
            │                                │                          │
            ▼                                ▼                          ▼
  ┌──────────────────────┐  signed HTTPS  ┌──────────────────────┐  ┌──────────────────────┐
  │  Server A            │◄──────────────►│  Server B            │  │  Server C            │
  │  Community Host      │   /federation  │  Home server (Bob)   │  │  Home server (Carol) │
  │  !gaming@server-a    │                └──────────────────────┘  └──────────────────────┘
  │  canonical log, seq  │◄──────────────────────────────────────────────────┘
  └──────────────────────┘
```

- The canonical log of `!gaming@server-a.example` lives on Server A.
- Bob and Carol authenticate to Server B and Server C respectively. Their servers submit events to Server A, and receive signed events from Server A via push (`POST /federation/v1/inbox`) and pull (`GET /federation/v1/communities/{id}/events`).
- **Visibility**: channel-scoped events are delivered in full only to servers that have at least one local member who can view that channel (and to clients subscribed to and able to view it). All other channel-scoped positions in the community sequence are delivered as **redacted stubs** (`{community_id, seq, type: "redacted"}`), so the sequence stays contiguous for everyone without leaking content. Participants can lazily fetch channel history for channels their users can view.
- **Origin signatures**: events submitted by a participant carry the home server's `origin_signature`, so a host cannot fabricate messages attributed to remote users. Any peer can verify it against the origin server's descriptor.
- **Redaction**: event signatures commit to `payload_sha256`, not to the payload bytes directly. On `message.deleted`, every replica replaces the payload of the original message and its edits with `{"redacted": true}` and deletes attachment blobs, while signatures remain verifiable.
- Server B and Server C keep replicas for their local members. If Server A is unreachable, participants can still serve reads from the replica; writes fail with `host_unavailable` and are queued by the client.

### 4.4 Host Migration and the Path to Distributed Communities

- **Host migration (v0.2)**: a community can move from one host server to another through an operator-driven export/import plus a `community.authority_changed` event signed by the old host and accepted (co-signed) by the new host. The `community_id` and sequence numbering continue without interruption ([04-federation-api.md](04-federation-api.md) §12).
- **Distributed authority (future)**: community metadata carries an `authority` object: `{ "mode": "host", "host": "<server>", "replicas": [] }`. Only `mode: "host"` is valid in v0.2; `"replicated"` is reserved. Events carry `origin_server`, `origin_epoch`, `origin_seq`, an optional reserved `causality` field, and a `signatures` array (v0.2 emits one `authority` signature; future modes add replica attestations).
- Clients treat `seq` as an opaque, authority-provided order token and never compute order themselves.

See [09-versioning-and-extensions.md](09-versioning-and-extensions.md) for the detailed compatibility contract.

## 5. Security Model Split

Linoa deliberately uses two different trust models:

| Context | Trust model | Who can read content | Protection |
|---|---|---|---|
| Community channels (public or restricted) | **Server-trusted** | Host server, participant servers with a local viewer of that channel, and members who can view the channel | TLS in transit, host-signed events, origin signatures, authorization on every mutation, visibility filtering + stubs |
| Private conversations (1:1 DM, group DM) | **End-to-end encrypted** | Only participants' devices | MLS group encryption with a per-conversation sequencer; servers store and relay opaque ciphertext |

Community restricted channels remain server-trusted in v0.2; applying MLS to restricted channels is a future extension enabled by the opaque-payload envelope design. See [08-e2ee.md](08-e2ee.md).

## 6. Terminology

| Term | Definition |
|---|---|
| **Server name** | The authority component identifying a server: lowercase hostname with optional port, e.g. `server-a.example`. The canonical base URL is `https://<server>`. |
| **Handle** | A globally scoped identifier of the form `localpart@server`. Written `@alice@server-a.example` for users and `!gaming@server-a.example` for communities. |
| **Localpart** | The part of a handle before `@`. |
| **User ID** | `usr_<ULID>` — a stable identifier minted by the user's home server. |
| **Community** | A Discord-like server: channels, roles, members, hosted by an authority server. ID `com_<ULID>`. |
| **Channel** | A text channel inside a community. ID `chn_<ULID>`. |
| **Event** | An immutable, signed record of a state change in a community log. ID `evt_<ULID>`. |
| **Actor** | The user handle on whose behalf an event occurs. `system@<host>` is reserved for host-policy actions. |
| **Canonical event** | An event finalized by the host server: it carries a host-assigned `event_id`, `seq`, `origin_signature`, and host authority signature. |
| **Payload hash (`payload_sha256`)** | SHA-256 of the JCS canonicalization of the original payload. Committed to by signatures; lets redaction replace the payload without invalidating signatures. |
| **Redaction** | Replacing a content-bearing event's payload with exactly `{"redacted": true}` while retaining `payload_sha256` and signatures. Triggered by message deletion. |
| **Redacted stub** | A non-canonical placeholder `{ "community_id", "seq", "type": "redacted" }` delivered in place of an event a recipient may not see or has not subscribed to. Preserves contiguous `seq` without revealing content. |
| **Sequence (`seq`)** | A contiguous, per-community integer assigned by the host, starting at 1. Defines total order within the community. |
| **Origin epoch (`origin_epoch`)** | `ep_<ULID>` — identifies a server's `origin_seq` counter namespace. Changes when a server must restart its counter (e.g., after restoring an old backup and hitting a conflict). |
| **Origin sequence (`origin_seq`)** | A strictly increasing integer within `(origin_server, origin_epoch)`, assigned by the origin server. Submission dedupe key is `(origin_server, origin_epoch, origin_seq)`. |
| **Origin signature** | Signature by the event's origin server over the candidate core (including `payload_sha256`), persisted in the canonical event so hosts cannot forge participant events. |
| **Authority signature** | Signature by the community's authority host (in `signatures[]`, role `authority`) over the canonical event core. |
| **Cursor** | A position marker: for a community, the highest contiguous `seq` applied (including stubs); for a channel, a lazily loaded history position. |
| **Channel audience** | The set of participant servers that have at least one local member able to view a given channel. Content for a channel is only delivered in full to servers in its audience. |
| **Server administrator** | The operator account for a server. The first account created on a fresh server becomes its administrator (bootstrap, regardless of registration policy) and manages server-level settings via the server admin endpoints. Distinct from community owners. |
| **Home server** | The server that hosts a user's account. |
| **Host server** | The authority server of a community. |
| **Participant server** | A non-host server with at least one local member in a community. |
| **Identity key** | Optional per-user master Ed25519 key (`ikey_<ULID>`) used to certify devices, optionally sign the user's events (`actor_signature`), and reserved as the portable anchor for future account migration. |
| **Sequencer** | The home server of an E2EE conversation's creator; assigns `envelope_seq` and relays envelopes to recipients' home servers, giving MLS commits a single order. |
| **E2EE envelope** | An opaque, encrypted protocol message relayed store-and-forward by servers. Not the same as an event. |
| **Idempotency key** | A client-generated value that lets servers safely deduplicate retried mutations. |

## 7. Conformance

The key words MUST, MUST NOT, REQUIRED, SHALL, SHOULD, SHOULD NOT, RECOMMENDED, MAY, and OPTIONAL are to be interpreted as described in RFC 2119 and RFC 8174.

The protocol defines the following conformance roles:

| Role | Requirements |
|---|---|
| **Client** | Consumes the Client API ([05](05-client-api.md)) and Gateway ([06](06-gateway.md)); maintains community and per-channel cursors, offline outbox, and visibility handling ([07](07-sync-and-offline.md)). E2EE support ([08](08-e2ee.md)) is OPTIONAL for clients that do not offer private conversations. |
| **Server Core** | Implements authentication and account security ([03](03-authentication.md)), local communities, the event model ([02](02-events.md)), Client API ([05](05-client-api.md)), Gateway ([06](06-gateway.md)), and discovery (server descriptor, [01](01-identifiers-and-discovery.md)). |
| **Federation Host** | All Server Core requirements plus the hosting side of [04-federation-api.md](04-federation-api.md): signing canonical events, origin-signature verification, join policy, visibility-aware delivery, pull endpoint, channel history, attachments, moderation, migration. |
| **Federation Participant** | All Server Core requirements plus the participant side of [04-federation-api.md](04-federation-api.md): remote membership, signed submission, inbox/stub apply, replica sync, channel audience handling. |
| **E2EE Relay** | Implements device/identity key publication, KeyPackage claiming, sequencer ordering, envelope delivery, DM consent policy, and mailbox retention ([08](08-e2ee.md)). |

A server MAY implement only Server Core (single-server deployments) and is then not federated. A fully federated server implements Server Core, Federation Host, and Federation Participant. The E2EE Relay profile is REQUIRED for federation servers once private conversations are offered; the protocol version of an implementation is advertised in its server descriptor.

## 8. Document Map

| Document | Contents |
|---|---|
| [01-identifiers-and-discovery.md](01-identifiers-and-discovery.md) | Handles, IDs, WebFinger, server descriptor (key history, E2EE suites), profiles/media, invite links, discovery |
| [02-events.md](02-events.md) | Event envelope, payload hashes, origin/authority signatures, redaction, event types, objects, permissions, role hierarchy |
| [03-authentication.md](03-authentication.md) | Server keys and lifecycle, signed S2S requests, client sessions, devices, account security |
| [04-federation-api.md](04-federation-api.md) | Federation endpoints, join/leave flow, submission, visibility-aware delivery and stubs, channel history, attachments, policy, moderation, host migration |
| [05-client-api.md](05-client-api.md) | Client API endpoints (auth, users, communities, channels, messages, push, E2EE, directory) |
| [06-gateway.md](06-gateway.md) | Gateway operations, community and channel subscriptions, replay, stubs, typing, read state |
| [07-sync-and-offline.md](07-sync-and-offline.md) | Ordering, cursors, server/client sync, origin epochs, idempotency, outbox, conflict semantics |
| [08-e2ee.md](08-e2ee.md) | Trust model, MLS profile, sequencer, device/identity keys, KeyPackage claims, envelopes, DM consent, mailboxes |
| [09-versioning-and-extensions.md](09-versioning-and-extensions.md) | Version negotiation, feature flags, extension rules, future replication hooks |
| [10-security-considerations.md](10-security-considerations.md) | Threat model, hardening requirements, privacy properties |
| [schemas/](schemas/) | JSON Schemas for the event envelope and server descriptor |
| [examples/](examples/) | Example payloads |
