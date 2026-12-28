# Linoa

**Private communication, federated by design.**

Linoa is an open-source, federated messaging and community platform — familiar like Discord, but built so that anyone can run a server, communities can span servers, and no single company sits in the middle.

Developed by **Studio NØSa** under the **AGPL-3.0** license.

> **Status:** Early implementation (Phase 1 single-server MVP in progress). The Linoa Protocol v0.2 draft is the current specification; a Go reference server (`server/`) and a TypeScript web client (`client/`) are under active development.

[日本語版 README はこちら](README.ja.md) · **Source:** https://github.com/Linoa-pc/Linoa

---

## Quick Start (Self-hosting)

Requirements: Docker with the Compose plugin, and a domain name pointing at the server.

```bash
git clone https://github.com/Linoa-pc/Linoa.git
cd Linoa
cp .env.example .env
# Edit .env: set LINOA_SERVER_NAME and LINOA_CORS_ORIGIN to your domain
docker compose up -d --build
```

Caddy is included and obtains HTTPS certificates automatically. Open `https://<your-domain>` and register — the first account becomes the server administrator. Data is stored in the `linoa-data` Docker volume.

Using your own reverse proxy or Cloudflare Tunnel instead of Caddy? Start only the server and point your proxy at `127.0.0.1:8080`:

```bash
docker compose up -d --build linoa
```

