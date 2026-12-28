import type {
  ActorSignature,
  AdminUser,
  AdminCommunitySummary,
  AuditLogEntry,
  AttachmentRef,
  BookmarkView,
  BotCommand,
  Channel,
  ChannelOverride,
  Community,
  CommunityAssets,
  CommunitySummary,
  CreatedServerBot,
  CustomAsset,
  Device,
  DMRequestInfo,
  E2EEUser,
  EquivocationProof,
  EncryptedEnvelope,
  FederationBlock,
  ForwardedFrom,
  Invite,
  JoinResult,
  LinoaEvent,
  LoginResponse,
  MessageHistory,
  ScheduledMessage,
  Member,
  OAuthApp,
  OAuthAuthorizeInfo,
  OAuthConnection,
  OutgoingWebhook,
  Role,
  ReportView,
  PinnedMessage,
  SearchResult,
  ServerSettingsInput,
  ServerInvite,
  ServerMetrics,
  ServerSetupState,
  TokenResponse,
  User,
  UserDevice,
  Webhook,
} from './types';

export class ApiError extends Error {
  status: number;
  code: string;
  constructor(status: number, code: string, message: string) {
    super(message);
    this.status = status;
    this.code = code;
  }
}

export interface MessagePayload {
  content: string;
  reply_to: string | null;
  attachments: AttachmentRef[];
  mentions: string[];
  mention_roles: string[];
  mention_everyone: boolean;
  forwarded_from?: ForwardedFrom;
}

// Builds the exact canonical payload sent to the server so clients can sign
// the same payload_sha256 with their identity key before submitting.
export function buildMessagePayload(input: {
  content: string;
  replyTo?: string | null;
  attachments?: AttachmentRef[];
  mentions?: string[];
  mentionEveryone?: boolean;
  mentionRoles?: string[];
  forwardedFrom?: ForwardedFrom | null;
}): MessagePayload {
  const mentions = (input.mentions ?? []).map((raw) => {
    const h = raw.trim();
    const at = h.lastIndexOf('@');
    if (at <= 0) return h;
    return h.slice(0, at).toLowerCase() + '@' + h.slice(at + 1);
  });
  const attachments = (input.attachments ?? []).map((a) => ({
    attachment_id: a.attachment_id,
    filename: a.filename.trim(),
    content_type: a.content_type,
    size_bytes: a.size_bytes,
    sha256: a.sha256,
  }));
  const forwardedFrom = input.forwardedFrom
    ? {
        event_id: input.forwardedFrom.event_id.trim(),
        author: input.forwardedFrom.author.trim(),
        display_name: input.forwardedFrom.display_name.trim(),
        ...(input.forwardedFrom.channel_name?.trim()
          ? { channel_name: input.forwardedFrom.channel_name.trim() }
          : {}),
        ...(input.forwardedFrom.community_name?.trim()
          ? { community_name: input.forwardedFrom.community_name.trim() }
          : {}),
        created_at: input.forwardedFrom.created_at.trim(),
      }
    : undefined;
  return {
    content: input.content,
    reply_to: input.replyTo ?? null,
    attachments,
    mentions,
    mention_roles: input.mentionRoles ?? [],
    mention_everyone: input.mentionEveryone === true,
    ...(forwardedFrom ? { forwarded_from: forwardedFrom } : {}),
  };
}

// Reads the active session tokens from localStorage for cross-tab coordination.
// Only returns tokens that belong to the exact same server/user/device account.
export function readStoredSessionTokens(
  serverUrl: string,
  userId: string,
  deviceId: string,
): { accessToken: string; refreshToken: string } | null {
  try {
    const raw = localStorage.getItem('linoa.session.v1');
    if (!raw) return null;
    const s = JSON.parse(raw) as {
      serverUrl?: string;
      access_token?: string;
      refresh_token?: string;
      user?: { user_id?: string };
      device?: { device_id?: string };
    };
    if (
      !s ||
      !s.access_token ||
      !s.refresh_token ||
      !s.serverUrl ||
      s.serverUrl.replace(/\/+$/, '') !== serverUrl.replace(/\/+$/, '') ||
      s.user?.user_id !== userId ||
      s.device?.device_id !== deviceId
    ) {
      return null;
    }
    return { accessToken: s.access_token, refreshToken: s.refresh_token };
  } catch {
    return null;
  }
}

export class Api {
  baseUrl: string;
  accessToken: string | null;
  refreshToken: string | null;
  deviceId: string | null;
  onTokens: ((accessToken: string, refreshToken: string) => void) | null = null;
  // Optional hook used to pick up tokens refreshed by another tab sharing the account.
  getStoredTokens: (() => { accessToken: string; refreshToken: string } | null) | null = null;
  // Cleared for the rest of this session if the server reports that our
  // actor_signature key_id no longer matches the registered identity key.
  actorSignatureDisabled = false;
  private refreshPromise: Promise<void> | null = null;

  constructor(baseUrl: string, access?: string | null, refresh?: string | null, deviceId?: string | null) {
    this.baseUrl = baseUrl.replace(/\/+$/, '');
    this.accessToken = access ?? null;
    this.refreshToken = refresh ?? null;
    this.deviceId = deviceId ?? null;
  }

  setTokens(access: string, refresh: string) {
    this.accessToken = access;
    this.refreshToken = refresh;
    this.onTokens?.(access, refresh);
  }

  gatewayUrl(): string {
    const u = new URL(this.baseUrl);
    u.protocol = u.protocol === 'https:' ? 'wss:' : 'ws:';
    u.pathname = '/gateway/v1';
    u.search = '';
    return u.toString();
  }

  // Single-flight refresh: concurrent callers share one rotation. Refresh tokens
  // are single-use, so issuing parallel rotations would trip reuse detection
  // and revoke the entire session.
  async refresh(): Promise<void> {
    if (this.refreshPromise) return this.refreshPromise;
    let pending: Promise<void>;
    pending = this.performRefresh().finally(() => {
      if (this.refreshPromise === pending) this.refreshPromise = null;
    });
    this.refreshPromise = pending;
    return pending;
  }

