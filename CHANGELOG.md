# Changelog

All notable changes to Linoa are documented here. Linoa uses semantic versioning for the reference server, web client, and native shell; the Linoa Protocol version is tracked separately in [`docs/spec/README.md`](docs/spec/README.md).

## Unreleased

### Added

- **Presence and custom status** — users can choose `online`, `idle`, `dnd`, or `invisible` and set a custom status emoji/text; member lists, profile views, and the sidebar show presence dots and status; the gateway broadcasts `presence` frames to shared-community users on connect/disconnect/status change; status is included in profiles and `member.profile_updated` federation events.

## 0.3.0 — 2026-12-23

### Added

- **OAuth 2.0 third-party app connections** — Authorization Code + PKCE (S256), public and confidential clients, scopes `profile` / `read` / `write` / `gateway` / `e2ee`, rotating refresh tokens with reuse detection, consent screen at `/oauth/authorize`, Apps & integrations UI (developer apps and connected apps), app management/revocation APIs, and `oauth.pkce` descriptor feature.
- **Channel slow mode** — `slowmode_seconds` (0–21600) on channels, event/federation propagation, server-side enforcement with `429 rate_limited`, owner/`manage_messages` bypass, channel settings field, and header indicator.
- **Scheduled messages** — persistent `scheduled_messages` queue, schedule/list/cancel APIs, background delivery worker with retry handling, composer schedule button, date/time modal, and upcoming-message list with cancel.
- **Message edit history** — `GET /api/v1/messages/{event_id}/history` and an edit-history modal showing the original content and every edit; deleted messages hide all versions.
- **Voice/call improvements** — 70/30 in-call layout (call stage / chat), full-screen call stage, click-to-fullscreen video and screen-share tiles, gateway heartbeats, and call survival across gateway reconnects.
- **Clickable links** — `http(s)` URLs in channel messages and DMs open in a new tab/external browser, with trailing punctuation trimmed.
- **Official site docs** — external apps & OAuth guide (EN/JA) in addition to protocol and self-hosting documentation.

### Changed

- Server descriptor software version is now `0.3.0` (protocol compatibility remains v0.2).
- Voice panels are embedded in a dedicated call stage on desktop while mobile keeps the floating call panel.
- Client default gateway heartbeat sends every ~80% of the server-advertised interval to keep proxies and tunnels from idling out.
- Native shell version bumped to `0.3.0` in the companion `linoa-native` repository.

### Fixed

- Fixed all message sends failing with `forbidden: actor_signature key_id does not match the registered identity key` when a user's identity key had been replaced by another device/session. The server now rejects overwriting a different registered identity key (`409 conflict` until deleted); clients reconcile against the registered key at startup and fall back to unsigned delivery on mismatch.
- Fixed intermittent voice call drops caused by gateway WebSocket closes tearing down active calls; the client now preserves media, rebuilds peer connections, and rejoins the voice room after reconnect.
- Fixed stale connection cleanup removing a user who had already rejoined voice on a newer gateway connection.

### Verification

- `go test ./...` passes, including new tests `TestChannelSlowmode`, `TestScheduledMessages`, `TestMessageEditHistory`, `TestIdentityKeyCannotBeOverwritten`, `TestGatewayVoiceReconnectKeepsRoom`, `TestOAuthThirdPartyAppConnection`, and `TestGatewayOAuthTokenScopes`.
- Client `npm run build` passes.
- Public test server verified in browser for OAuth consent/apps, call 70/30 layout and full-screen screen share, clickable links, slow mode, scheduled messages, and edit history.

## 0.2.0 — 2026-12-17

- Initial public reference server and web client release: signed descriptor/event log, host-based federation, MLS E2EE DMs, WebRTC voice channels, and the Linoa Protocol v0.2 draft.