See the [self-hosting guide](https://linoa-pc.github.io/docs/self-hosting) for DNS, reverse proxy, TURN, SMTP, backups, and manual binary builds.

---

## Design Principles

1. **Decentralization** — No dependency on a specific company or central server.
2. **Privacy** — Private communication comes first.
3. **Self-hosting** — Anyone can operate their own server.
4. **Interoperability** — Different servers can communicate with each other.
5. **Open Source** — The protocol and reference implementations are open.

## Components

| Component | Role |
|---|---|
| **Linoa Client** | Desktop / web / mobile client. UI, local encryption, notifications. |
| **Linoa Server** | Reference server implementation. Authentication, storage, permissions. |
| **Linoa Protocol** | Common communication specification. Independent of any single server implementation. |
| **Linoa Federation** | Server-to-server communication and event delivery. |
| **Linoa Voice** | Voice and video communication (WebRTC-based). |

## Architecture

Linoa is **federated and self-hostable**:

- Every user belongs to a **home server**.
- A community lives on its **host server**, and users from other servers can join it as **remote members** — their home server never changes.
- The first federation model is **host-based federation**: the host server owns the community's canonical state. The protocol reserves room for a future **distributed community** model where multiple servers replicate community state.

```
      Alice @ Server A                Bob @ Server B          Carol @ Server C
            │                              │                        │
            └────────┐        ┌────────────┴────────────┐           │
                     ▼        │                         ▼           ▼
                 ┌─────────────────┐   Federation   ┌─────────────────┐
                 │   Server A      │◄──────────────►│   Server B / C  │
                 │ Community Host  │                │  Home Servers   │
                 │  !gaming        │                │                 │
                 └─────────────────┘                └─────────────────┘
```

Users' home servers never change. Only communities are shared across servers.

## Feature Areas

| Area | Highlights |
|---|---|
| **Messaging** | 1:1 and group DMs, text messages, attachments, reactions, edits/deletes, replies/threads, read state, typing indicators, search |
| **Communities** | Community creation, text channels, categories, members, roles & permissions, invite links, private channels |
| **Federated Communities** | Cross-server membership, federated channels, remote user authentication, community-level permissions, cross-server moderation, discovery, server allowlist/blocklist, remote role management |
| **Voice & Video** | Voice calls, video calls, group calls, voice channels, screen share, mic/speaker management, TURN relay |
| **Security & Privacy** | E2EE for DMs and group DMs, session & device management, key management, server-to-server authentication, rate limiting |
| **Client** | Desktop, web, mobile, notifications, multi-account, multiple server connections, themes |

Within Linoa, **public/community channels** (server-trusted) and **private DMs** (end-to-end encrypted) are treated as two distinct security models. See [docs/spec/08-e2ee.md](docs/spec/08-e2ee.md).

## Specification

The **Linoa Protocol v0.2** draft lives in [`docs/spec/`](docs/spec/):

| Document | Contents |
|---|---|
| [00-overview.md](docs/spec/00-overview.md) | Scope, terminology, conformance, architecture roles |
| [01-identifiers-and-discovery.md](docs/spec/01-identifiers-and-discovery.md) | Handles, IDs, WebFinger, server descriptor with key history, profiles/media, invites, directory |
| [02-events.md](docs/spec/02-events.md) | Event envelope, payload hashes, origin/authority signatures, redaction, event types, role hierarchy |
| [03-authentication.md](docs/spec/03-authentication.md) | Server keys, S2S signed requests, client sessions |
| [04-federation-api.md](docs/spec/04-federation-api.md) | Federation endpoints, join flow, visibility stubs, channel history, attachments, host migration |
| [05-client-api.md](docs/spec/05-client-api.md) | Client ↔ home server REST API |
| [06-gateway.md](docs/spec/06-gateway.md) | Real-time WebSocket gateway |
| [07-sync-and-offline.md](docs/spec/07-sync-and-offline.md) | Ordering, cursors, offline sync, idempotency |
| [08-e2ee.md](docs/spec/08-e2ee.md) | E2EE trust model, MLS sequencer, identity keys, KeyPackage claims, envelopes, DM consent |
| [09-versioning-and-extensions.md](docs/spec/09-versioning-and-extensions.md) | Versioning, capabilities, v2 replication hooks |
| [10-security-considerations.md](docs/spec/10-security-considerations.md) | Threat model and hardening requirements |

Machine-readable schemas and examples are in [`docs/spec/schemas/`](docs/spec/schemas/) and [`docs/spec/examples/`](docs/spec/examples/).

## Repository Layout

```
linoa/
├── docs/spec/          Linoa Protocol specification
├── server/             Linoa Server (Go) + Linoa Federation module
├── client/             Linoa Client (TypeScript)
├── deploy/Caddyfile    Caddy reverse proxy config for Docker Compose
├── Dockerfile          Multi-stage server + web client image
├── docker-compose.yml  Linoa server + Caddy quick-start deployment
├── .env.example        Self-hosting configuration template
└── .github/workflows/  CI (server tests, client build, Docker build)
```

Development and integration testing (multi-server sandbox) happen in the separate `Linoa-test` workspace.

## Development (Phase 1 MVP)

Requirements: Go 1.27+, Node.js 24+ / npm.

Run the server (SQLite, development mode):

```bash
cd server
go run ./cmd/linoa-server -listen 127.0.0.1:8080 -server localhost:8080 -registration open
# optional: serve the built web client on the same origin
# go run ./cmd/linoa-server -listen 127.0.0.1:8080 -server linoa-test.studio-nosa.live -client-dir ../client/dist
```

Server signing keys are stored as a permanent history in `<data-dir>/server-keys.json`. Rotate with `-rotate-key` (old key retired with a signed `linoa.key_transition.v1` rotation proof and 25 h overlap) or, after loss/compromise, run `-revoke-key` (marks the active key revoked and creates a new root key with `rotation_proof: null`; federation peers must then re-trust the new fingerprint manually).

The `-server` name is **pinned permanently on first boot** in `<data-dir>/server-identity.json`. Restarting the same data directory with a different `-server` value is refused, because handles, signatures, and federation identity depend on it. Use a new data directory to run a server under a new name. For a public deployment behind Cloudflare Tunnel or a reverse proxy, set `-server` to the public hostname (e.g. `linoa-test.studio-nosa.live`) while listening on loopback; descriptor endpoints automatically use `https://`/`wss://`.

Server options can also be set with environment variables (useful for containers and services): `LINOA_LISTEN`, `LINOA_SERVER_NAME` (or `LINOA_SERVER`), `LINOA_DATA_DIR`, `LINOA_CLIENT_DIR`, `LINOA_DISPLAY_NAME`, `LINOA_REGISTRATION_MODE` (or `LINOA_REGISTRATION`), `LINOA_CORS_ORIGIN`, `LINOA_TURN_URLS`, `LINOA_TURN_SECRET`, `LINOA_TURN_TTL`, plus `LINOA_SMTP_*`, `LINOA_PUSH_RELAY_*`, and `LINOA_WEBHOOKS_ALLOW_PRIVATE`. Explicit CLI flags take precedence.

For voice/video calls across restrictive NATs, configure a TURN service: pass `-turn-urls "stun:stun.example.org:3478,turn:turn.example.org:3478?transport=udp"`, `-turn-secret <coturn static-auth-secret>`, and optionally `-turn-ttl 3600` (or the `LINOA_TURN_URLS`, `LINOA_TURN_SECRET`, `LINOA_TURN_TTL` environment variables). Authenticated clients fetch `GET /api/v1/voice/ice-servers` and receive STUN URLs plus HMAC-SHA1 time-limited TURN credentials; when unconfigured, clients fall back to build-time `VITE_ICE_SERVERS` / `VITE_STUN_URL` / `VITE_TURN_*` configuration.

Run the web client:

```bash
cd client
npm install
npm run dev
# open http://localhost:5173 and use http://127.0.0.1:8080 as the server URL
```

Tests:

```bash
cd server && go test ./...
cd client && npm run build
```

### 3-server federation demo (Linoa-test)

`../Linoa-test` contains a self-contained federation sandbox (Server A host, Server B, Server C):

```bash
cd ../Linoa-test
node federation-demo.mjs        # spawns A/B/C, runs join/message/redaction/leave demo, cleans up
node start-servers.mjs --fresh  # keeps servers running on :8081 :8082 :8083 for the web client
```

See [Linoa-test/README.md](../Linoa-test/README.md) for details.

Currently implemented: server keys & signed descriptor, WebFinger, registration/login/refresh/logout, users/devices, **server administrator bootstrap and first-run setup wizard**, server settings (name, description, registration policy, public directory, optional proof-of-work registration protection with single-use SHA-256 challenges, and optional SMTP email verification with 6-digit codes and resend), **account security (password change, recovery codes, password recovery, TOTP MFA with login challenge, account deletion)**, communities (incl. settings update, icon, ownership transfer and deletion), channels, roles, members & moderation (hierarchy, timeout, kick/ban), messages/reactions/edits/deletes with verifiable redaction, **idempotency keys**, **invites and approval-based joins (community invite links + admin-managed server registration invites with limits, expiry, revocation, and cross-server invite resolution/admin forwarding)**, **file attachments and user avatars (MediaRef + media proxy)**, read state, discovery directory, WebSocket gateway (community stream + redacted stubs, channel subscriptions, typing, read state), **host-based federation (signed S2S requests with replay protection, descriptor discovery with key-continuity checks, remote join/leave incl. approval flow, origin-signed event submission, inbox/outbox delivery, pull catch-up, visibility stubs, member sync, federated attachments, and **remote administration forwarding — channel/role/community-settings/moderation actions by remote moderators are validated and canonicalized by the host**)**, **transparent gzip compression for stored attachment blobs**, **E2EE (MLS) relay profile (identity keys, device keys & certificates, KeyPackage publish/claim with idempotency, last-resort fallback and rate limits, per-conversation sequencer ordering, opaque encrypted envelopes, sequencer fan-out with retries, mailboxes with per-device acks, DM policy/quarantine/allow-block lists, device-revocation cleanup)**, **Linoa Voice signaling (host-authoritative voice rooms, gateway `voice.*` ops, cross-server federation relay for join/leave/signal), and a React web client MVP with realtime messaging, clickable http(s) links in messages and DMs, replies, mentions, message search, unread badges, browser notifications, attachments, invite/handle joins, account security, community settings/join-request moderation, role & permission management, member moderation (role assignment, timeout, kick, ban), channel editing & categories, the standalone `/admin` page (including System & audit page: metrics dashboard, audit log with filters, and server backup ZIP download), WebRTC voice/video calls (mesh; 70/30 call-and-chat split, full-screen call stage, click-to-fullscreen video/screen-share tiles, Mute, Leave, video tiles, screen sharing, speaking indicators; optional server-issued time-limited TURN credentials; **1:1 and group E2EE DM voice/video mesh calls signaled inside MLS application messages**), appearance settings (Dark/AMOLED/Light themes, 5 accent colors, compact density), inline image attachment previews with lightbox (including decrypted E2EE DM images), notification sounds (None/Soft/Chime/Ping with test), voice push-to-talk (button + Space), per-participant volume sliders, 3-mode call noise filter (Off, Standard Web Audio high-pass/gate/compressor, Strong RNNoise WASM with automatic fallback), multi-account / multi-server switching (saved accounts list, quick switch, add/remove account), and **end-to-end encrypted DMs (real MLS via ts-mls: identity/device keys + certificates, KeyPackage claim, Welcome/commit/application messages, DM UI, group DMs, message requests, DM policy), device/session management, E2EE device verification, offline message outbox, E2EE group membership changes (MLS add/remove members and device removal with key rotation), offline DM outbox, **client-side encrypted DM attachments (AES-GCM blobs uploaded as opaque ciphertext, key/IV only inside MLS plaintext), passphrase-encrypted E2EE backup/restore (PBKDF2-SHA256 + AES-GCM opaque server blob) for multi-device history recovery**, notification preferences (per-community, per-channel, and per-thread all/mentions/muted, server-synced and used to filter push wakes, with quiet hours suppressing sounds/browser notifications/push wakes and optional mention breakthrough), message search over edited content and attachment filenames, pinned messages (extension events `x-linoa-pins.pinned`/`unpinned`, cross-server replicas, pin list modal and jump-to-message), reply-thread view (`GET /api/v1/messages/{id}/thread`, thread modal with replies/composer), Web Push + UnifiedPush wake notifications, mobile push relay bridge for APNs/FCM device tokens (content-free wakes forwarded to an operator-configured HMAC-signed HTTP relay), server key history with rotation/revocation recovery CLI, federation server blocklist, **host migration (operator-driven freeze → `linoa.authority_accept.v1` → export/import → `community.authority_changed` → old host `301 moved` → participant switch, admin UI button and retry)**, **user profiles (display name/bio editing in Account Security, profile modal from member list and message authors, federated profile/avatar proxy `GET /api/v1/users/{handle}` and `GET /api/v1/users/{handle}/avatar`, federation `GET /federation/v1/users/{localpart}` and `/avatar`, `member.profile_updated` event propagation to hosted and remote communities, and real avatar images in messages, member lists, and profiles)**, **user identity-key actor signatures on content events (browser-style JCS Ed25519 signatures over message/reaction/edit/delete intent, verified by the home server and host, preserved in canonical events and federation, with a signed-message indicator in the client)**, **per-channel/DM/thread draft persistence, advanced message search filters (`from:`, `in:`, `has:attachment|image|video|audio`, `before:`, `after:`), per-user saved messages / bookmarks with a Saved messages modal, message forwarding (copy to another channel with forwarded-from attribution and attachment copying), moderation reports (message reporting with a host-side moderation queue, resolve/dismiss/reopen, and federated report forwarding), incoming webhooks (per-channel secret URLs, host-side execution with webhook message attribution, and federated management), outgoing webhooks (HMAC-SHA256 signed message-event deliveries with persistent retries, SSRF protection, and federated management), and custom emoji & stickers (event-sourced community assets, inline `:name:` emoji rendering, sticker picker, settings management, and federated image proxying)**, **server-managed bot accounts (admin-created bot users with long-lived Bearer tokens, BOT badges in messages/member lists/profiles, login rejection, and token revocation on delete) with slash command registration (`/bots/@me/commands`) and composer `/` autocomplete from community bot commands**, **host-signed community checkpoints with cross-participant gossip, durable equivocation proofs, and an admin System-page verifier**, **presence and custom status (online/idle/dnd/invisible, status emoji/text, realtime gateway presence frames, member-list dots and profile display)**, **channel slow mode (`slowmode_seconds` up to 6 hours, enforced with `429 rate_limited` and owner/`manage_messages` bypass), scheduled messages (persistent server-side queue with background worker, list/cancel UI, and date/time composer modal), and message edit history (history endpoint and modal showing original and each edit)**, **OAuth 2.0 third-party app connections (Authorization Code + PKCE S256 public/confidential apps, scoped access/refresh tokens with rotation and reuse detection, a consent screen, an Apps & integrations screen for developer apps and connected-app revocation, and gateway/E2EE scope enforcement)**, and **PWA support (standalone manifest, icons, service worker app-shell precache, offline navigation fallback, and local offline cache of communities/members/recent channel events with cached viewing fallback).**

## Roadmap

See [docs/roadmap.md](docs/roadmap.md). In short: spec v0.2 → single-server MVP (Go server + TS web client) → host-based federation demo (3 servers) → E2EE DMs (MLS) → Voice & Video → distributed communities.

## Contributing

Linoa is in its early specification phase — feedback on the protocol is especially valuable. Please open an issue or discussion before submitting large changes.

## License

[GNU Affero General Public License v3.0](LICENSE) © Studio NØSa