  private async performRefresh(): Promise<void> {
    const run = async () => {
      const stored = this.getStoredTokens?.();
      if (stored?.accessToken && stored.refreshToken && stored.refreshToken !== this.refreshToken) {
        this.setTokens(stored.accessToken, stored.refreshToken);
        return;
      }
      const token = this.refreshToken;
      if (!token) {
        throw new ApiError(401, 'unauthorized', 'No refresh token');
      }
      const data = await this.request<TokenResponse>(
        'POST',
        '/api/v1/auth/refresh',
        { refresh_token: token },
        false,
      );
      this.setTokens(data.access_token, data.refresh_token);
    };
    const nav =
      typeof navigator !== 'undefined'
        ? (navigator as Navigator & {
            locks?: { request: (name: string, cb: () => Promise<void>) => Promise<void> };
          })
        : undefined;
    if (nav?.locks?.request) {
      await nav.locks.request(`linoa-refresh:${this.baseUrl}`, run);
    } else {
      await run();
    }
  }

  private async request<T>(method: string, path: string, body?: unknown, retry = true, idempotencyKey?: string): Promise<T> {
    const headers: Record<string, string> = {};
    const tokenUsed = this.accessToken;
    if (this.accessToken) headers['Authorization'] = `Bearer ${this.accessToken}`;
    if (body !== undefined) headers['Content-Type'] = 'application/json';
    const mutating = method !== 'GET' && method !== 'HEAD' && method !== 'OPTIONS';
    if (mutating) {
      if (!idempotencyKey) {
        idempotencyKey =
          typeof crypto !== 'undefined' && 'randomUUID' in crypto
            ? crypto.randomUUID().replace(/-/g, '')
            : Array.from({ length: 32 }, () => Math.floor(Math.random() * 36).toString(36)).join('');
      }
      headers['Linoa-Idempotency-Key'] = idempotencyKey;
    }
    let res: Response;
    try {
      res = await fetch(this.baseUrl + path, {
        method,
        headers,
        body: body !== undefined ? JSON.stringify(body) : undefined,
      });
    } catch {
      throw new ApiError(0, 'network_error', 'Cannot reach the server');
    }
    if (res.status === 401 && retry && !path.startsWith('/api/v1/auth/')) {
      try {
        if (this.refreshToken && this.accessToken === tokenUsed) {
          await this.refresh();
        }
      } catch {
        // fall through to error handling
      }
      if (this.accessToken && this.accessToken !== tokenUsed) {
        return this.request<T>(method, path, body, false, idempotencyKey);
      }
    }
    if (res.status === 204) return undefined as T;
    const text = await res.text();
    let data: any = null;
    if (text) {
      try {
        data = JSON.parse(text);
      } catch {
        data = null;
      }
    }
    if (!res.ok) {
      const err = data?.error;
      throw new ApiError(res.status, err?.code || `http_${res.status}`, err?.message || res.statusText);
    }
    return data as T;
  }

  // Sends an actor-signed mutation. If the server rejects the signature because
  // this client's identity key is stale (for example after another device
  // registered a different key), retry once without the optional signature and
  // stop signing for the rest of the session so messages keep flowing.
  private async requestWithActorSignature<T>(
    method: string,
    path: string,
    signedBody: unknown,
    unsignedBody: unknown,
    actorSignature: ActorSignature | null | undefined,
    idempotencyKey?: string,
  ): Promise<T> {
    if (!actorSignature || this.actorSignatureDisabled) {
      return this.request<T>(method, path, unsignedBody, true, idempotencyKey);
    }
    try {
      return await this.request<T>(method, path, signedBody, true, idempotencyKey);
    } catch (err) {
      if (
        err instanceof ApiError &&
        err.status === 403 &&
        err.message.toLowerCase().includes('actor_signature key_id does not match')
      ) {
        this.actorSignatureDisabled = true;
        return this.request<T>(method, path, unsignedBody, true);
      }
      throw err;
    }
  }

  // After a 401 on a raw fetch, refresh once unless another concurrent request
  // already rotated the access token. Returns true when the caller should retry.
  private async refreshAfter401(tokenUsed: string | null): Promise<boolean> {
    try {
      if (this.refreshToken && this.accessToken === tokenUsed) {
        await this.refresh();
      }
    } catch {
      return false;
    }
    return !!this.accessToken && this.accessToken !== tokenUsed;
  }

  getPowChallenge(): Promise<{
    required: boolean;
    challenge_id: string;
    challenge: string;
    difficulty: number;
    expires_at: string;
  }> {
    return this.request('POST', '/api/v1/auth/pow/challenge', {});
  }

  register(
    handle: string,
    password: string,
    displayName: string,
    inviteCode?: string,
    pow?: { challenge_id: string; nonce: string } | null,
    email?: string,
  ): Promise<TokenResponse | { verification_required: true; handle: string; email: string }> {
    const body: Record<string, unknown> = {
      handle,
      password,
      display_name: displayName,
    };
    if (inviteCode && inviteCode.trim()) body.invite_code = inviteCode.trim();
    if (pow) body.pow = pow;
    if (email && email.trim()) body.email = email.trim();
    return this.request('POST', '/api/v1/auth/register', body);
  }

  verifyEmail(handle: string, code: string, deviceName = 'Linoa Web'): Promise<TokenResponse> {
    return this.request('POST', '/api/v1/auth/verify-email', { handle, code, device_name: deviceName });
  }

  resendVerifyEmail(handle: string): Promise<void> {
    return this.request('POST', '/api/v1/auth/verify-email/resend', { handle });
  }

  login(handle: string, password: string, deviceName: string): Promise<LoginResponse> {
    return this.request('POST', '/api/v1/auth/login', {
      handle,
      password,
      device_name: deviceName,
    });
  }

  verifyMFA(mfaToken: string, code: string): Promise<TokenResponse> {
    return this.request('POST', '/api/v1/auth/mfa/verify', { mfa_token: mfaToken, code });
  }

  changePassword(currentPassword: string, newPassword: string): Promise<void> {
    return this.request('POST', '/api/v1/auth/password/change', {
      current_password: currentPassword,
      new_password: newPassword,
    });
  }

  rotateRecoveryCodes(): Promise<{ recovery_codes: string[] }> {
    return this.request('POST', '/api/v1/auth/recovery-codes', {});
  }

