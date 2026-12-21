# Linoa Protocol — Specification

**Version:** 0.2 (draft) · **Date:** 2026-12-17 · **Maintainer:** Studio NØSa · **License:** AGPL-3.0

This directory contains the normative specification of **Linoa Protocol v0.2**, the wire protocol shared by Linoa Client, Linoa Server, Linoa Federation, and future Linoa Voice / third-party implementations.

> Status: **Draft.** The specification is complete enough to begin implementation and collect feedback. Breaking changes are possible before 1.0.

## Documents

| # | Document | Contents |
|---|---|---|
| 00 | [Overview](00-overview.md) | Scope, principles, architecture roles, terminology, conformance roles |
| 01 | [Identifiers and Discovery](01-identifiers-and-discovery.md) | Server names, handles, IDs, WebFinger, server descriptor with key history, profiles/media, invite links, directory |
| 02 | [Events and Community State](02-events.md) | Event envelope, payload hash, origin/authority signatures, deletion and redaction, event types, objects, permissions, role hierarchy |
| 03 | [Authentication](03-authentication.md) | Server keys and lifecycle, rotation proofs, recovery, S2S request signing, client sessions, MFA/recovery |
| 04 | [Federation API](04-federation-api.md) | Join flow, leave/removal, submission, visibility-filtered delivery and stubs, channel history, attachments, policy, moderation, host migration |
| 05 | [Client API](05-client-api.md) | REST endpoints: auth/account security, users/identity keys, communities, channels, messages, push, media, E2EE |
| 06 | [Gateway](06-gateway.md) | WebSocket operations: community stream with stubs, channel subscriptions, replay, typing, read state |
| 07 | [Synchronization and Offline Behavior](07-sync-and-offline.md) | Ordering, community/channel cursors, origin epochs, idempotency, outbox, backup-restore recovery |
| 08 | [Security Model and E2EE](08-e2ee.md) | Trust model, MLS profile, sequencer, identity/device keys, KeyPackage claims, envelopes, DM consent, mailboxes |
| 09 | [Versioning and Extensions](09-versioning-and-extensions.md) | Version negotiation, feature flags, extension rules, future replication hooks |
| 10 | [Security Considerations](10-security-considerations.md) | Threat model, hardening requirements, privacy properties, redaction/erasure, known limitations |
| 11 | [Linoa Voice](11-voice.md) | Voice/video signaling profile: gateway ops, host-authoritative rooms, federation relay, WebRTC mesh |

Machine-readable artifacts:

- [`schemas/event.schema.json`](schemas/event.schema.json) — JSON Schema (2020-12) for the event envelope and core payloads.
- [`schemas/server-descriptor.schema.json`](schemas/server-descriptor.schema.json) — JSON Schema for `/.well-known/linoa`.
- [`examples/event-message-created.json`](examples/event-message-created.json) — canonical `message.created` event with origin + authority signatures.
- [`examples/event-message-redacted.json`](examples/event-message-redacted.json) — the same event after deletion/redaction (payload replaced, signatures still valid).
- [`examples/event-stub.json`](examples/event-stub.json) — a redacted visibility stub.
- [`examples/federation-join-request.json`](examples/federation-join-request.json) — remote join request from Server B to Server A.
- [`examples/server-descriptor.json`](examples/server-descriptor.json) — example descriptor with key history and E2EE suites.

## Key Decisions at a Glance

