export interface MediaRef {
  attachment_id: string;
  content_type: string;
  size_bytes: number;
  sha256: string;
}

export interface User {
  user_id: string;
  handle: string;
  display_name: string;
  avatar: MediaRef | null;
  bio: string;
  home_server?: string;
  identity_key?: unknown;
  created_at: string;
  dm_policy?: string;
  email?: string | null;
  email_verified?: boolean;
  is_server_admin?: boolean;
  is_bot?: boolean;
  mfa_enabled?: boolean;
  presence_status?: string;
  status_text?: string;
  status_emoji?: string;
}

export type LoginResponse = TokenResponse | { mfa_required: true; mfa_token: string };

export interface ServerSetupState {
  server_name: string;
  setup_required: boolean;
  display_name: string;
  description: string;
  registration_mode: string;
  directory_enabled: boolean;
  pow_enabled: boolean;
  email_verification_required?: boolean;
  email_verification_available?: boolean;
}

export interface ServerSettingsInput {
  display_name?: string;
  description?: string;
  registration_mode?: string;
  directory_enabled?: boolean;
  pow_enabled?: boolean;
  email_verification_required?: boolean;
}

export interface Device {
  device_id: string;
  name: string;
  created_at: string;
}

export interface TokenResponse {
  user: User;
  device: Device;
  token_type: string;
  access_token: string;
  refresh_token: string;
  expires_in: number;
}

export interface ChannelOverride {
  role_id: string;
  allow: string[];
  deny: string[];
}

export interface Channel {
  channel_id: string;
  name: string;
  topic: string | null;
  category: string | null;
  position: number;
  visibility: 'public' | 'restricted';
  allowed_roles: string[];
  overrides: ChannelOverride[];
  slowmode_seconds: number;
}

export interface Role {
  role_id: string;
  name: string;
  color: string | null;
  position: number;
  permissions: string[];
  mentionable: boolean;
}

export interface Authority {
  mode: string;
  host: string;
  replicas: string[];
}

export interface Community {
  community_id: string;
  handle: string;
  name: string;
  description: string;
  icon: MediaRef | null;
  visibility: string;
  join_policy: string;
  owner: string;
  authority: Authority;
  latest_seq: number;
  history_floor_seq: number;
  member_count: number;
  everyone_role_id: string;
  channels: Channel[];
  roles: Role[];
  permissions: string[];
  migrated_from: string | null;
  created_at: string;
}

export interface CommunitySummary {
  community_id: string;
  handle: string;
  name: string;
  description?: string;
  join_policy?: string;
  icon: MediaRef | null;
  authority: Authority;
  member_count: number;
  latest_seq: number;
  local_last_applied_seq: number;
  is_remote: boolean;
}

export interface Member {
  user: {
    user_id: string;
    handle: string;
    profile: {
      display_name: string;
      avatar: MediaRef | null;
      is_bot?: boolean;
      presence?: string;
      status_text?: string;
      status_emoji?: string;
    };
  };
  roles: string[];
  home_server: string;
  joined_at: string;
  timed_out_until: string | null;
}

export interface ActorSignature {
  key_id: string;
  alg: string;
  value: string;
}

export interface AssetImage {
  attachment_id: string;
  filename: string;
  content_type: string;
  size_bytes: number;
  sha256: string;
}

export interface CustomAsset {
  asset_id: string;
  kind: 'emoji' | 'sticker';
  name: string;
  image: AssetImage;
  created_by: string;
  created_at: string;
}

export interface CommunityAssets {
  emojis: CustomAsset[];
  stickers: CustomAsset[];
}

export interface LinoaEvent {
  event_id: string;
  community_id: string;
  seq: number;
  type: string;
  actor: string;
  origin_server: string;
  origin_epoch: string;
  origin_seq: number;
  channel_id?: string | null;
  created_at: string;
  payload: any;
  payload_sha256: string;
  actor_signature?: ActorSignature | null;
  signatures: any[];
}