  totpSetup(): Promise<{ secret: string; otpauth_uri: string }> {
    return this.request('POST', '/api/v1/auth/mfa/totp/setup', {});
  }

  totpEnable(code: string): Promise<{ recovery_codes: string[] }> {
    return this.request('POST', '/api/v1/auth/mfa/totp/enable', { code });
  }

  totpDisable(password: string): Promise<void> {
    return this.request('POST', '/api/v1/auth/mfa/totp/disable', { password });
  }

  deleteAccount(password: string): Promise<void> {
    return this.request('DELETE', '/api/v1/users/@me', { password });
  }

  logout(): Promise<void> {
    return this.request('POST', '/api/v1/auth/logout', {});
  }

  async getMe(): Promise<User> {
    return this.request('GET', '/api/v1/users/@me');
  }

  getServerSetup(): Promise<ServerSetupState> {
    return this.request('GET', '/api/v1/server/setup');
  }

  completeServerSetup(input: ServerSettingsInput): Promise<ServerSetupState> {
    return this.request('POST', '/api/v1/server/setup', input);
  }

  updateServerSettings(input: ServerSettingsInput): Promise<ServerSetupState> {
    return this.request('PATCH', '/api/v1/server/settings', input);
  }

  listServerInvites(): Promise<{ invites: ServerInvite[] }> {
    return this.request('GET', '/api/v1/server/invites');
  }

  createServerInvite(input: { max_uses?: number | null; expires_at?: string | null; note?: string }): Promise<{ invite: ServerInvite }> {
    return this.request('POST', '/api/v1/server/invites', input);
  }

  revokeServerInvite(inviteId: string): Promise<void> {
    return this.request('DELETE', `/api/v1/server/invites/${inviteId}`, undefined);
  }

  listServerBots(): Promise<{ bots: User[] }> {
    return this.request('GET', '/api/v1/server/bots');
  }

  createServerBot(input: { handle: string; display_name: string }): Promise<CreatedServerBot> {
    return this.request('POST', '/api/v1/server/bots', input);
  }

  deleteServerBot(userId: string): Promise<void> {
    return this.request('DELETE', `/api/v1/server/bots/${userId}`, undefined);
  }

  listOAuthApps(): Promise<{ apps: OAuthApp[] }> {
    return this.request('GET', '/api/v1/oauth/apps');
  }

  createOAuthApp(input: {
    name: string;
    description: string;
    redirect_uris: string[];
    scopes: string[];
    client_type: 'public' | 'confidential';
  }): Promise<{ app: OAuthApp; client_secret: string | null }> {
    return this.request('POST', '/api/v1/oauth/apps', input);
  }

  deleteOAuthApp(appId: string): Promise<void> {
    return this.request('DELETE', `/api/v1/oauth/apps/${encodeURIComponent(appId)}`, undefined);
  }

  listOAuthConnections(): Promise<{ connections: OAuthConnection[] }> {
    return this.request('GET', '/api/v1/oauth/connected');
  }

  revokeOAuthConnection(tokenId: string): Promise<void> {
    return this.request('DELETE', `/api/v1/oauth/connected/${encodeURIComponent(tokenId)}`, undefined);
  }

  getOAuthAuthorize(query: Record<string, string>): Promise<OAuthAuthorizeInfo> {
    const q = new URLSearchParams();
    Object.entries(query).forEach(([k, v]) => {
      if (v) q.set(k, v);
    });
    return this.request('GET', `/api/v1/oauth/authorize?${q.toString()}`);
  }

  decideOAuthAuthorize(input: Record<string, string> & { decision: 'approve' | 'deny' }): Promise<{ redirect_url: string }> {
    return this.request('POST', '/api/v1/oauth/authorize', input);
  }

  getUser(handle: string): Promise<User> {
    return this.request('GET', `/api/v1/users/${encodeURIComponent(handle)}`);
  }

  updateProfile(input: {
    display_name?: string;
    bio?: string;
    presence_status?: string;
    status_text?: string;
    status_emoji?: string;
  }): Promise<User> {
    return this.request('PATCH', '/api/v1/users/@me', input);
  }

  listDevices(): Promise<{ devices: UserDevice[] }> {
    return this.request('GET', '/api/v1/devices');
  }

  revokeDevice(deviceId: string): Promise<void> {
    return this.request('DELETE', `/api/v1/devices/${encodeURIComponent(deviceId)}`, undefined);
  }

  getPushKey(): Promise<{ public_key: string }> {
    return this.request('GET', '/api/v1/push/key');
  }

  listPushSubscriptions(): Promise<{ subscriptions: { subscription_id: string; provider: string; device_id: string; endpoint: string; created_at: string }[] }> {
    return this.request('GET', '/api/v1/push/subscriptions');
  }

  registerPushSubscription(input: {
    device_id: string;
    provider: string;
    endpoint?: string;
    token?: string;
    keys?: { p256dh: string; auth: string };
  }): Promise<{ subscription: { subscription_id: string; provider: string; device_id: string; created_at: string } }> {
    return this.request('POST', '/api/v1/push/subscriptions', input);
  }

  deletePushSubscription(subscriptionId: string): Promise<void> {
    return this.request('DELETE', `/api/v1/push/subscriptions/${encodeURIComponent(subscriptionId)}`, undefined);
  }

  listFederationBlocks(): Promise<{ blocks: FederationBlock[] }> {
    return this.request('GET', '/api/v1/server/blocks');
  }

  blockFederationServer(server: string, reason = ''): Promise<{ block: FederationBlock }> {
    return this.request('POST', '/api/v1/server/blocks', { server, reason });
  }

  unblockFederationServer(server: string): Promise<void> {
    return this.request('DELETE', `/api/v1/server/blocks/${encodeURIComponent(server)}`, undefined);
  }

  listServerUsers(q = '', limit = 50): Promise<{ users: AdminUser[]; total: number }> {
    const params = new URLSearchParams();
    if (q) params.set('q', q);
    params.set('limit', String(limit));
    return this.request('GET', `/api/v1/server/users?${params.toString()}`);
  }