- **Identity**: `localpart@server` handles; WebFinger for users (`acct:`) and communities (`urn:linoa:community:`); server descriptor at `/.well-known/linoa` with permanent key history; optional user identity keys (`ikey_`) with device certificates.
- **Signature & redaction model**: signatures commit to `payload_sha256` (JCS hash of the payload) and the event core, not to payload bytes. Deleting a message replaces the payload of the message and all its edits with `{"redacted": true}` on every replica and deletes attachment blobs, while signatures remain verifiable.
- **Origin attestation**: every canonical event carries an `origin_signature` by its origin server (home server of the actor, or the host for host-originated events), persisted so hosts cannot fabricate remote users' messages. Optional `actor_signature` by the user's identity key is supported.
- **State model**: append-only, host-signed event log with contiguous per-community `seq` (starting at 1). Ordering is by `seq`; missing positions mean missed stream items, never filtered content.
- **Visibility**: redacted stubs (`{community_id, seq, type:"redacted"}`) preserve contiguous `seq` for restricted channels and unsubscribed channels. The host delivers full channel content only to servers in the channel audience (≥1 local member can view); clients receive channel content only for visible, subscribed channels.
- **Scaling / lazy loading**: gateway has a community stream (community events + stubs) plus per-channel `subscribe_channel`; client history is loaded lazily per channel via REST; community cursors and per-channel caches are separate.
- **Federation v0.2**: host-based. Participants submit signed candidates; hosts validate, assign `seq`, authority-sign, and deliver. `authority.mode = "host"`; `"replicated"` is reserved. Host-to-host migration (`community.authority_changed`) is defined.
- **Idempotency & recovery**: clients use `Linoa-Idempotency-Key`; home servers allocate `origin_epoch` + `origin_seq`, and hosts dedupe on `(origin_server, origin_epoch, origin_seq)` with ≥90-day retention. On `409 origin_seq_conflict` (e.g., after restoring an old backup) the origin server rotates its epoch and retries.
- **Key lifecycle**: descriptor keys have `status` (`active`/`retired`/`revoked`), validity windows, and `rotation_proof` chains; key history is kept permanently; lost/compromised keys require explicit operator re-trust of a new root key.
- **Permissions**: role hierarchy with anti-escalation rules enforced by the host, channel overrides (per-role allow/deny for channel-scoped permissions), member timeouts, `mention_everyone`/role mentions.
- **E2EE**: MLS (RFC 9420) with cipher suites advertised in the descriptor. Each conversation has a **sequencer** (creator's home server) assigning contiguous `envelope_seq` so MLS commits are totally ordered. KeyPackages are claimed via idempotent, rate-limited `POST .../claim` with last-resort fallback. DM consent via `dm_policy` (`open`/`requests`/`closed`), quarantined requests, and per-peer allow/block lists enforced without decrypting.
- **Account & community lifecycle**: ownership transfer, community deletion, account deletion, password change/recovery codes/optional TOTP MFA; registration policy advertised in the descriptor.
- **Privacy**: clients connect only to home; media proxied; push is a content-free wake-up; avatars/icons are federation media, never external URLs.
- **Extensions**: unknown fields/events tolerated; `x-` namespaced extensions; feature flags and versions in the descriptor.

## Normative Language

MUST / MUST NOT / REQUIRED / SHALL / SHOULD / SHOULD NOT / RECOMMENDED / MAY / OPTIONAL are interpreted per RFC 2119 and RFC 8174.

## Changelog

### 0.2 (2026-12-17) — Draft revision

Addresses review feedback on v0.1:

- **Signing & deletion**: signatures now commit to `payload_sha256` + event core; `message.deleted` triggers verifiable redaction of the message and edits and deletion of attachment blobs on all replicas; host-policy erasure via `system@<host>`.
- **Sequence vs visibility**: added redacted stubs and channel audiences; per-target filtered streams; channel history endpoint; clients never receive restricted channel content; contiguous `seq` preserved everywhere (fixes gap/catch-up loops).
- **Key history**: descriptor keys gain `status` (active/retired/revoked), validity windows, `rotation_proof` chains; permanent key history; minimum 24 h rotation overlap; explicit recovery/manual re-trust for lost/compromised keys; cipher suites advertised in descriptor (`e2ee.cipher_suites`).
- **Origin signatures & identity**: `origin_signature` required and persisted on all events (anti-fabrication by hosts); optional `actor_signature`; optional per-user identity keys (`ikey_`) with device certificates; device key IDs (`dkey_`).
- **Origin epochs**: `origin_epoch` added; dedupe key `(origin_server, origin_epoch, origin_seq)`; `409 origin_seq_conflict` triggers epoch rotation for backup-restore recovery; dedupe retention ≥ 90 days defined independent of `history_floor_seq`.
- **Scaling**: community stream + channel subscriptions, lazy channel history loading, separate community and channel cursors; participant replication scoped to channel audiences.
- **MLS ordering**: per-conversation sequencer (creator's home server) with contiguous `envelope_seq`; submit/deliver endpoints; gap handling.
- **KeyPackage claims**: side-effect-free device listing; explicit idempotent `POST .../key-packages/claim` with `claim_id`, rate limits, and last-resort package fallback.
- **DM consent**: `dm_policy` (`open`/`requests`/`closed`), quarantined request queue endpoints, per-peer allow/block lists, rate limits and quotas.
- **Permissions & channels**: role hierarchy/anti-escalation rules, channel permission overrides, member timeout, `mention_everyone` permission, role mentions validation.
- **Lifecycle**: ownership transfer, `community.deleted`, `member.profile_updated`, account deletion, password change, recovery codes, optional TOTP MFA, registration policy in descriptor.
- **Media & profiles**: avatars/icons as MediaRef attachments (no external URLs), media response hardening (`nosniff`, `Content-Disposition: attachment`, sandbox CSP), attachment download authorization by channel audience.
- **Policy**: blocking no longer bans existing members (suspension until unblock); attachment auth/redaction rules.
- **Discovery & invites**: server-local public directory endpoint, invite link formats, `GET /federation/v1/invites/{code}`.
- **Host migration**: `community.authority_changed` with export/import procedure, old-host `301 moved`, participant switch.
- **Push notifications**: content-free wake-up model with `/push/subscriptions` and UnifiedPush recommendation.
- **Server administration**: the first registered account on a fresh server becomes the server administrator (`is_server_admin`) even when registration is initially closed/invite; first-run setup endpoints (`GET/POST /api/v1/server/setup`, `PATCH /api/v1/server/settings`) manage server display name, description, registration policy, and public directory enablement; descriptor gains `setup_required` and is re-signed dynamically from server settings; the admin client presents a first-run setup wizard.
- **History**: explicitly all members see all available history of channels they can view (no per-member cut-off).
- **Consistency fixes**: unified Idempotency-Key requirements, removed drafting notes, clarified typing scope, reserved `redacted` type, added missing ID prefixes (`ep_`, `psh_`, `ikey_`, `clm_`), added examples for redacted events and stubs.

### 0.1 (2026-12-17) — Initial draft

Identity/discovery, event model, authentication, host-based federation, client API, gateway, sync/offline behavior, E2EE profile, versioning hooks, security considerations, schemas and examples.

## Feedback

Please open an issue or discussion in the Linoa repository. For security issues, follow [10-security-considerations.md](10-security-considerations.md) §11.
