# 09 — Versioning, Extensions, and Future Replication Hooks

This document defines how Linoa Protocol evolves without breaking interoperable implementations, and specifies the wire-level hooks reserved for a future **distributed (replicated) community** authority.

## 1. Version Identifiers

- The protocol version is a `MAJOR.MINOR` string. This document defines **`0.2`** (draft; pre-1.0 versions may change incompatibly with notice).
- Each server advertises supported protocol versions in its descriptor (`protocol.versions`, newest first), e.g. `["0.2"]`.
- HTTP endpoint groups carry an API major version in the path:

  | Surface | Path | Major |
  |---|---|---|
  | Client API | `/api/v1` | 1 |
  | Federation API | `/federation/v1` | 1 |
  | Gateway | `/gateway/v1` | 1 |

  Breaking changes to request/response semantics increment the path major (`/api/v2`, ...). Pre-1.0 protocol drafts use path `v1` until a breaking API change requires `v2`.

## 2. Version Negotiation

### 2.1 Server-to-Server

- Federation requests SHOULD include the header `Linoa-Version: <version>` (e.g., `0.2`).
- A host MUST reject requests that declare an unsupported version with `400 version_unsupported` and MUST NOT interpret the body.
- Before/while interacting with a peer, a server reads the peer's descriptor `protocol.versions`. If no protocol version is shared, the server MUST refuse to process requests with `400 version_unsupported`.

### 2.2 Client-to-Server

- The client fetches the home server descriptor (`/.well-known/linoa`) and checks `protocol.versions`, `protocol.features`, `e2ee.cipher_suites`, and `registration`.
- If the client supports no common protocol version, it MUST refuse to connect and tell the user the server is incompatible.
- Gateway version is negotiated by the `/gateway/v1` path; the `hello` frame also reports `gateway_version`.

## 3. Feature Flags

Feature flags are strings in `protocol.features`. Implementations MUST ignore flags they do not recognize. Unknown flags never require action.

| Flag | Meaning | Status in v0.2 |
|---|---|---|
| `federation.host` | Server can host communities for remote members | Defined |
| `federation.participant` | Server can join local users to remote communities | Defined |
| `e2ee.mls` | Server implements E2EE Relay profile (identity/device keys, KeyPackage claims, sequencer, envelopes, mailbox, DM policy) | Defined |
| `attachments` | Server supports federated attachments and media (avatars/icons) | Defined |
| `push.wakeup` | Server can dispatch content-free wake-up push notifications | Defined |
| `discovery.directory` | Server exposes the public directory endpoint `GET /api/v1/discover/communities` | Defined |
| `voice.webrtc` | Voice/video channel signaling over the gateway and host-relayed federation signaling ([11-voice.md](11-voice.md)) | Defined |
| `oauth.pkce` | OAuth 2.0 Authorization Code + PKCE for external clients and integrations ([05-client-api.md](05-client-api.md) §11) | Defined |
| `federation.replicated` | Server supports replicated community authority mode | Reserved |
| `e2ee.channel-encryption` | E2EE community channels | Reserved |
| `search` | Server-side search endpoint | Reserved |
| `x-<vendor>-<feature>` | Vendor extension flag | Reserved pattern |

Extension feature flags MUST use the `x-` prefix. A peer MUST NOT assume an unlisted feature is supported.

## 4. Compatibility Rules

### 4.1 Additive Changes Within a Major Version

Within a protocol minor version (and within API path `v1`), changes are additive only:

- New optional fields MAY be added to objects and requests.
- New event types MAY be added (hosts reject unknown types on submission; participants/clients tolerate them on receipt — see [02-events.md](02-events.md) §10).
- New endpoints MAY be added.
- New error codes MAY be added. Receivers MUST treat unknown error codes as a generic error of the corresponding HTTP status and MUST NOT crash or retry non-retryable 4xx blindly.
- New gateway `op` values or fields MAY be added; unknown ops/fields MUST be ignored.

### 4.2 Receiver Requirements

- **Unknown JSON fields** MUST be ignored (and preserved when storing/relaying signed objects verbatim, because signatures cover the canonical core derived from the received fields).
- **Unknown event types** MUST be accepted, stored as events (with the standard envelope, `payload_sha256`, `origin_signature`, and authority signature), and served as part of the log by participant servers and relays; clients MUST ignore them gracefully. Hosts reject unknown types at submission.
- **Unknown permissions** MUST be ignored in permission evaluation and preserved in stored roles.
- **Unknown notification types** in inbox deliveries MUST be ignored.
- **Unknown envelope `content_type`** values MUST be stored and relayed opaquely by E2EE relays.
- Servers MUST NOT reject a request solely because it carries an unknown optional field or extension member.

### 4.3 Extension Naming

- **Event types**: `x-<vendor>-<name>` (e.g., `x-linoa-polls-poll.created`) or reverse-domain prefixed (`com.example.polls.created`). The canonical name is lowercase ASCII with dots, hyphens, underscores. The type `redacted` is reserved for visibility stubs and MUST NOT be used for canonical events.
- **Event payload fields, request/response fields**: prefix with a vendor namespace, e.g., `"x_linoa_polls": {...}` or use an object under a namespaced key.
- **WebFinger relations and properties**: URN namespace `urn:linoa:*` for core; vendors use `urn:x-<vendor>:*` or their own URN/URL namespace.
- **Feature flags**: `x-<vendor>-<feature>`.