  listServerCommunities(q = '', limit = 50): Promise<{ communities: AdminCommunitySummary[]; total: number }> {
    const params = new URLSearchParams();
    if (q) params.set('q', q);
    params.set('limit', String(limit));
    return this.request('GET', `/api/v1/server/communities?${params.toString()}`);
  }

  getServerMetrics(): Promise<{ server_name: string; uptime_seconds: number; metrics: ServerMetrics }> {
    return this.request('GET', '/api/v1/server/metrics');
  }

  listEquivocationProofs(): Promise<{ proofs: EquivocationProof[] }> {
    return this.request('GET', '/api/v1/server/equivocation');
  }

  syncCheckpoints(): Promise<{ synced: number; proofs: EquivocationProof[] }> {
    return this.request('POST', '/api/v1/server/checkpoints/sync', {});
  }

  listAuditLogs(params: { limit?: number; action?: string; actor?: string } = {}): Promise<{ logs: AuditLogEntry[] }> {
    const q = new URLSearchParams();
    if (params.limit) q.set('limit', String(params.limit));
    if (params.action) q.set('action', params.action);
    if (params.actor) q.set('actor', params.actor);
    const qs = q.toString();
    return this.request('GET', `/api/v1/server/audit-logs${qs ? `?${qs}` : ''}`);
  }

  async downloadServerBackup(): Promise<Blob> {
    const tokenUsed = this.accessToken;
    const res = await fetch(this.baseUrl + '/api/v1/server/backup', {
      headers: { Authorization: `Bearer ${tokenUsed}` },
    });
    if (res.status === 401 && (await this.refreshAfter401(tokenUsed))) {
      return this.downloadServerBackup();
    }
    if (!res.ok) {
      throw new ApiError(res.status, 'backup_failed', 'Failed to download server backup');
    }
    return res.blob();
  }

  getCommunityMigration(communityId: string): Promise<{ migration: any }> {
    return this.request('GET', `/api/v1/server/communities/${encodeURIComponent(communityId)}/migration`);
  }

  migrateCommunity(communityId: string, newHost: string, newLocalpart: string): Promise<{ migration: any; event?: unknown }> {
    return this.request('POST', `/api/v1/server/communities/${encodeURIComponent(communityId)}/migrate`, {
      new_host: newHost,
      new_localpart: newLocalpart,
    });
  }

  retryCommunityMigration(communityId: string): Promise<{ migration: any }> {
    return this.request('POST', `/api/v1/server/communities/${encodeURIComponent(communityId)}/migration/retry`, {});
  }

  listCommunities(): Promise<{ communities: CommunitySummary[] }> {
    return this.request('GET', '/api/v1/communities');
  }

  discoverCommunities(q = ''): Promise<{ communities: CommunitySummary[] }> {
    const query = q ? `?q=${encodeURIComponent(q)}` : '';
    return this.request('GET', `/api/v1/discover/communities${query}`);
  }

  getCommunity(id: string): Promise<{ community: Community; membership: Member | null }> {
    return this.request('GET', `/api/v1/communities/${id}`);
  }

  resolveCommunity(handle: string): Promise<{ community: Community; joined: boolean }> {
    return this.request('GET', `/api/v1/communities/resolve?handle=${encodeURIComponent(handle)}`);
  }

  createCommunity(input: {
    name: string;
    description?: string;
    join_policy?: string;
    visibility?: string;
  }): Promise<{ community: Community; event: LinoaEvent }> {
    return this.request('POST', '/api/v1/communities', input);
  }

  joinCommunity(id: string, inviteCode?: string): Promise<JoinResult> {
    return this.request('POST', `/api/v1/communities/${id}/join`, inviteCode ? { invite_code: inviteCode } : {});
  }

  getJoinRequest(requestId: string): Promise<{ request_id: string; community_id: string; status: string; community?: Community }> {
    return this.request('GET', `/api/v1/join-requests/${requestId}`);
  }

  listJoinRequests(communityId: string): Promise<{ join_requests: any[] }> {
    return this.request('GET', `/api/v1/communities/${communityId}/join-requests`);
  }

  approveJoinRequest(communityId: string, requestId: string): Promise<{ event: LinoaEvent }> {
    return this.request('POST', `/api/v1/communities/${communityId}/join-requests/${requestId}/approve`, {});
  }

  denyJoinRequest(communityId: string, requestId: string): Promise<{ status: string }> {
    return this.request('POST', `/api/v1/communities/${communityId}/join-requests/${requestId}/deny`, {});
  }

  createInvite(communityId: string, input: { max_uses?: number | null; expires_at?: string | null }): Promise<{ invite: Invite }> {
    return this.request('POST', `/api/v1/communities/${communityId}/invites`, input);
  }

  listInvites(communityId: string): Promise<{ invites: Invite[] }> {
    return this.request('GET', `/api/v1/communities/${communityId}/invites`);
  }

  revokeInvite(communityId: string, inviteId: string): Promise<void> {
    return this.request('DELETE', `/api/v1/communities/${communityId}/invites/${inviteId}`, undefined);
  }

  resolveInvite(host: string, code: string): Promise<{ community: Community; invite_valid: boolean }> {
    return this.request('POST', '/api/v1/invites/resolve', { host, code });
  }

  leaveCommunity(id: string): Promise<void> {
    return this.request('POST', `/api/v1/communities/${id}/leave`, {});
  }

  transferOwnership(communityId: string, newOwner: string): Promise<{ event: LinoaEvent }> {
    return this.request('POST', `/api/v1/communities/${communityId}/transfer-ownership`, { new_owner: newOwner });
  }

  deleteCommunity(communityId: string): Promise<{ event: LinoaEvent }> {
    return this.request('DELETE', `/api/v1/communities/${communityId}`, undefined);
  }

  listMembers(communityId: string): Promise<{ members: Member[] }> {
    return this.request('GET', `/api/v1/communities/${communityId}/members`);
  }

  listBotCommands(communityId: string): Promise<{ commands: BotCommand[] }> {
    return this.request('GET', `/api/v1/communities/${communityId}/commands`);
  }

  listRoles(communityId: string): Promise<{ roles: Role[] }> {
    return this.request('GET', `/api/v1/communities/${communityId}/roles`);
  }

  listCommunityAssets(communityId: string): Promise<CommunityAssets> {
    return this.request('GET', `/api/v1/communities/${communityId}/assets`);
  }