export interface EventStub {
  community_id: string;
  seq: number;
  type: 'redacted';
}

export interface AttachmentRef {
  attachment_id: string;
  filename: string;
  content_type: string;
  size_bytes: number;
  sha256: string;
}

export interface ForwardedFrom {
  event_id: string;
  author: string;
  display_name: string;
  channel_name?: string;
  community_name?: string;
  created_at: string;
}

export interface BotCommandBot {
  user_id: string;
  handle: string;
  display_name: string;
  avatar: MediaRef | null;
}

export interface BotCommand {
  command_id: string;
  name: string;
  description: string;
  args_hint: string;
  bot: BotCommandBot;
  created_at?: string;
  updated_at?: string;
}

export interface OAuthApp {
  app_id: string;
  name: string;
  description: string;
  client_id: string;
  client_type: 'public' | 'confidential';
  redirect_uris: string[];
  scopes: string[];
  created_at: string;
  client_secret?: string;
}

export interface OAuthConnection {
  token_id: string;
  app_id: string;
  name: string;
  description: string;
  client_id: string;
  scopes: string[];
  created_at: string;
  last_used_at?: string | null;
  expires_at: string;
}

export interface OAuthAuthorizeInfo {
  app: {
    app_id: string;
    name: string;
    description: string;
    client_id: string;
    client_type: 'public' | 'confidential';
    owner_handle?: string;
  };
  redirect_uri: string;
  scopes: string[];
  scope_descriptions: Record<string, string>;
  scope: string;
  state: string;
  requested_by: string;
}

export interface WebhookInfo {
  webhook_id?: string;
  name?: string;
}

export interface Webhook {
  webhook_id: string;
  community_id: string;
  channel_id: string;
  channel_name?: string;
  name: string;
  created_by: string;
  created_at: string;
  url?: string;
  token?: string;
}

export interface OutgoingWebhook {
  webhook_id: string;
  community_id: string;
  channel_id: string;
  channel_name?: string;
  name: string;
  url: string;
  created_by: string;
  created_at: string;
  secret?: string;
}

export interface MessageView {
  id: string;
  seq: number;
  actor: string;
  displayName: string;
  content: string;
  redacted: boolean;
  edited: boolean;
  createdAt: string;
  reactions: Record<string, string[]>;
  replyTo: string | null;
  attachments: AttachmentRef[];
  mentions: string[];
  mentionEveryone: boolean;
  pinned: boolean;
  actorSigned: boolean;
  forwardedFrom: ForwardedFrom | null;
  webhook: WebhookInfo | null;
  isBot: boolean;
}

export interface ReportMessageInfo {
  event_id: string;
  channel_id: string;
  channel_name: string;
  actor: string;
  actor_display_name: string;
  content: string;
  redacted: boolean;
  attachment_count: number;
  created_at: string;
}

export interface ReportView {
  report_id: string;
  community_id: string;
  channel_id: string;
  message_event_id: string;
  reporter: string;
  reporter_display_name: string;
  reason: string;
  status: 'open' | 'resolved' | 'dismissed' | string;
  created_at: string;
  resolved_by?: string | null;
  resolved_at?: string | null;
  resolution_note?: string | null;
  message?: ReportMessageInfo | null;
}

export interface BookmarkView {
  event_id: string;
  community_id: string;
  community_name: string;
  channel_id: string;
  channel_name: string;
  actor: string;
  content: string;
  created_at: string;
  bookmarked_at: string;
}

export interface PinnedMessage {
  event_id: string;
  channel_id: string;
  channel_name: string;
  actor: string;
  content: string;
  pinned_by: string;
  pinned_at: string;
  pinned_seq: number;
  created_at: string;
}

export interface Invite {
  invite_id: string;
  code: string;
  community_id: string;
  creator_handle: string;
  max_uses: number | null;
  uses: number;
  expires_at: string | null;
  revoked: boolean;
  created_at: string;
  url: string;
}

