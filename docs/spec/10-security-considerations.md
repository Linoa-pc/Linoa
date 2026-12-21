# 10 — Security Considerations

This document collects the security requirements and privacy properties that implementations of Linoa Protocol v0.2 must uphold. It complements the authentication rules in [03-authentication.md](03-authentication.md) and the E2EE profile in [08-e2ee.md](08-e2ee.md).

## 1. Threat Model

| Adversary | Capabilities | Primary defenses |
|---|---|---|
| **Network attacker** | Reads, injects, replays, or drops traffic between client/server or server/server | TLS 1.2+ everywhere; signed S2S requests; signed canonical events (authority + origin); timestamp window + replay cache; E2EE for private conversations |
| **Malicious remote server** | Calls federation endpoints with valid server keys, submits events for its own users, serves its own users | Host authorization on every mutation (actor belongs to caller server, membership, permissions, hierarchy); origin-signature and payload-hash verification; server allow/block lists; rate limits; no trust in peer-supplied URLs |
| **Malicious/compromised host server** | Full control of a community's canonical log, membership, and authority signature | Origin signatures prevent fabricating content attributed to remote users; optional actor signatures (identity keys) prevent the home server from fabricating a user's own messages; participants detect tampering; E2EE private conversations remain confidential; host migration gives communities an exit path, and signed checkpoints with participant gossip provide equivocation detection in the reference implementation (§9) |
| **Compromised home server** | Full control of a user's account sessions, key package distribution, and message relay | Optional user identity keys with device certificates expose injected devices; E2EE private conversations remain confidential unless device keys are compromised; users can revoke devices and (in future) migrate servers |
| **Malicious user** | Member or remote member trying to abuse permissions or flood | Host-side permission/hierarchy checks; payload validation; size/rate/timeout limits; moderation events; bans; server-level blocks |
| **Compromised device** | Has the user's keys and tokens | Device revocation; session revocation; identity-key certificates surface unexpected devices; E2EE limits blast radius to that device's accessible groups |
| **Malicious E2EE sequencer** | Orders and relays envelopes for conversations it sequences; can drop/delay/reorder before assignment | Cannot decrypt or forge MLS content; clients detect `envelope_seq` gaps and MLS epoch mismatch; sequencer is the creator's home server (choice is visible); failover reserved |
| **Backup-restore accidents** | Reused `origin_seq` numbers creating conflicts or duplicates | `origin_epoch` rotation on `409 origin_seq_conflict`; host dedupe retention; operator guidance |
| **Spammer / abusive instance** | Automated registration, mass messages, mass federation, DM spam, KeyPackage draining | Registration policy; rate limits; message/attachment quotas; `dm_policy` + request quarantine + peer blocks; side-effect-free KeyPackage listing + claim rate limits; blocklists/allowlists; moderation |

## 2. Transport and Federation Hardening

### 2.1 TLS

- All Client API, Gateway, Push endpoint, and Federation endpoints MUST use HTTPS/WSS with valid certificates for the server name (except loopback development addresses explicitly documented by the implementation).
- Servers and clients MUST validate certificates and hostnames. Disabling certificate validation MUST NOT be a default or hidden setting.
- Signed federation requests MUST NOT follow HTTP redirects (the `301 moved` JSON response for migrated communities is handled as a response body containing `moved_to`, not an automatic redirect).

### 2.2 Request Authentication Hygiene

- Verify signatures over the exact request (method, path+query, headers, body hash) as defined in [03-authentication.md](03-authentication.md) §2.
- Enforce the ±300 second timestamp window and maintain a replay cache of seen signatures for at least the window.
- Validate key status and validity windows: reject revoked keys and signatures outside `[valid_from, valid_until]` (with skew allowance).
- Reject requests with bodies exceeding the endpoint limit before reading the full body when possible (`413 payload_too_large`).
- Enforce timeouts and maximum response sizes on outbound federation requests.
- Unknown `key_id`: refetch the descriptor (rate-limited, e.g., at most once per minute per server) and apply key-history continuity verification ([01-identifiers-and-discovery.md](01-identifiers-and-discovery.md) §6.5). Never silently trust a descriptor whose chain does not reach a previously trusted key; require explicit operator re-trust after a continuity failure.

### 2.3 SSRF and Outbound Request Safety

Servers make outbound requests to peer servers (derived from handles/descriptors), media endpoints, and user-registered push endpoints. Implementations MUST protect against SSRF:

- Connect only to `https://` URLs derived from validated descriptors or server names from handles. Never fetch arbitrary user-supplied URLs. **Linoa does not use external avatar/icon URLs**: avatars and icons are MediaRefs served through federation media endpoints and home-server proxies, removing the main SSRF vector.
- User-supplied push endpoints (`POST /push/subscriptions`, provider `unifiedpush`/`webpush`) MUST be validated: `https://` only, resolve and block loopback, link-local, private, multicast, and cloud metadata address ranges by default (explicit operator allowlist for intentional local/development deployments), and guard against DNS rebinding. Push endpoint changes must be rate-limited and authenticated.
- Never follow redirects on outbound federation/media/push requests.
- The `Linoa-Server` value from a request is not trusted for outbound connects until the request signature verifies against that server's keys; still validate server-name syntax and disallow IP literals except explicit development configuration.

### 2.4 Rate Limiting and Resource Exhaustion

Servers SHOULD enforce limits at multiple layers:

| Layer | Suggested control |
|---|---|
| Auth | Login/registration attempts per account, per IP; MFA verification; recovery attempts; exponential backoff/temporary lockout |
| Client API | Per-user/session request rates; message send bursts; directory queries; attachment upload concurrency and total bytes |
| Gateway | Connections per user/IP; typed channel subscriptions; typing frame rate; heartbeat enforcement; frame size caps |
| Federation inbound | Per-calling-server request rate; per-community submission rate; inbox batch sizes; pull page limits; KeyPackage claims per source server and per target user (suggested ≤10/min per source, ≤20/min per user); invite resolution attempts; push endpoint registration |
| E2EE envelopes | Per-sender and per-sender-server envelope rates into sequencers and recipient home servers; per-user mailbox and request-queue quotas; envelope size limits |
| Federation outbound | Delivery queue caps per target; retry backoff with jitter; circuit-breaking for unresponsive peers |
| Storage | Event/attachment retention limits; mailbox TTL (default 30 days); request-queue TTL (default 14 days); pending upload expiry (1 hour); per-community quotas |

Rate-limited responses use `429` with `Retry-After` (and `retry_after_ms` in the error object). Servers MUST apply per-user and per-community quotas so a single account, remote server, or community cannot exhaust shared resources.

### 2.5 Delivery Queue Isolation

- Malicious input (huge payloads, deeply nested JSON, many tiny events) MUST be validated before enqueueing deliveries.
- Delivery to one target MUST NOT block or starve deliveries to others (per-target queues/workers or fair scheduling).
- Inbox processing MUST bound memory per request (batch limits) and persist before acknowledging.

## 3. Identity and Authorization

- **Actor authenticity (origin signatures)**: a participant server may only submit candidate events where `actor`'s server part equals its own `Linoa-Server` for content events; the candidate MUST carry an `origin_signature` by the caller which the host verifies before accepting. `payload_sha256` is verified against the payload.
- **Anti-fabrication**: because canonical events persist the verified `origin_signature`, any third party (participant, new peer backfilling, client) can verify that a remote user's home server attested to the event, not just the host. A malicious host cannot forge messages for users of other servers.
- **User identity keys**: if a user registers an identity key, clients SHOULD sign content events (`actor_signature`) and certify devices; verifiers verify these when present. This also defends against a malicious home server fabricating a user's messages once enforcement is enabled.
- **Host authority**: only `authority.host` may sign `authority` entries in v0.2 host mode. Participants and clients MUST verify `signer == authority.host`.
- **Permission checks happen on the host** authoritatively for every event, including local users and moderators. Role hierarchy and anti-escalation rules ([02-events.md](02-events.md) §7.2) MUST be enforced server-side (no self-escalation, no moderating higher-ranked members, no granting permissions the actor lacks).
- **Membership and audience checks**: submissions and pulls from a server without members get `403 not_member`; channel history and channel-scoped content are only delivered to servers/users that can view the channel.
- **No implicit trust from TLS alone** for federation: request signatures are mandatory.
- **Remote handles**: parse `localpart@server` strictly, normalize, and never allow an actor from a different server to be impersonated through Unicode lookalikes or case tricks (only lowercase ASCII localparts and normalized server names are valid).
- **E2EE sequencer**: only the envelope's `sequencer` may call `/e2ee/deliver`; only the sender's home server may submit to the sequencer for its sender; recipients must belong to the receiving server.

## 4. Client Security

### 4.1 Credentials and Tokens

- Store passwords with Argon2id using per-password salts and reasonable work factors; never log passwords, tokens, recovery codes, or invite codes.
- Access/refresh tokens: at least 256 bits of entropy, stored hashed server-side, transmitted only over TLS, never in URLs/query strings/logs.
- Refresh token rotation with reuse detection (revoke the session family on reuse).
- Recovery codes: 10 single-use codes, stored hashed at rest, invalidated on rotation/disable, rate-limited verification.
- TOTP secrets stored encrypted-at-rest or hashed where feasible; MFA challenge tokens single-use and short-lived; operator tooling for lockout recovery MUST require host access and be audited.
- Device/session revocation must be immediate and effective for API, gateway, and E2EE key distribution.
- Web clients: prefer `Authorization` headers over cookies; configure CORS to known client origins; avoid exposing tokens to third-party scripts; use CSP on hosted web clients.