  listWebhooks(communityId: string): Promise<{ webhooks: Webhook[] }> {
    return this.request('GET', `/api/v1/communities/${communityId}/webhooks`);
  }

  createWebhook(communityId: string, input: { name: string; channel_id: string }): Promise<{ webhook: Webhook }> {
    return this.request('POST', `/api/v1/communities/${communityId}/webhooks`, input);
  }

  deleteWebhook(communityId: string, webhookId: string): Promise<void> {
    return this.request(
      'DELETE',
      `/api/v1/communities/${communityId}/webhooks/${encodeURIComponent(webhookId)}`,
      undefined,
    );
  }

  listOutgoingWebhooks(communityId: string): Promise<{ webhooks: OutgoingWebhook[] }> {
    return this.request('GET', `/api/v1/communities/${communityId}/outgoing-webhooks`);
  }

  createOutgoingWebhook(
    communityId: string,
    input: { name: string; channel_id: string; url: string },
  ): Promise<{ webhook: OutgoingWebhook }> {
    return this.request('POST', `/api/v1/communities/${communityId}/outgoing-webhooks`, input);
  }

  deleteOutgoingWebhook(communityId: string, webhookId: string): Promise<void> {
    return this.request(
      'DELETE',
      `/api/v1/communities/${communityId}/outgoing-webhooks/${encodeURIComponent(webhookId)}`,
      undefined,
    );
  }

  createCommunityAsset(
    communityId: string,
    input: { kind: 'emoji' | 'sticker'; name: string; attachment_id: string },
  ): Promise<{ asset: CustomAsset; event: LinoaEvent }> {
    return this.request('POST', `/api/v1/communities/${communityId}/assets`, input);
  }

  deleteCommunityAsset(communityId: string, assetId: string): Promise<{ event: LinoaEvent }> {
    return this.request(
      'DELETE',
      `/api/v1/communities/${communityId}/assets/${encodeURIComponent(assetId)}`,
      undefined,
    );
  }

  async fetchCommunityAssetImage(communityId: string, assetId: string): Promise<Blob> {
    const tokenUsed = this.accessToken;
    const res = await fetch(
      this.baseUrl +
        `/api/v1/communities/${encodeURIComponent(communityId)}/assets/${encodeURIComponent(assetId)}/image`,
      { headers: { Authorization: `Bearer ${tokenUsed}` } },
    );
    if (res.status === 401 && (await this.refreshAfter401(tokenUsed))) {
      return this.fetchCommunityAssetImage(communityId, assetId);
    }
    if (!res.ok) {
      throw new ApiError(res.status, 'asset_failed', 'Failed to load asset image');
    }
    return res.blob();
  }

  createChannel(communityId: string, input: { name: string; topic?: string; visibility?: string; slowmode_seconds?: number }): Promise<{ channel: Channel; event: LinoaEvent }> {
    return this.request('POST', `/api/v1/communities/${communityId}/channels`, input);
  }

  updateChannel(
    channelId: string,
    input: {
      name?: string;
      topic?: string;
      category?: string;
      visibility?: string;
      allowed_roles?: string[];
      overrides?: ChannelOverride[];
      position?: number;
      slowmode_seconds?: number;
    },
  ): Promise<{ channel: Channel; event: LinoaEvent }> {
    return this.request('PATCH', `/api/v1/channels/${channelId}`, input);
  }

  deleteChannel(channelId: string): Promise<{ event: LinoaEvent }> {
    return this.request('DELETE', `/api/v1/channels/${channelId}`, undefined);
  }

  createRole(
    communityId: string,
    input: { name: string; color?: string; position?: number; permissions?: string[]; mentionable?: boolean },
  ): Promise<{ role: Role; event: LinoaEvent }> {
    return this.request('POST', `/api/v1/communities/${communityId}/roles`, input);
  }

  updateRole(
    communityId: string,
    roleId: string,
    input: { name?: string; color?: string; position?: number; permissions?: string[]; mentionable?: boolean },
  ): Promise<{ role: Role; event: LinoaEvent }> {
    return this.request('PATCH', `/api/v1/communities/${communityId}/roles/${roleId}`, input);
  }

  deleteRole(communityId: string, roleId: string): Promise<{ event: LinoaEvent }> {
    return this.request('DELETE', `/api/v1/communities/${communityId}/roles/${roleId}`, undefined);
  }

  updateMemberRoles(communityId: string, handle: string, roles: string[]): Promise<{ event: LinoaEvent }> {
    return this.request('PATCH', `/api/v1/communities/${communityId}/members/${encodeURIComponent(handle)}`, { roles });
  }

  kickMember(communityId: string, handle: string, reason?: string): Promise<{ event: LinoaEvent }> {
    const q = reason ? `?reason=${encodeURIComponent(reason)}` : '';
    return this.request('DELETE', `/api/v1/communities/${communityId}/members/${encodeURIComponent(handle)}${q}`, undefined);
  }

  listBans(communityId: string): Promise<{ bans: { user: string; reason: string | null; created_at: string }[] }> {
    return this.request('GET', `/api/v1/communities/${communityId}/bans`);
  }

  banMember(communityId: string, handle: string, reason?: string | null): Promise<{ event: LinoaEvent }> {
    return this.request('POST', `/api/v1/communities/${communityId}/bans`, { user: handle, reason: reason ?? null });
  }

  unbanMember(communityId: string, handle: string): Promise<{ event: LinoaEvent }> {
    return this.request('DELETE', `/api/v1/communities/${communityId}/bans/${encodeURIComponent(handle)}`, undefined);
  }

  timeoutMember(communityId: string, handle: string, until: string | null, reason?: string | null): Promise<{ event: LinoaEvent }> {
    return this.request('POST', `/api/v1/communities/${communityId}/members/${encodeURIComponent(handle)}/timeout`, {
      until,
      reason: reason ?? null,
    });
  }

  listMessages(channelId: string, limit = 50): Promise<{ events: LinoaEvent[]; has_more: boolean; latest_seq: number }> {
    return this.request('GET', `/api/v1/channels/${channelId}/messages?limit=${limit}`);
  }