export interface JoinResult {
  status: 'joined' | 'pending';
  community?: Community;
  request_id?: string;
}


export interface E2EEDevice {
  device_id: string;
  name: string;
  revoked: boolean;
  device_key_id: string | null;
  identity_key: string | null;
  identity_cert: unknown;
  key_package_count: number;
  last_resort_available: boolean;
  created_at?: string;
}

export interface E2EEUser {
  user: string;
  devices: E2EEDevice[];
}

export interface EncryptedEnvelope {
  envelope_id: string;
  conversation_id: string;
  sequencer: string;
  envelope_seq: number;
  sender: string;
  sender_device_id: string;
  recipients: string[];
  epoch: number;
  content_type: string;
  ciphertext: string;
  created_at: string;
}

export interface DMRequestInfo {
  handle: string;
  sender_server: string;
  envelope_count: number;
  first_received_at: string;
}


export interface ServerInvite {
  invite_id: string;
  code: string;
  creator_handle: string;
  note: string;
  max_uses: number | null;
  uses: number;
  expires_at: string | null;
  revoked: boolean;
  created_at: string;
  url: string;
}

export interface CreatedServerBot {
  bot: User;
  access_token: string;
  refresh_token: string;
  device_id: string;
  expires_at: string;
}

export interface StoredSession {
  serverUrl: string;
  access_token: string;
  refresh_token: string;
  user: User;
  device: { device_id: string; name: string; created_at: string };
}

export interface EquivocationProof {
  proof_id: string;
  community_id: string;
  host: string;
  seq: number;
  event_id_a: string;
  event_hash_a: string;
  event_id_b: string;
  event_hash_b: string;
  checkpoint_a_json: string;
  checkpoint_b_json: string;
  detected_at: string;
  source_server: string;
}

export interface AdminUser {
  user_id: string;
  handle: string;
  display_name: string;
  avatar: MediaRef | null;
  bio: string;
  created_at: string;
  is_server_admin: boolean;
  is_bot?: boolean;
  dm_policy?: string;
}

export interface AdminCommunitySummary {
  community_id: string;
  handle: string;
  name: string;
  description: string;
  visibility: string;
  join_policy: string;
  owner: string;
  member_count: number;
  created_at: string;
}

export interface UserDevice {
  device: Device & { revoked?: boolean };
  current: boolean;
  last_seen_at: string | null;
  sessions: { session_id: string; created_at: string; current: boolean }[];
}

export interface SearchResult {
  event_id: string;
  community_id: string;
  community_name: string;
  community_handle: string;
  channel_id: string;
  channel_name: string;
  actor: string;
  content: string;
  created_at: string;
  seq: number;
}

export interface FederationBlock {
  server: string;
  reason: string;
  created_at: string;
}

export interface AuditLogEntry {
  id: number;
  actor_user_id: string;
  actor_handle: string;
  action: string;
  target: string;
  detail: string;
  created_at: string;
}

export interface ServerMetrics {
  users: number;
  communities: number;
  channels: number;
  roles: number;
  members: number;
  messages: number;
  events: number;
  attachments: number;
  e2ee_envelopes: number;
  sessions_active: number;
  devices_active: number;
  invites: number;
  audit_logs: number;
}


export interface ScheduledMessage {
  schedule_id: string;
  channel_id: string;
  channel_name?: string;
  community_id: string;
  scheduled_for: string;
  created_at: string;
  content: string;
  reply_to?: string | null;
  attachments?: AttachmentRef[];
  mention_count: number;
  mention_roles?: string[];
  mention_everyone?: boolean;
}

export interface MessageHistoryEntry {
  event_id: string;
  content: string;
  created_at: string;
  kind: 'original' | 'edit' | string;
}

export interface MessageHistory {
  message_id: string;
  deleted: boolean;
  versions: MessageHistoryEntry[];
}
