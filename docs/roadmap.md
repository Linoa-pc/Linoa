# Linoa Roadmap

This roadmap tracks the path from the protocol specification to a working federated Linoa. Dates are targets, not commitments.

## Phase 0 — Protocol Specification v0.2 (current)

**Status:** Draft revision complete (2026-12-17)

- [x] Linoa Protocol v0.1 initial draft (`docs/spec/00`–`10`)
- [x] Protocol v0.2 revision: verifiable redaction, origin signatures, origin epochs, visibility stubs, key history/recovery, MLS sequencer, KeyPackage claims, DM consent, role hierarchy, lifecycle, host migration, push, discovery, schemas/examples
- [ ] Community review and feedback on the v0.2 draft
- [ ] Protocol v0.2 final / errata

**Exit criteria:** implementers can build a compatible server and client from the spec alone.

## Phase 1 — Single-Server MVP

**Goal:** a working self-hosted chat server and web client for a single server, following the protocol.

- **Linoa Server** (Go): accounts/sessions/devices, account security (password change, recovery codes, TOTP), communities, channels (incl. overrides), roles & hierarchy, messages, reactions, edits/deletes with redaction, attachments, avatars/icons, read state, gateway (community stream + channel subscriptions), event log with payload hashes and signatures, server descriptor with key history, WebFinger, local directory.
- **Linoa Client** (TypeScript web client): auth, community/channel navigation, lazy channel history, messaging, reactions, members/roles/permissions (basic), settings, local cache, outbox, identity key support.
- **Linoa-test**: local single-server dev harness; protocol conformance checks for Server Core and Client roles; schema validation fixtures.

**Exit criteria:** two users can chat in a self-hosted community with attachments, edits, reactions, verified redaction, and offline-tolerant sending; single server passes the core conformance tests.

## Phase 2 — Host-Based Federation (3-server demo)

**Goal:** the federation example from the project brief works end-to-end, with visibility and anti-fabrication guarantees.

1. Server A hosts community `!gaming@server-a.example`.
2. Alice (Server A), Bob (Server B), Carol (Server C) are members.
3. Bob joins from Server B through the signed join flow; his home server never changes.
4. Messages, reactions, edits, redaction, role changes, timeouts, and moderation cross servers in order; each event carries host authority + origin signatures.
5. Restricted channels are invisible to non-audience servers/clients via stubs; channel history is fetched lazily by audience servers.
6. Offline catch-up works via inbox + pull streams; host downtime leaves participants read-only; backup-restore epoch rotation is tested.

- **Linoa Federation** (Go): key history & rotation proofs, discovery, join/leave flow, signed submission queue with `origin_epoch`/`origin_seq`, visibility-filtered delivery/stubs, channel history, moderation, allow/block lists, attachments/media relay, migration procedure.
- **Linoa-test**: docker-compose sandbox with Server A/B/C, seeded users, the Gaming community demo, restricted-channel fixtures, multi-server integration/conformance tests (including redaction, origin verification, epoch conflicts, host migration).
- **Linoa Client**: multi-account / multi-community support, channel subscription management, federation badges in the UI.

**Exit criteria:** 3-server demo passes automated and manual federation tests including host outage/recovery, retries, duplicate suppression, visibility stubs, redaction across replicas, and blocked-server policy.

## Phase 3 — E2EE Private Conversations (MLS)

**Goal:** DMs and group DMs with end-to-end encryption per the v0.2 E2EE profile.

- **Linoa Client**: MLS implementation/integration (RFC 9420), device keys, identity keys & device certificates, KeyPackage claiming/management, sequencer ordering & gap handling, envelope encryption/decryption, DM requests UI, peer block lists, device verification UI.
- **Linoa Server / Federation**: KeyPackage publication/claims with rate limits and last-resort, sequencer & deliver endpoints, per-user mailboxes, per-device acknowledgements, DM policy/request quarantine, TTL retention.
- **Linoa-test**: E2EE interop and security tests (concurrent commits serialized by sequencer, tampering, replay, device revocation, KeyPackage drain attempts, DM request quarantine, mailbox retention).

**Exit criteria:** remote users can DM and form group DMs across servers with MLS; servers store only opaque ciphertext; revoked/uncertified devices are surfaced; DM consent policy is enforced without decryption.

## Phase 4 — Voice & Video (Linoa Voice)

**Goal:** WebRTC-based voice/video with voice channels and screen sharing.

- Signaling over Linoa Protocol (new event/gateway/signaling spec section)
- TURN relay support, mesh for small calls, SFU for larger calls
- Voice channel presence, mute/deafen, screen share
- E2EE media (insertable streams) investigated for private calls

**Exit criteria:** cross-server voice channel and 1:1/group DM calls work, with documented TURN and SFU deployment guidance.

## Phase 5 — Distributed Communities & Ecosystem

**Goal:** the reserved replicated authority mode and broader ecosystem.

- Replicated community authority (`authority.mode = "replicated"`): replicated log/consensus, multi-replica delivery, failover, authority change payloads
- Host equivocation detection: host-signed checkpoints and participant gossip with stored proofs are implemented in the reference server; a global transparency log and non-repudiation gossip remain future work
- Sequencer handoff for E2EE conversations
- Additional clients: desktop (Tauri/Electron), mobile (iOS/Android) with content-free wake-up push
- Account migration between home servers anchored by identity keys
- Command execution engines and richer ecosystem integrations (reference server includes bot accounts with slash-command registration/autocomplete, webhooks, custom emoji, threads, and search)
- Third-party server implementations and conformance suite publication

## Repository Layout (Planned)

```
D:\Linoa (public, AGPL-3.0)
├── docs/spec/      Linoa Protocol specification (this phase)
├── docs/roadmap.md
├── server/         Linoa Server (Go) + Linoa Federation module
├── client/         Linoa Client (TypeScript)
└── voice/          Linoa Voice (future)

D:\Linoa-test (integration sandbox)
├── compose/        multi-server docker-compose environments
├── e2e/            federation/e2ee test scenarios
└── demo/           federation example UI / data seed
```