  searchMessages(q: string, opts: { communityId?: string; channelId?: string; limit?: number } = {}): Promise<{ results: SearchResult[] }> {
    const params = new URLSearchParams();
    params.set('q', q);
    if (opts.communityId) params.set('community_id', opts.communityId);
    if (opts.channelId) params.set('channel_id', opts.channelId);
    if (opts.limit) params.set('limit', String(opts.limit));
    return this.request('GET', `/api/v1/search?${params.toString()}`);
  }

  sendMessage(
    channelId: string,
    content: string,
    replyTo?: string | null,
    attachments?: AttachmentRef[],
    mentions?: string[],
    mentionEveryone?: boolean,
    mentionRoles?: string[],
    idempotencyKey?: string,
    actorSignature?: ActorSignature | null,
    forwardedFrom?: ForwardedFrom | null,
  ): Promise<{ event: LinoaEvent }> {
    const payload = buildMessagePayload({
      content,
      replyTo,
      attachments,
      mentions,
      mentionEveryone,
      mentionRoles,
      forwardedFrom,
    });
    return this.requestWithActorSignature(
      'POST',
      `/api/v1/channels/${channelId}/messages`,
      actorSignature ? { ...payload, actor_signature: actorSignature } : payload,
      payload,
      actorSignature,
      idempotencyKey,
    );
  }

  scheduleMessage(
    channelId: string,
    input: {
      content: string;
      reply_to?: string | null;
      attachments?: AttachmentRef[];
      mentions?: string[];
      mention_roles?: string[];
      mention_everyone?: boolean;
      scheduled_for: string;
    },
  ): Promise<{ scheduled_message: ScheduledMessage }> {
    return this.request('POST', `/api/v1/channels/${channelId}/scheduled-messages`, input);
  }

  listScheduledMessages(channelId?: string): Promise<{ scheduled_messages: ScheduledMessage[] }> {
    const q = channelId ? `?channel_id=${encodeURIComponent(channelId)}` : '';
    return this.request('GET', `/api/v1/scheduled-messages${q}`);
  }

  cancelScheduledMessage(scheduleId: string): Promise<void> {
    return this.request('DELETE', `/api/v1/scheduled-messages/${encodeURIComponent(scheduleId)}`, undefined);
  }

  getMessageHistory(eventId: string): Promise<MessageHistory> {
    return this.request('GET', `/api/v1/messages/${eventId}/history`);
  }

  listBookmarks(): Promise<{ bookmarks: BookmarkView[] }> {
    return this.request('GET', '/api/v1/bookmarks');
  }

  bookmarkMessage(eventId: string): Promise<{ bookmarked: boolean }> {
    return this.request('PUT', `/api/v1/messages/${eventId}/bookmark`, {});
  }

  unbookmarkMessage(eventId: string): Promise<{ bookmarked: boolean }> {
    return this.request('DELETE', `/api/v1/messages/${eventId}/bookmark`, undefined);
  }

  reportMessage(eventId: string, reason: string): Promise<{ report: ReportView; created: boolean }> {
    return this.request('POST', `/api/v1/messages/${eventId}/report`, { reason });
  }

  listReports(communityId: string, status = 'open'): Promise<{ reports: ReportView[] }> {
    return this.request(
      'GET',
      `/api/v1/communities/${communityId}/reports?status=${encodeURIComponent(status)}`,
    );
  }

  updateReport(
    communityId: string,
    reportId: string,
    input: { status: string; note?: string },
  ): Promise<{ report: ReportView }> {
    return this.request(
      'PATCH',
      `/api/v1/communities/${communityId}/reports/${encodeURIComponent(reportId)}`,
      input,
    );
  }

  listReadStates(communityId: string): Promise<{ read_states: { channel_id: string; last_read_seq: number; updated_at: string }[] }> {
    return this.request('GET', `/api/v1/read-states?community_id=${encodeURIComponent(communityId)}`);
  }

  listMessagesAfter(channelId: string, afterSeq: number, limit = 100): Promise<{ events: LinoaEvent[]; has_more: boolean; latest_seq: number }> {
    return this.request('GET', `/api/v1/channels/${channelId}/messages?after_seq=${afterSeq}&limit=${limit}`);
  }

  async uploadAttachment(file: File): Promise<AttachmentRef> {
    const buf = await file.arrayBuffer();
    const digest = await crypto.subtle.digest('SHA-256', buf);
    const sha256 = Array.from(new Uint8Array(digest))
      .map((b) => b.toString(16).padStart(2, '0'))
      .join('');
    const contentType = file.type || 'application/octet-stream';
    const filename = file.name.trim() || file.name;
    const meta = await this.request<{ attachment_id: string; upload_url: string; expires_at: string }>(
      'POST',
      '/api/v1/attachments',
      { filename, content_type: contentType, size_bytes: buf.byteLength, sha256 },
    );
    const tokenUsed = this.accessToken;
    const res = await fetch(this.baseUrl + meta.upload_url, {
      method: 'PUT',
      headers: { Authorization: `Bearer ${tokenUsed}`, 'Content-Type': contentType },
      body: buf,
    });
    if (res.status === 401 && (await this.refreshAfter401(tokenUsed))) {
      return this.uploadAttachment(file);
    }
    if (!res.ok) {
      throw new ApiError(res.status, 'upload_failed', 'Failed to upload attachment');
    }
    return {
      attachment_id: meta.attachment_id,
      filename,
      content_type: contentType,
      size_bytes: buf.byteLength,
      sha256,
    };
  }

  async uploadE2EEAttachment(ciphertext: Uint8Array): Promise<{ attachment_id: string }> {
    const body = ciphertext.buffer.slice(
      ciphertext.byteOffset,
      ciphertext.byteOffset + ciphertext.byteLength,
    ) as ArrayBuffer;
    const digest = await crypto.subtle.digest('SHA-256', body);
    const sha256 = Array.from(new Uint8Array(digest))
      .map((b) => b.toString(16).padStart(2, '0'))
      .join('');
    const meta = await this.request<{ attachment_id: string; upload_url: string; expires_at: string }>(
      'POST',
      '/api/v1/e2ee/attachments',
      { size_bytes: body.byteLength, sha256 },
    );
    const tokenUsed = this.accessToken;
    const res = await fetch(this.baseUrl + meta.upload_url, {
      method: 'PUT',
      headers: { Authorization: `Bearer ${tokenUsed}`, 'Content-Type': 'application/octet-stream' },
      body,
    });
    if (res.status === 401 && (await this.refreshAfter401(tokenUsed))) {
      return this.uploadE2EEAttachment(ciphertext);
    }
    if (!res.ok) {
      throw new ApiError(res.status, 'upload_failed', 'Failed to upload encrypted attachment');
    }
    return { attachment_id: meta.attachment_id };
  }