### 4.4 Deprecation

- Deprecated fields, endpoints, or event types are documented in a new minor draft and MUST remain supported for at least one minor version after deprecation before removal in the next major version.
- Servers SHOULD advertise deprecation through documentation and SHOULD NOT break peers during a deprecation window.

## 5. Reserved Extension Points (Declared in v0.2)

The following fields are reserved now so future features do not require reshaping the envelope:

| Point | Where | Reserved for |
|---|---|---|
| `actor_signature` | Event envelope | Optional user identity-key signature over content events; future enforcement |
| `causality` | Event envelope | Replicated authority causal dependencies (DAG parents, vector clocks) |
| `signatures[]` roles other than `authority` | Event envelope | Replica/attester signatures in replicated mode |
| `authority.mode` values beyond `"host"` | Community descriptor | `"replicated"` and future authority models |
| `authority.replicas` | Community descriptor | Replica server list in replicated mode |
| `content_type` values beyond `"application/mls"` | E2EE envelope | Future E2EE message formats |
| `identity_key` and migration proofs | Actor profile, reserved event types | Account migration between home servers |
| Sequencer handoff | E2EE conversation model | Sequencer failover or re-homing |
| `x-*` hook points on events/requests | Everywhere | Third-party extensions |

## 6. Distributed Community (Future v2) Design Contract

v0.2 fixes the data model so that a future **replicated authority** mode can be added without changing clients. Host-to-host migration is already defined in v0.2 ([04-federation-api.md](04-federation-api.md) §12).

### 6.1 What Stays the Same

- **Event envelope shape**: `event_id`, `community_id`, `seq`, `type`, `actor`, `origin_server`, `origin_epoch`, `origin_seq`, `channel_id`, `created_at`, `payload`, `payload_sha256`, `origin_signature`, optional `actor_signature`, `signatures`, optional `causality`.
- **Event IDs** are globally unique regardless of which server minted them (ULIDs).
- **Event types and payloads** (messages, memberships, roles, redaction) are unchanged.
- **Client sync model**: clients consume a contiguous per-community sequence (full events + stubs) and fetch channel content lazily. `seq` remains an authority-provided, strictly increasing, contiguous order token. A replicated profile may define how replicas agree on `seq` (e.g., a replicated log/consensus gives a log index; a DAG-based design would need a new ordering profile and client rules).
- **API shape**: pull (`since=seq`), event submission, visibility stubs, and inbox delivery concepts remain; the **authority target** (which servers accept writes and hold replicas) changes.

### 6.2 What Changes in Replicated Mode

- **Authority**: `authority.mode` becomes `"replicated"` with `replicas: [<server>, ...]` (and future policy fields such as quorum, replication factor, failure rules). The host field becomes advisory or is replaced.
- **Writers/Replicas**: multiple servers may accept submissions and append events; events carry additional signatures in `signatures[]` with roles such as `"replica"`. Clients and peers verify the signature set according to the replicated profile's rules (rather than requiring exactly one `authority` signature from `authority.host`).
- **Ordering**: replicas agree on the sequence (e.g., consensus log index) or the profile defines a deterministic merge order. `seq` remains contiguous and total within the community.
- **Delivery targets**: all replicas maintain the full log; they may also serve pull and push events to participant servers. Participants can pull from any replica (failover).
- **Causality**: `causality` may carry explicit causal references (e.g., `{ "parents": ["evt_...", ...] }`) for DAG-based profiles.
- **Authority changes**: `community.authority_changed` (introduced for host-to-host migration in v0.2) is the extension point for transitions from `host` to `replicated`, adding/removing replicas, or re-homing a host. Future payloads may add replica sets and quorum rules; clients refresh the descriptor and continue reading the same community ID and event log.

### 6.3 What Must Not Be Assumed by v0.2 Implementations

- Clients MUST NOT hard-code that `authority.host` is the only server ever allowed to sign events; they SHOULD read `authority` from the descriptor and apply the mode-specific verification rule for the modes they support (v0.2: `"host"`; unknown modes → treat the community as unsupported and tell the user).
- Participant servers MUST NOT assume `seq` is assigned by a single server forever; transport and storage treat `seq` as an opaque integer order token.
- Implementations SHOULD NOT use `event_id` structure (ULID timestamp) for ordering or deduplication logic; dedupe keys are the full `event_id` string and `(origin_server, origin_epoch, origin_seq)` for submissions.

## 7. Custom Server Implementations

The protocol is explicitly designed so third parties can implement **Linoa Server** (or a compatible server) independently:

- The spec is self-contained in this directory plus the JSON Schemas in [`schemas/`](schemas/).
- Conformance can be tested black-box against the endpoints in [04-federation-api.md](04-federation-api.md) and [05-client-api.md](05-client-api.md). A shared conformance suite is planned in the `Linoa-test` workspace.
- Implementations MUST advertise their supported versions, features, key history, and E2EE cipher suites accurately in the server descriptor; they MUST NOT claim features they do not implement.
- Behavior not specified here is implementation-defined, but observable wire formats and semantics defined in this spec are normative.