### 4.2 Content and Media Handling

- In v0.2 message `content` is plain text. Clients MUST render it as text (escaping HTML). If Markdown rendering is added, sanitize strictly (no raw HTML, no dangerous link schemes such as `javascript:`).
- Display names, channel names, role names, topics, bios, and filenames are untrusted input: escape on render, bound lengths, reject control characters.
- Clients MUST NOT execute code, load remote resources, or auto-fetch arbitrary URLs embedded in messages without user action (privacy and tracking protection).
- **Uploaded media is untrusted**: attachments and images may contain HTML/SVG/scripts. Servers serving media MUST send `X-Content-Type-Options: nosniff`, `Content-Disposition: attachment`, and a sandboxing CSP (or serve from a separate origin). Clients MUST render images via blob/object URLs, never as HTML or inline SVG DOM, and MUST NOT auto-open active content.
- Clients MUST verify `sha256`/size from attachment metadata when available; present filenames safely; avoid automatic opening of executable content.
- Deep links and invite links MUST be validated and confirmed by the user before joining communities or opening conversations.

### 4.3 Local Storage and E2EE Keys

- Private keys (device keys, identity keys, MLS state) MUST be stored in OS-provided secure storage where available; never transmitted to servers. The identity key's private half must be copied between a user's devices only through end-to-end protected channels.
- Local caches may contain message content; clients SHOULD offer cache clearing, purge cached channel content when access is lost, and protect local storage from other users on the machine.
- Clients MUST verify MLS state and show device verification status; revocation, new-device, and uncertified-device warnings MUST be visible.

## 5. Privacy Properties

1. **Clients connect only to their home server.** Remote servers never learn client IP addresses. The home server is the client's egress proxy for federation, attachment downloads, and E2EE envelopes. This is a deliberate architectural requirement.
2. **Media proxying.** Avatars, icons, and attachments are fetched/proxied through the home server; clients do not contact remote servers directly. No external avatar/icon URLs are used.
3. **Content-free push.** Push notifications carry only a generic wake-up (`push_id`, `type: "wake"`), no message content, sender, community, or channel metadata. Third-party push providers therefore do not learn conversation content or even which community changed.
4. **No third-party trackers or analytics** in the reference client or server. Any telemetry MUST be opt-in and documented.
5. **Data minimization in logs.** Servers SHOULD NOT log message content, attachment contents, E2EE ciphertext, tokens, recovery codes, or invite codes by default. Operational logs capture metadata needed for debugging/security (event IDs, request paths, status codes) with bounded retention.
6. **Relationship metadata is visible to servers.** The home server, host server, sequencer, and relay servers learn who talks to whom, when, and approximate sizes. E2EE protects content, not metadata. Sealed sender is reserved.
7. **Retention is explicit.** Servers MUST document retention for events, attachments, E2EE envelopes (default 30 days), DM requests (default 14 days), pending uploads (default 1 hour), and deleted messages (redacted payload + deleted blobs on all replicas; backups per operator policy).
8. **No silent content inspection.** In server-trusted communities, servers can read content by design, but MUST NOT scan, sell, or profile it. E2EE envelopes MUST remain opaque and unparsed.

## 6. E2EE-Specific Security Notes

- MLS is the only specified E2EE mechanism. Implementations MUST NOT invent ad-hoc cryptography for DMs.
- Servers MUST NOT require, request, or store plaintext or private keys for private conversations.
- **KeyPackages**: listing endpoints are side-effect free; claims are explicit `POST`s with `claim_id` idempotency, atomic consumption, rate limits, and last-resort fallback. Reusing a last-resort package weakens per-addition forward secrecy; clients MUST prefer one-time packages and surface replenishment needs.
- **Sequencer ordering**: clients MUST apply MLS messages in `envelope_seq` order (buffering out-of-order envelopes) and independently authenticate the MLS sender. Gaps are recovered via mailbox re-pull; persistent gaps must be surfaced.
- **Device injection**: when a user has an identity key, clients verify device certificates and warn on uncertified devices. Identity key changes are security events.
- **DM consent**: home servers enforce `dm_policy` and peer blocks on envelope metadata without decrypting; `requests` quarantine unknown senders; quotas and TTLs limit spam and mailbox bloat even when ciphertext is opaque.
- Because there is no key escrow, losing all devices loses message history; password recovery does not restore E2EE history. Any future backup must be end-to-end encrypted by the client.
- Abuse in encrypted conversations cannot be moderated by servers; user-level requests/blocks and client reporting are the mitigation.

## 7. Deletion, Redaction, and Erasure