  async downloadE2EEAttachment(attachmentId: string): Promise<ArrayBuffer> {
    const tokenUsed = this.accessToken;
    const res = await fetch(this.baseUrl + '/api/v1/e2ee/attachments/' + encodeURIComponent(attachmentId), {
      headers: { Authorization: `Bearer ${tokenUsed}` },
    });
    if (res.status === 401 && (await this.refreshAfter401(tokenUsed))) {
      return this.downloadE2EEAttachment(attachmentId);
    }
    if (!res.ok) {
      throw new ApiError(res.status, 'download_failed', 'Failed to download encrypted attachment');
    }
    return res.arrayBuffer();
  }

  getNotificationPrefs(): Promise<import('./notifyPrefs').NotifyPrefs> {
    return this.request('GET', '/api/v1/users/@me/notification-prefs');
  }

  setNotificationPrefs(
    prefs: import('./notifyPrefs').NotifyPrefs,
  ): Promise<import('./notifyPrefs').NotifyPrefs> {
    return this.request('PUT', '/api/v1/users/@me/notification-prefs', prefs);
  }

  getIceServers(): Promise<{
    ice_servers: RTCIceServer[];
    ttl: number;
    turn_configured?: boolean;
    expires_at?: string;
  }> {
    return this.request('GET', '/api/v1/voice/ice-servers');
  }

  getE2EEBackupInfo(): Promise<{
    exists: boolean;
    size_bytes?: number;
    sha256?: string;
    kdf?: string;
    iterations?: number;
    format_version?: number;
    updated_at?: string;
  }> {
    return this.request('GET', '/api/v1/e2ee/backup/info');
  }

  async uploadE2EEBackup(
    payload: Uint8Array,
    meta: { sha256: string; kdf: string; iterations: number; format_version: number },
  ): Promise<{ size_bytes: number; updated_at: string }> {
    const body = payload.buffer.slice(payload.byteOffset, payload.byteOffset + payload.byteLength) as ArrayBuffer;
    const tokenUsed = this.accessToken;
    const res = await fetch(this.baseUrl + '/api/v1/e2ee/backup', {
      method: 'PUT',
      headers: {
        Authorization: `Bearer ${tokenUsed}`,
        'Content-Type': 'application/octet-stream',
        'X-Linoa-Backup-Sha256': meta.sha256,
        'X-Linoa-Backup-Kdf': meta.kdf,
        'X-Linoa-Backup-Iterations': String(meta.iterations),
        'X-Linoa-Backup-Version': String(meta.format_version),
      },
      body,
    });
    if (res.status === 401 && (await this.refreshAfter401(tokenUsed))) {
      return this.uploadE2EEBackup(payload, meta);
    }
    if (!res.ok) {
      throw new ApiError(res.status, 'backup_failed', 'Failed to upload encrypted backup');
    }
    return res.json();
  }

  async downloadE2EEBackup(): Promise<{
    data: ArrayBuffer;
    sha256: string;
    kdf: string;
    iterations: number;
    format_version: number;
  }> {
    const tokenUsed = this.accessToken;
    const res = await fetch(this.baseUrl + '/api/v1/e2ee/backup', {
      headers: { Authorization: `Bearer ${tokenUsed}` },
    });
    if (res.status === 401 && (await this.refreshAfter401(tokenUsed))) {
      return this.downloadE2EEBackup();
    }
    if (!res.ok) {
      throw new ApiError(res.status, res.status === 404 ? 'not_found' : 'download_failed', 'Failed to download encrypted backup');
    }
    return {
      data: await res.arrayBuffer(),
      sha256: res.headers.get('X-Linoa-Backup-Sha256') || '',
      kdf: res.headers.get('X-Linoa-Backup-Kdf') || '',
      iterations: Number(res.headers.get('X-Linoa-Backup-Iterations') || '0'),
      format_version: Number(res.headers.get('X-Linoa-Backup-Version') || '0'),
    };
  }

  deleteE2EEBackup(): Promise<void> {
    return this.request('DELETE', '/api/v1/e2ee/backup', undefined);
  }

  async downloadAttachment(attachmentId: string): Promise<Blob> {
    const tokenUsed = this.accessToken;
    const res = await fetch(this.baseUrl + '/api/v1/attachments/' + attachmentId, {
      headers: { Authorization: `Bearer ${tokenUsed}` },
    });
    if (res.status === 401 && (await this.refreshAfter401(tokenUsed))) {
      return this.downloadAttachment(attachmentId);
    }
    if (!res.ok) {
      throw new ApiError(res.status, 'download_failed', 'Failed to download attachment');
    }
    return res.blob();
  }

  setAvatar(attachmentId: string | null): Promise<User> {
    return this.request('PATCH', '/api/v1/users/@me', { avatar_attachment_id: attachmentId ?? '' });
  }

  updateCommunity(communityId: string, input: { name?: string; description?: string; visibility?: string; join_policy?: string; icon_attachment_id?: string }): Promise<{ community: Community; event: LinoaEvent }> {
    return this.request('PATCH', `/api/v1/communities/${communityId}`, input);
  }

  async fetchAvatar(handle: string): Promise<Blob> {
    const tokenUsed = this.accessToken;
    const res = await fetch(this.baseUrl + '/api/v1/users/' + encodeURIComponent(handle) + '/avatar', {
      headers: { Authorization: `Bearer ${tokenUsed}` },
    });
    if (res.status === 401 && (await this.refreshAfter401(tokenUsed))) {
      return this.fetchAvatar(handle);
    }
    if (!res.ok) {
      throw new ApiError(res.status, 'avatar_failed', 'Failed to load avatar');
    }
    return res.blob();
  }

  editMessage(eventId: string, content: string, actorSignature?: ActorSignature | null): Promise<{ event: LinoaEvent }> {
    const unsigned = { content };
    return this.requestWithActorSignature(
      'PATCH',
      `/api/v1/messages/${eventId}`,
      actorSignature ? { ...unsigned, actor_signature: actorSignature } : unsigned,
      unsigned,
      actorSignature,
    );
  }

  getThread(eventId: string): Promise<{ root_event_id: string; reply_count: number; events: LinoaEvent[] }> {
    return this.request('GET', `/api/v1/messages/${eventId}/thread`);
  }

  listPins(communityId: string): Promise<{ pins: PinnedMessage[] }> {
    return this.request('GET', `/api/v1/communities/${communityId}/pins`);
  }

  pinMessage(eventId: string): Promise<{ event: LinoaEvent | null }> {
    return this.request('PUT', `/api/v1/messages/${eventId}/pin`, {});
  }

  unpinMessage(eventId: string): Promise<{ event: LinoaEvent | null }> {
    return this.request('DELETE', `/api/v1/messages/${eventId}/pin`, undefined);
  }

  deleteMessage(eventId: string, actorSignature?: ActorSignature | null): Promise<{ event: LinoaEvent }> {
    return this.requestWithActorSignature(
      'DELETE',
      `/api/v1/messages/${eventId}`,
      actorSignature ? { actor_signature: actorSignature } : undefined,
      undefined,
      actorSignature,
    );
  }

  addReaction(eventId: string, emoji: string, actorSignature?: ActorSignature | null): Promise<{ event: LinoaEvent | null }> {
    return this.requestWithActorSignature(
      'PUT',
      `/api/v1/messages/${eventId}/reactions/${encodeURIComponent(emoji)}`,
      actorSignature ? { actor_signature: actorSignature } : undefined,
      undefined,
      actorSignature,
    );
  }

  removeReaction(eventId: string, emoji: string, actorSignature?: ActorSignature | null): Promise<{ event: LinoaEvent | null }> {
    return this.requestWithActorSignature(
      'DELETE',
      `/api/v1/messages/${eventId}/reactions/${encodeURIComponent(emoji)}`,
      actorSignature ? { actor_signature: actorSignature } : undefined,
      undefined,
      actorSignature,
    );
  }

  setRead(channelId: string, lastReadSeq: number): Promise<void> {
    return this.request('PUT', `/api/v1/channels/${channelId}/read`, { last_read_seq: lastReadSeq });
  }

  updateDMPolicy(dmPolicy: 'open' | 'requests' | 'closed'): Promise<User> {
    return this.request('PATCH', '/api/v1/users/@me', { dm_policy: dmPolicy });
  }

  // ---- E2EE ----

  putIdentityKey(body: unknown): Promise<User> {
    return this.request('PUT', '/api/v1/users/@me/identity-key', body);
  }

  deleteIdentityKey(): Promise<void> {
    return this.request('DELETE', '/api/v1/users/@me/identity-key', undefined);
  }

  putDeviceKey(deviceId: string, identityKey: string): Promise<{ device_id: string; device_key_id: string; identity_key: string }> {
    return this.request('PUT', `/api/v1/devices/${deviceId}/key`, { identity_key: identityKey });
  }

  putDeviceCertificate(deviceId: string, identityCert: unknown): Promise<void> {
    return this.request('PUT', `/api/v1/devices/${deviceId}/certificate`, { identity_cert: identityCert });
  }

  putKeyPackages(deviceId: string, body: { key_packages: string[]; last_resort_key_package?: string }): Promise<void> {
    return this.request('PUT', `/api/v1/devices/${deviceId}/key-packages`, body);
  }

  getE2EEUser(handle: string): Promise<E2EEUser> {
    return this.request('GET', `/api/v1/e2ee/users/${encodeURIComponent(handle)}`);
  }

  claimKeyPackages(handle: string, body: { device_id: string; count?: number; claim_id?: string }): Promise<{
    claim_id: string;
    device_id: string;
    key_packages: string[];
    last_resort: boolean;
  }> {
    return this.request('POST', `/api/v1/e2ee/users/${encodeURIComponent(handle)}/key-packages/claim`, body);
  }

  sendEnvelope(body: {
    conversation_id: string;
    sequencer: string;
    sender_device_id: string;
    recipients: string[];
    epoch: number;
    content_type: string;
    ciphertext: string;
  }): Promise<{ envelope_id: string; sequencer: string; envelope_seq: number }> {
    return this.request('POST', '/api/v1/e2ee/envelopes', body);
  }

  pullEnvelopes(since?: string, limit = 100): Promise<{ envelopes: EncryptedEnvelope[]; next_cursor: string }> {
    const params = new URLSearchParams();
    if (since) params.set('since', since);
    params.set('limit', String(limit));
    return this.request('GET', `/api/v1/e2ee/envelopes?${params.toString()}`);
  }

  ackEnvelopes(envelopeIds: string[]): Promise<void> {
    return this.request('POST', '/api/v1/e2ee/envelopes/ack', { envelope_ids: envelopeIds });
  }

  listDMRequests(): Promise<{ requests: DMRequestInfo[] }> {
    return this.request('GET', '/api/v1/e2ee/requests');
  }

  acceptDMRequest(handle: string): Promise<void> {
    return this.request('POST', `/api/v1/e2ee/requests/${encodeURIComponent(handle)}/accept`, {});
  }

  rejectDMRequest(handle: string): Promise<void> {
    return this.request('POST', `/api/v1/e2ee/requests/${encodeURIComponent(handle)}/reject`, {});
  }

  blockPeer(handle: string): Promise<void> {
    return this.request('POST', `/api/v1/e2ee/peers/${encodeURIComponent(handle)}/block`, {});
  }

  unblockPeer(handle: string): Promise<void> {
    return this.request('DELETE', `/api/v1/e2ee/peers/${encodeURIComponent(handle)}/block`, undefined);
  }

  // helpers for saving session
  static tokenPayload(t: TokenResponse): { access_token: string; refresh_token: string; device: Device; user: User } {
    return {
      access_token: t.access_token,
      refresh_token: t.refresh_token,
      device: t.device,
      user: t.user,
    };
  }
}