- Deleting a message triggers **verifiable redaction**: the payload of the original message and all its edits is replaced with `{"redacted": true}` on the host and every replica while `payload_sha256` and signatures remain, and referenced attachment blobs are deleted. Past the deletion, backfills and new peers cannot obtain the content (only its hash commitment).
- `message.deleted` events themselves and the hash commitments remain in the log (non-reversible). Host operators can emit host-policy redactions as `system@<host>` for legal/erasure requests.
- Backups and already-delivered copies are outside the protocol's reach: operators MUST document backup retention and erase per policy. GDPR-style erasure requests are handled by deletion/redaction plus backup purging.
- Account deletion removes sessions, devices, E2EE keys, and memberships, retires the handle permanently, and tombstones the profile; existing messages remain unless individually deleted first (clients should surface this clearly). Community deletion is terminal and stops all serving.
- Moderators and home servers cannot silently rewrite content: any change would break the `payload_sha256` commitment except the single canonical redaction marker.

## 8. Federation Policy and Abuse Handling

- Hosts SHOULD provide operator controls for open / allowlist / blocklist federation and per-community join policies.
- **Blocking is not banning**: blocking a server suspends its members' access while blocked (requests rejected `403 server_blocked`, no deliveries) without emitting `member.banned`; unblocking resumes existing memberships. Individual bans/timeouts remain separate and follow hierarchy rules.
- Home servers MUST honor host `403 server_blocked` responses by stopping sync/retry loops (with periodic re-probing) and informing users.
- Community moderators act through the host's Client API; all moderation actions become signed canonical events visible to all participants (transparency).
- Registration policy (invite codes, CAPTCHA/proof-of-work, email verification, operator approval) is server configuration and may be enforced outside the protocol; servers SHOULD rate-limit registration and directory queries.
- Public directory endpoints list only `visibility: "public"` communities; servers MAY disable them. External directories are optional and not trusted authorities.
- Servers SHOULD publish a security contact (e.g., on their website; optional descriptor `contact` reserved) and respond to abuse reports.

## 9. Known Limitations and Future Work

- **Host equivocation (split view)**: a malicious host could show different valid-looking logs to different participants. The reference implementation provides host-signed log checkpoints (`linoa.community_checkpoint.v1`) and participant checkpoint gossip: conflicting signed checkpoints or local-replica mismatches produce durable equivocation proofs surfaced in the admin UI ([04](04-federation-api.md) §6.7, [05](05-client-api.md) §4.16). This detects forks when participants compare observations, but a global transparency log, non-repudiation gossip, and accountability layer remain future work. Host migration (§12 of [04](04-federation-api.md)) mitigates lifecycle lock-in.
- **Sequencer availability**: an unreachable sequencer blocks new envelopes for its conversations. Sequencer handoff/failover requires MLS-level coordination and is reserved.
- **Key transparency**: identity-key and device-certificate distribution still relies on the home server; clients must verify fingerprints. A transparency log is future work.
- **Account migration**: stable user IDs and identity keys are reserved as anchors; the migration protocol is future work.
- **Metadata privacy**: sealed sender and traffic-analysis resistance are future work.

## 10. Implementation Checklist (Normative Summary)

Implementations MUST:

- Verify all incoming signatures (S2S requests, descriptors, canonical event authority + origin signatures, optional actor signatures) and enforce timestamp/replay/key-validity rules.
- Reject payloads that neither hash to `payload_sha256` nor equal the exact redaction marker `{"redacted": true}`.
- Validate and bound all input (JSON depth/size, string lengths, enum values, numeric ranges, ID formats, mentions, overrides).
- Use secure random number generators for tokens, ULIDs, epochs, invite codes, keys, and claim IDs.
- Use constant-time comparison for secret/token/signature verification where applicable.
- Persist state transitions durably before acknowledging success (events, memberships, idempotency records, origin epochs/counters, delivery cursors, KeyPackage claims).
- Retain server key history permanently; retain submission dedupe records for ≥ 90 days after an origin epoch's last submission.
- Never serve restricted channel content to users or servers outside the channel audience; send contiguous stubs instead.
- Never include content or identifying metadata in push wake-up payloads.
- Serve media with `nosniff`, `Content-Disposition: attachment`, and sandbox CSP (or separate origin).
- Never expose tokens, private keys, recovery codes, invite codes, or message content in URLs or logs.
- Treat community content as untrusted data on the client (escape/sanitize).
- Fail closed on unknown authority modes, unknown critical versions, invalid signatures, continuity failures, and blocked peers.

## 11. Reporting Security Issues

Security reports should be made privately to Studio NØSa (e.g., via the repository's private vulnerability reporting / security advisories) rather than in public issues. Please include reproduction details and affected spec sections/implementations.
