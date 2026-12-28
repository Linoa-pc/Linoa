import { Fragment, useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { Api, ApiError, buildMessagePayload, readStoredSessionTokens } from './api';
import AccountsModal from './AccountsModal';
import AttachmentPreview from './AttachmentPreview';
import AdminPage from './AdminPage';
import { AssetImage, resolveAssetByName, type AssetRenderContext } from './AssetImage';
import BookmarksModal from './BookmarksModal';
import { CommunityAssetsSection } from './CommunityAssetsSection';
import { CommunityWebhooksSection } from './CommunityWebhooksSection';
import { CommunityOutgoingWebhooksSection } from './CommunityOutgoingWebhooksSection';
import DeviceVerificationModal from './DeviceVerificationModal';
import DeveloperAppsModal from './DeveloperAppsModal';
import EditHistoryModal from './EditHistoryModal';
import ForwardModal from './ForwardModal';
import GroupMembersModal from './GroupMembersModal';
import NotificationSettingsModal from './NotificationSettingsModal';
import OAuthConsentScreen from './OAuthConsentScreen';
import PinnedMessagesModal from './PinnedMessagesModal';
import ProfileModal from './ProfileModal';
import ReportModal from './ReportModal';
import { CommunityReportsSection } from './CommunityReportsSection';
import { UserAvatar } from './UserAvatar';
import { cacheGet, cacheSet } from './offlineCache';
import { loadNotificationSound, playNotificationSound, saveNotificationSound, type NotificationSoundName } from './notificationSound';
import { loadNotifyPrefs, sanitizeNotifyPrefs, saveNotifyPrefs, shouldNotifyChannelMessage, type NotifyPayload } from './notifyPrefs';
import { loadAppearance, saveAppearance, type Appearance, type AccentName, type DensityName, type ThemeName } from './appearance';
import SearchModal from './SearchModal';
import ScheduledMessagesModal from './ScheduledMessagesModal';
import { MembersSection, RolesSection } from './CommunityAdminSections';
import { LinoaE2EE, type DmAttachment, type DmCallSignal, type DmConversation, type DmSnapshot } from './e2ee';
import { LangSwitch, useI18n } from './i18n';
import { getIceServers } from './voiceConfig';
import {
  createProcessedVoiceAudio,
  loadNoiseMode,
  saveNoiseMode,
  warmVoiceAudioContext,
  type NoiseMode,
  type ProcessedVoiceAudio,
} from './voiceAudio';
import { UiIcon } from './UiIcon';
import { solveProofOfWork } from './pow';
import { ServerIdentityNote, ServerSettingsFields } from './ServerSettings';
import type {
  ActorSignature,
  AttachmentRef,
  BookmarkView,
  BotCommand,
  Channel,
  ChannelOverride,
  Community,
  CommunityAssets,
  CommunitySummary,
  CustomAsset,
  ForwardedFrom,
  Invite,
  LinoaEvent,
  MediaRef,
  Member,
  MessageView,
  PinnedMessage,
  Role,
  SearchResult,
  ServerInvite,
  ServerSettingsInput,
  ServerSetupState,
  StoredSession,
  TokenResponse,
  User,
  UserDevice,
  WebhookInfo,
} from './types';

const SESSION_KEY = 'linoa.session.v1';
const QUICK_EMOJI = ['👍', '❤️', '😂', '🎉'];

type MentionCandidate =
  | { kind: 'user'; key: string; localpart: string; handle: string; displayName: string }
  | { kind: 'role'; key: string; id: string; name: string; color: string | null }
  | { kind: 'everyone'; key: string };

interface OutboxItem {
  id: string;
  channelId: string;
  content: string;
  replyTo: string | null;
  attachments: AttachmentRef[];
  mentions: string[];
  mentionEveryone: boolean;
  mentionRoles?: string[];
  createdAt: string;
  idempotencyKey: string;
}

interface DmCallPeerState {
  handle: string;
  status: 'connecting' | 'active';
  remoteStream?: MediaStream;
}

interface DmCallState {
  callId: string;
  conversationId: string;
  caller?: string;
  invitees: string[];
  peers: Record<string, DmCallPeerState>;
  media: 'audio' | 'video';
  direction: 'outgoing' | 'incoming';
  status: 'ringing' | 'incoming' | 'connecting' | 'active';
  localStream?: MediaStream;
  muted: boolean;
  videoEnabled: boolean;
}

function loadSession(): StoredSession | null {
  try {
    const raw = localStorage.getItem(SESSION_KEY);
    if (!raw) return null;
    const s = JSON.parse(raw) as StoredSession;
    if (!s.serverUrl || !s.access_token) return null;
    return s;
  } catch {
    return null;
  }
}

function saveSession(s: StoredSession) {
  localStorage.setItem(SESSION_KEY, JSON.stringify(s));
}

const ACCOUNTS_KEY = 'linoa.accounts.v1';

function accountKey(s: StoredSession): string {
  return `${s.serverUrl}|${s.user.user_id}`;
}

function loadAccounts(): StoredSession[] {
  try {
    const raw = localStorage.getItem(ACCOUNTS_KEY);
    if (!raw) return [];
    const parsed = JSON.parse(raw);
    if (!Array.isArray(parsed)) return [];
    return parsed.filter(
      (a): a is StoredSession =>
        !!a && typeof a.serverUrl === 'string' && typeof a.access_token === 'string' && !!a.user?.user_id && !!a.device?.device_id,
    );
  } catch {
    return [];
  }
}

function saveAccounts(list: StoredSession[]) {
  try {
    localStorage.setItem(ACCOUNTS_KEY, JSON.stringify(list));
  } catch {
    // ignore storage errors
  }
}

function upsertAccount(list: StoredSession[], session: StoredSession): StoredSession[] {
  const key = accountKey(session);
  const idx = list.findIndex((a) => accountKey(a) === key);
  if (idx >= 0) {
    const next = [...list];
    next[idx] = session;
    return next;
  }
  return [...list, session];
}

function isOfflineError(err: unknown): boolean {
  if (typeof navigator !== 'undefined' && !navigator.onLine) return true;
  return err instanceof ApiError && err.status === 0;
}

function mergeEvents(a: LinoaEvent[], b: LinoaEvent[]): LinoaEvent[] {
  const map = new Map<string, LinoaEvent>();
  for (const ev of a) map.set(ev.event_id, ev);
  for (const ev of b) map.set(ev.event_id, ev);
  return Array.from(map.values()).sort((x, y) => x.seq - y.seq);
}

function materialize(events: LinoaEvent[], members: Member[]): MessageView[] {
  const names = new Map<string, string>();
  const botHandles = new Set<string>();
  members.forEach((m) => {
    names.set(m.user.handle, m.user.profile.display_name || m.user.handle);
    if (m.user.profile.is_bot) botHandles.add(m.user.handle);
  });
  const msgs: MessageView[] = [];
  const byId = new Map<string, MessageView>();
  for (const ev of [...events].sort((a, b) => a.seq - b.seq)) {
    const p = ev.payload ?? {};
    if (ev.type === 'message.created') {
      const redacted = p.redacted === true;
      const webhook =
        !redacted && p.webhook && typeof p.webhook === 'object' ? (p.webhook as WebhookInfo) : null;
      const msg: MessageView = {
        id: ev.event_id,
        seq: ev.seq,
        actor: ev.actor,
        displayName: webhook?.name || names.get(ev.actor) || ev.actor,
        content: redacted ? '' : String(p.content ?? ''),
        redacted,
        edited: false,
        createdAt: ev.created_at,
        reactions: {},
        replyTo: p.reply_to ?? null,
        attachments: redacted ? [] : Array.isArray(p.attachments) ? p.attachments : [],
        mentions: redacted ? [] : Array.isArray(p.mentions) ? p.mentions.map((h: unknown) => String(h)) : [],
        mentionEveryone: !redacted && p.mention_everyone === true,
        pinned: false,
        actorSigned: !redacted && !!ev.actor_signature,
        forwardedFrom: !redacted && p.forwarded_from && typeof p.forwarded_from === 'object'
          ? (p.forwarded_from as ForwardedFrom)
          : null,
        webhook,
        isBot: !webhook && botHandles.has(ev.actor),
      };
      byId.set(msg.id, msg);
      msgs.push(msg);
    } else if (ev.type === 'message.edited') {
      const target = byId.get(p.target_event_id);
      if (!target) continue;
      if (p.redacted === true) {
        target.redacted = true;
        target.content = '';
        target.attachments = [];
        target.forwardedFrom = null;
        target.webhook = null;
      } else if (!target.redacted) {
        target.content = String(p.content ?? target.content);
        target.edited = true;
      }
    } else if (ev.type === 'message.deleted') {
      const target = byId.get(p.target_event_id);
      if (target) {
        target.redacted = true;
        target.content = '';
        target.attachments = [];
        target.forwardedFrom = null;
        target.webhook = null;
      }
    } else if (ev.type === 'reaction.added' || ev.type === 'reaction.removed') {
      const target = byId.get(p.target_event_id);
      if (!target) continue;
      const emoji = String(p.emoji);
      const set = new Set(target.reactions[emoji] ?? []);
      if (ev.type === 'reaction.added') set.add(ev.actor);
      else set.delete(ev.actor);
      const arr = Array.from(set);
      if (arr.length) target.reactions[emoji] = arr;
      else delete target.reactions[emoji];
    } else if (ev.type === 'x-linoa-pins.pinned' || ev.type === 'x-linoa-pins.unpinned') {
      const target = byId.get(p.target_event_id);
      if (target) target.pinned = ev.type === 'x-linoa-pins.pinned';
    }
  }
  return msgs;
}

function formatTime(iso: string): string {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return '';
  return d.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' });
}

const MENTION_TOKEN_RE = /@[A-Za-z0-9_.-]+(?:@[A-Za-z0-9.-]+)?/g;

function detectMentions(content: string, members: Member[]): string[] {
  const tokens = content.match(MENTION_TOKEN_RE) ?? [];
  if (tokens.length === 0) return [];
  const found = new Set<string>();
  for (const token of tokens) {
    const raw = token.slice(1).toLowerCase();
    for (const m of members) {
      const handle = m.user.handle;
      const local = handle.split('@')[0].toLowerCase();
      if (raw === handle.toLowerCase() || raw === local) {
        found.add(handle);
        break;
      }
    }
  }
  return Array.from(found).slice(0, 25);
}

function escapeRegExp(value: string): string {
  return value.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
}

const CUSTOM_EMOJI_TOKEN_RE = /(:[a-z0-9_]{2,32}:)/g;
const SOLE_SHORTCODE_RE = /^:([a-z0-9_]{2,32}):$/;
const URL_TOKEN_RE = /(https?:\/\/[^\s<>"']+)/gi;

function renderTextWithLinks(text: string, keyPrefix = 'link') {
  if (!text || !/https?:\/\//i.test(text)) return text;
  const parts = text.split(URL_TOKEN_RE);
  if (parts.length === 1) return text;
  return parts.map((part, i) => {
    if (!/^https?:\/\//i.test(part)) return part;
    let trailing = '';
    const url = part.replace(/[.,!?;:)\]}'"]+$/, (match) => {
      trailing = match;
      return '';
    });
    if (!url) return part;
    return (
      <Fragment key={`${keyPrefix}-${i}`}>
        <a className="msg-link" href={url} target="_blank" rel="noopener noreferrer">
          {url}
        </a>
        {trailing}
      </Fragment>
    );
  });
}

function renderMessageContent(
  content: string,
  members: Member[],
  meHandle: string,
  roles: Role[] = [],
  assetCtx?: AssetRenderContext | null,
) {
  if (!content) return null;
  if (assetCtx) {
    const sole = content.trim().match(SOLE_SHORTCODE_RE);
    if (sole) {
      const asset = resolveAssetByName(assetCtx, sole[1]);
      if (asset && asset.kind === 'sticker') {
        return (
          <AssetImage
            api={assetCtx.api}
            communityId={assetCtx.communityId}
            asset={asset}
            variant="message-sticker"
          />
        );
      }
    }
  }
  const renderTextWithAssets = (text: string, keyPrefix: string) => {
    if (!assetCtx || !text.includes(':')) return renderTextWithLinks(text, keyPrefix);
    const segments = text.split(CUSTOM_EMOJI_TOKEN_RE);
    if (segments.length === 1) return renderTextWithLinks(text, keyPrefix);
    return segments.map((seg, i) => {
      if (seg.length < 4 || !seg.startsWith(':') || !seg.endsWith(':')) {
        return renderTextWithLinks(seg, `${keyPrefix}-${i}`);
      }
      const asset = resolveAssetByName(assetCtx, seg.slice(1, -1));
      if (!asset) return renderTextWithLinks(seg, `${keyPrefix}-${i}`);
      return (
        <AssetImage
          key={`${keyPrefix}-${i}`}
          api={assetCtx.api}
          communityId={assetCtx.communityId}
          asset={asset}
        />
      );
    });
  };
  const tokenMap = new Map<string, { kind: 'user' | 'role' | 'everyone'; me?: boolean; color?: string | null }>();
  const tokens: string[] = [];
  const addToken = (token: string, info: { kind: 'user' | 'role' | 'everyone'; me?: boolean; color?: string | null }) => {
    const key = token.toLowerCase();
    if (!tokenMap.has(key)) {
      tokenMap.set(key, info);
      tokens.push(token);
    }
  };
  const myHandle = meHandle.toLowerCase();
  const myLocal = myHandle.split('@')[0];
  for (const m of members) {
    const local = m.user.handle.split('@')[0];
    const isMe = m.user.handle.toLowerCase() === myHandle || local.toLowerCase() === myLocal;
    addToken(`@${local}`, { kind: 'user', me: isMe });
    addToken(`@${m.user.handle}`, { kind: 'user', me: isMe });
  }
  for (const role of roles) {
    if (!role?.name) continue;
    addToken(`@${role.name}`, { kind: 'role', color: role.color });
  }
  addToken('@everyone', { kind: 'everyone' });
  addToken('@here', { kind: 'everyone' });
  tokens.sort((a, b) => b.length - a.length);
  const re = new RegExp('(' + tokens.map(escapeRegExp).join('|') + ')', 'gi');
  const parts = content.split(re);
  return parts.map((part, idx) => {
    if (!part.startsWith('@')) return renderTextWithAssets(part, String(idx));
    const info = tokenMap.get(part.toLowerCase());
    if (!info) return renderTextWithAssets(part, String(idx));
    const cls = ['mention'];
    if (info.kind === 'everyone') cls.push('mention-everyone');
    if (info.kind === 'role') cls.push('mention-role');
    if (info.me) cls.push('mention-me');
    const style = info.kind === 'role' && info.color ? { color: info.color } : undefined;
    return (
      <span key={idx} className={cls.join(' ')} style={style}>
        {part}
      </span>
    );
  });
}

function presenceLabel(presence: string | undefined, tr: (key: string) => string): string {
  switch (presence) {
    case 'online':
      return tr('Online');
    case 'idle':
      return tr('Idle');
    case 'dnd':
      return tr('Do not disturb');
    case 'invisible':
      return tr('Invisible');
    default:
      return tr('Offline');
  }
}

function initials(name: string): string {
  const parts = name.trim().split(/\s+/).filter(Boolean);
  if (parts.length === 0) return '?';
  if (parts.length === 1) return parts[0].slice(0, 2).toUpperCase();
  return (parts[0][0] + parts[1][0]).toUpperCase();
}

// ---------------- Auth screen ----------------

function AuthScreen({
  onAuthed,
  accounts,
  onSwitchAccount,
  onRemoveAccount,
}: {
  onAuthed: (serverUrl: string, t: TokenResponse) => void;
  accounts: StoredSession[];
  onSwitchAccount: (session: StoredSession) => void;
  onRemoveAccount: (session: StoredSession) => void;
}) {
  const { t: tr } = useI18n();
  const [serverUrl, setServerUrl] = useState(() => {
    try {
      if (typeof window !== 'undefined' && window.location.pathname === '/oauth/authorize') {
        return window.location.origin;
      }
      const last = localStorage.getItem('linoa.lastServerUrl');
      if (last) return last;
    } catch {
      // ignore storage errors
    }
    if (typeof window !== 'undefined' && window.location.protocol === 'https:') {
      return window.location.origin;
    }
    return 'http://localhost:8081';
  });
  const initialInvite = (() => {
    try {
      return new URLSearchParams(window.location.search).get('invite') || '';
    } catch {
      return '';
    }
  })();
  const [mode, setMode] = useState<'login' | 'register'>(initialInvite ? 'register' : 'login');
  const [inviteCode, setInviteCode] = useState(initialInvite);
  const [regMode, setRegMode] = useState<'open' | 'invite' | 'closed'>('open');
  const [powRequired, setPowRequired] = useState(false);
  const [powDifficulty, setPowDifficulty] = useState(18);
  const [emailVerificationRequired, setEmailVerificationRequired] = useState(false);
  const [handle, setHandle] = useState('');
  const [password, setPassword] = useState('');
  const [displayName, setDisplayName] = useState('');
  const [email, setEmail] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [mfaToken, setMfaToken] = useState<string | null>(null);
  const [mfaCode, setMfaCode] = useState('');
  const [verifyPending, setVerifyPending] = useState<{ handle: string; email: string } | null>(null);
  const [verifyCode, setVerifyCode] = useState('');
  const [verifyNotice, setVerifyNotice] = useState<string | null>(null);
  const [resendBusy, setResendBusy] = useState(false);
  const hasInviteLink = typeof window !== 'undefined' && /^\/invite\/[^/]+/.test(window.location.pathname);

  useEffect(() => {
    const url = serverUrl.trim().replace(/\/+$/, '');
    if (!url) return;
    let cancelled = false;
    const timer = window.setTimeout(async () => {
      try {
        const res = await fetch(url + '/.well-known/linoa');
        if (!res.ok) return;
        const data = await res.json();
        const m = data?.registration?.mode;
        if (!cancelled && (m === 'open' || m === 'invite' || m === 'closed')) setRegMode(m);
        if (!cancelled && data?.registration) {
          setPowRequired(data.registration.proof_of_work_required === true);
          setEmailVerificationRequired(data.registration.email_verification_required === true);
          if (typeof data.registration.proof_of_work_difficulty === 'number') {
            setPowDifficulty(data.registration.proof_of_work_difficulty);
          }
        }
      } catch {
        // server may not be reachable yet
      }
    }, 200);
    return () => {
      cancelled = true;
      window.clearTimeout(timer);
    };
  }, [serverUrl]);

  async function submit(e: React.FormEvent) {
    e.preventDefault();
    setError(null);
    setBusy(true);
    try {
      try {
        localStorage.setItem('linoa.lastServerUrl', serverUrl);
      } catch {
        // ignore storage errors
      }
      const api = new Api(serverUrl);
      if (mode === 'login') {
        const res = await api.login(handle, password, 'Linoa Web');
        if ('mfa_required' in res) {
          setMfaToken(res.mfa_token);
          setMfaCode('');
          return;
        }
        onAuthed(serverUrl, res);
      } else {
        let proof: { challenge_id: string; nonce: string } | null = null;
        if (powRequired) {
          const challenge = await api.getPowChallenge();
          if (challenge.required) {
            const nonce = await solveProofOfWork(challenge.challenge, challenge.difficulty || powDifficulty);
            proof = { challenge_id: challenge.challenge_id, nonce };
          }
        }
        const t = await api.register(
          handle,
          password,
          displayName || handle,
          inviteCode,
          proof,
          emailVerificationRequired ? email : undefined,
        );
        if ('verification_required' in t) {
          setVerifyPending({ handle: t.handle, email: t.email });
          setVerifyCode('');
          setVerifyNotice(null);
          setError(null);
          return;
        }
        if (window.location.search.includes('invite=')) {
          window.history.replaceState({}, '', '/');
        }
        onAuthed(serverUrl, t);
      }
    } catch (err) {
      if (err instanceof ApiError && err.code === 'email_not_verified') {
        setVerifyPending({ handle: handle.trim(), email: '' });
        setVerifyCode('');
        setVerifyNotice(null);
        setError(null);
        return;
      }
      if (err instanceof ApiError && err.code === 'invite_required') {
        setError(tr('An invite code is required to register on this server.'));
      } else if (err instanceof ApiError && err.code === 'invite_invalid') {
        setError(tr('The invite code is invalid, expired, or already used.'));
      } else if (err instanceof ApiError && err.code === 'registration_disabled') {
        setError(tr('Registration is closed on this server.'));
      } else if (err instanceof ApiError && (err.code === 'pow_required' || err.code === 'pow_invalid')) {
        setError(tr('Proof-of-work verification failed. Please try again.'));
      } else if (err instanceof ApiError && err.code === 'invalid_email') {
        setError(tr('A valid email address is required.'));
      } else if (err instanceof ApiError && err.code === 'email_unavailable') {
        setError(tr('Email verification is not configured on this server.'));
      } else if (err instanceof ApiError && err.code === 'email_send_failed') {
        setError(tr('Failed to send verification email.'));
      } else {
        setError(err instanceof ApiError ? `${err.message}` : tr('Something went wrong'));
      }
    } finally {
      setBusy(false);
    }
  }

  async function submitEmailVerification(e: React.FormEvent) {
    e.preventDefault();
    if (!verifyPending || !verifyCode.trim()) return;
    setError(null);
    setVerifyNotice(null);
    setBusy(true);
    try {
      try {
        localStorage.setItem('linoa.lastServerUrl', serverUrl);
      } catch {
        // ignore storage errors
      }
      const api = new Api(serverUrl);
      const t = await api.verifyEmail(verifyPending.handle, verifyCode.trim());
      if (window.location.search.includes('invite=')) {
        window.history.replaceState({}, '', '/');
      }
      onAuthed(serverUrl, t);
    } catch (err) {
      if (err instanceof ApiError && err.code === 'invalid_code') {
        setError(tr('The verification code is invalid or has expired.'));
      } else {
        setError(err instanceof ApiError ? `${err.message}` : tr('Verification failed'));
      }
    } finally {
      setBusy(false);
    }
  }

  async function resendEmail() {
    if (!verifyPending || resendBusy) return;
    setResendBusy(true);
    setError(null);
    setVerifyNotice(null);
    try {
      const api = new Api(serverUrl);
      await api.resendVerifyEmail(verifyPending.handle);
      setVerifyNotice(tr('Code resent'));
    } catch (err) {
      setError(err instanceof ApiError ? `${err.message}` : tr('Failed to resend code'));
    } finally {
      setResendBusy(false);
    }
  }

  async function verifyMfa(e: React.FormEvent) {
    e.preventDefault();
    if (!mfaToken || !mfaCode.trim()) return;
    setError(null);
    setBusy(true);
    try {
      try {
        localStorage.setItem('linoa.lastServerUrl', serverUrl);
      } catch {
        // ignore storage errors
      }
      const api = new Api(serverUrl);
      const t = await api.verifyMFA(mfaToken, mfaCode.trim());
      onAuthed(serverUrl, t);
    } catch (err) {
      setError(err instanceof ApiError ? `${err.message}` : tr('Verification failed'));
    } finally {
      setBusy(false);
    }
  }

  if (verifyPending) {
    return (
      <div className="auth-page">
        <div className="auth-lang"><LangSwitch /></div>
        <form className="auth-card" onSubmit={submitEmailVerification}>
          <div className="auth-logo">L.</div>
          <h1>{tr('Verify your email')}</h1>
          <p className="auth-tagline">
            {verifyPending.email
              ? tr('We sent a 6-digit code to {email}. Enter it below to finish creating your account.', {
                  email: verifyPending.email,
                })
              : tr('Enter the verification code sent to your email.')}
          </p>
          <label>
            {tr('Verification code')}
            <input
              value={verifyCode}
              onChange={(e) => setVerifyCode(e.target.value)}
              placeholder="123456"
              inputMode="numeric"
              autoComplete="one-time-code"
              autoFocus
            />
          </label>
          {error && <div className="auth-error">{error}</div>}
          {verifyNotice && <p className="auth-hint">{verifyNotice}</p>}
          <button className="primary" type="submit" disabled={busy || !verifyCode.trim()}>
            {busy ? tr('Verifying…') : tr('Verify email')}
          </button>
          <button className="secondary" type="button" disabled={resendBusy} onClick={() => void resendEmail()}>
            {resendBusy ? tr('Please wait…') : tr('Resend code')}
          </button>
          <button
            className="secondary"
            type="button"
            onClick={() => {
              setVerifyPending(null);
              setVerifyCode('');
              setVerifyNotice(null);
              setError(null);
            }}
          >
            {tr('Back')}
          </button>
        </form>
      </div>
    );
  }

  if (mfaToken) {
    return (
      <div className="auth-page">
        <div className="auth-lang"><LangSwitch /></div>
        <form className="auth-card" onSubmit={verifyMfa}>
          <div className="auth-logo">L.</div>
          <h1>{tr('Two-factor authentication')}</h1>
          <p className="auth-tagline">{tr('Enter the 6-digit code from your authenticator app, or a one-time recovery code.')}</p>
          <label>
            {tr('Code')}
            <input
              value={mfaCode}
              onChange={(e) => setMfaCode(e.target.value)}
              placeholder={tr('123456 or recovery code')}
              autoFocus
            />
          </label>
          {error && <div className="auth-error">{error}</div>}
          <button className="primary" type="submit" disabled={busy || !mfaCode.trim()}>
            {busy ? tr('Verifying…') : tr('Verify')}
          </button>
          <button
            className="secondary"
            type="button"
            onClick={() => {
              setMfaToken(null);
              setError(null);
            }}
          >
            {tr('Back')}
          </button>
        </form>
      </div>
    );
  }

  return (
    <div className="auth-page">
      <div className="auth-lang"><LangSwitch /></div>
      <form className="auth-card" onSubmit={submit}>
        <div className="auth-logo">L.</div>
        <h1>Linoa</h1>
        <p className="auth-tagline">{tr('Private communication, federated by design.')}</p>
        {accounts.length > 0 && (
          <div className="saved-accounts">
            <div className="saved-accounts-title">{tr('Saved accounts')}</div>
            {accounts.map((acc) => (
              <div className="saved-account-row" key={accountKey(acc)}>
                <div className="avatar tiny">{initials(acc.user.display_name || acc.user.handle)}</div>
                <div className="saved-account-meta">
                  <div className="saved-account-name">{acc.user.display_name || acc.user.handle}</div>
                  <div className="saved-account-handle">
                    {acc.user.handle} · {acc.serverUrl.replace(/^https?:\/\//, '')}
                  </div>
                </div>
                <button type="button" className="primary small" onClick={() => onSwitchAccount(acc)}>
                  {tr('Continue')}
                </button>
                <button
                  type="button"
                  className="secondary small"
                  title={tr('Remove account')}
                  onClick={() => {
                    if (window.confirm(tr('Remove saved account {handle}?', { handle: acc.user.handle }))) {
                      onRemoveAccount(acc);
                    }
                  }}
                >
                  ×
                </button>
              </div>
            ))}
            <div className="saved-accounts-note">{tr('Or log in to another account below.')}</div>
          </div>
        )}
        {hasInviteLink && <p className="auth-hint">{tr('You have an invite link. Log in or create an account to join the community.')}</p>}

        <label>
          {tr('Server URL')}
          <input value={serverUrl} onChange={(e) => setServerUrl(e.target.value)} placeholder="http://localhost:8081" />
        </label>

        <div className="auth-tabs">
          <button type="button" className={mode === 'login' ? 'active' : ''} onClick={() => setMode('login')}>
            {tr('Log in')}
          </button>
          <button type="button" className={mode === 'register' ? 'active' : ''} onClick={() => setMode('register')}>
            {tr('Register')}
          </button>
        </div>

        <label>
          {tr('Handle')}
          <input value={handle} onChange={(e) => setHandle(e.target.value)} placeholder="alice" autoFocus />
        </label>
        {mode === 'register' && (
          <>
            <label>
              {tr('Display name')}
              <input value={displayName} onChange={(e) => setDisplayName(e.target.value)} placeholder="Alice" />
            </label>
            {emailVerificationRequired && (
              <>
                <label>
                  {tr('Email address')}
                  <input
                    type="email"
                    value={email}
                    onChange={(e) => setEmail(e.target.value)}
                    placeholder="alice@example.com"
                    autoComplete="email"
                  />
                </label>
                <p className="auth-hint">{tr('We will send a 6-digit verification code to this address.')}</p>
              </>
            )}
            {(regMode === 'invite' || inviteCode) && (
              <label>
                {tr('Invite code')}
                <input
                  value={inviteCode}
                  onChange={(e) => setInviteCode(e.target.value)}
                  placeholder={tr('Server invite code')}
                />
              </label>
            )}
            {inviteCode ? (
              <p className="auth-hint">{tr('You have a server invite code. Create your account to join this server.')}</p>
            ) : regMode === 'invite' ? (
              <p className="auth-hint">{tr('An invite code from a server administrator is required to register.')}</p>
            ) : null}
            {regMode === 'closed' && (
              <p className="auth-hint">{tr('Registration is closed on this server (the first account is always allowed).')}</p>
            )}
            <p className="auth-hint">{tr('On a brand-new server, the first account becomes the server administrator and gets a setup screen.')}</p>
          </>
        )}
        <label>
          {tr('Password')}
          <input type="password" value={password} onChange={(e) => setPassword(e.target.value)} placeholder={tr('at least 6 characters')} minLength={6} />
        </label>

        {error && <div className="auth-error">{error}</div>}

        <button className="primary" type="submit" disabled={busy}>
          {busy
            ? mode === 'register' && powRequired
              ? tr('Solving proof-of-work…')
              : tr('Please wait…')
            : mode === 'login'
              ? tr('Log in')
              : tr('Create account')}
        </button>
      </form>
    </div>
  );
}

// ---------------- Message row ----------------

function MessageRow({
  msg,
  api,
  senderAvatar,
  meHandle,
  members,
  roles,
  assetCtx,
  replyTarget,
  canManageMessages,
  bookmarked,
  loadAttachmentBlob,
  onShowProfile,
  onEdit,
  onDelete,
  onReact,
  onDownload,
  onReply,
  onJumpTo,
  onPin,
  onThread,
  onBookmark,
  onForward,
  onReport,
  threadCount,
}: {
  msg: MessageView;
  api: Api;
  senderAvatar?: MediaRef | null;
  meHandle: string;
  members: Member[];
  roles: Role[];
  assetCtx: AssetRenderContext | null;
  replyTarget: MessageView | null;
  canManageMessages: boolean;
  bookmarked: boolean;
  loadAttachmentBlob: (id: string) => Promise<Blob>;
  onShowProfile?: (handle: string) => void;
  onEdit: (id: string, content: string) => Promise<void>;
  onDelete: (id: string) => Promise<void>;
  onReact: (id: string, emoji: string) => Promise<void>;
  onDownload: (id: string, filename: string) => void;
  onReply: (msg: MessageView) => void;
  onJumpTo: (id: string) => void;
  onPin: (id: string, pin: boolean) => Promise<void>;
  onThread: (msg: MessageView) => void;
  onBookmark: (id: string, bookmark: boolean) => Promise<void>;
  onForward: (msg: MessageView) => void;
  onReport: (msg: MessageView) => void;
  threadCount: number;
}) {
  const { t: tr } = useI18n();
  const [editing, setEditing] = useState(false);
  const [text, setText] = useState(msg.content);
  const [menuOpen, setMenuOpen] = useState(false);
  const [historyOpen, setHistoryOpen] = useState(false);
  const menuRef = useRef<HTMLDivElement | null>(null);
  const mine = msg.actor === meHandle;

  useEffect(() => {
    if (!menuOpen) return;
    const closeOnOutside = (ev: PointerEvent) => {
      if (menuRef.current && !menuRef.current.contains(ev.target as Node)) setMenuOpen(false);
    };
    const closeOnEscape = (ev: KeyboardEvent) => {
      if (ev.key === 'Escape') setMenuOpen(false);
    };
    document.addEventListener('pointerdown', closeOnOutside);
    document.addEventListener('keydown', closeOnEscape);
    return () => {
      document.removeEventListener('pointerdown', closeOnOutside);
      document.removeEventListener('keydown', closeOnEscape);
    };
  }, [menuOpen]);

  function renderActions(inMenu: boolean) {
    const close = () => {
      if (inMenu) setMenuOpen(false);
    };
    return (
      <>
        <button type="button" onClick={() => { close(); onReply(msg); }}>
          {tr('Reply')}
        </button>
        <button type="button" onClick={() => { close(); onThread(msg); }}>
          {threadCount > 0 ? `${tr('Thread')} (${threadCount})` : tr('Thread')}
        </button>
        <button type="button" onClick={() => { close(); onBookmark(msg.id, !bookmarked); }}>
          {bookmarked ? tr('Saved') : tr('Save')}
        </button>
        <button type="button" onClick={() => { close(); onForward(msg); }}>
          {tr('Forward')}
        </button>
        {msg.edited && (
          <button type="button" onClick={() => { close(); setHistoryOpen(true); }}>
            {tr('Edit history')}
          </button>
        )}
        {msg.actor !== meHandle && (
          <button type="button" onClick={() => { close(); onReport(msg); }}>
            {tr('Report')}
          </button>
        )}
        {canManageMessages && (
          <button type="button" onClick={() => { close(); onPin(msg.id, !msg.pinned); }}>
            {msg.pinned ? tr('Unpin') : tr('Pin')}
          </button>
        )}
        {mine && (
          <>
            <button
              type="button"
              onClick={() => {
                close();
                setText(msg.content);
                setEditing(true);
              }}
            >
              {tr('Edit')}
            </button>
            <button type="button" onClick={() => { close(); onDelete(msg.id); }}>
              {tr('Delete')}
            </button>
          </>
        )}
      </>
    );
  }

  async function saveEdit() {
    if (!text.trim()) return;
    await onEdit(msg.id, text);
    setEditing(false);
  }

  return (
    <>
    <div id={`msg-${msg.id}`} className={`msg-row ${msg.redacted ? 'msg-deleted' : ''}`}>
      {msg.webhook ? (
        <span className="avatar avatar-webhook" title={msg.webhook.name || tr('Webhook')}>
          <UiIcon name="webhook" size={15} />
        </span>
      ) : (
        <button
          type="button"
          className="avatar-btn"
          title={tr('View profile')}
          onClick={() => onShowProfile?.(msg.actor)}
        >
          <UserAvatar api={api} handle={msg.actor} displayName={msg.displayName} avatar={senderAvatar} />
        </button>
      )}
      <div className="msg-body">
        {msg.replyTo && (
          <button
            type="button"
            className="reply-preview"
            title={tr('Jump to replied message')}
            onClick={() => msg.replyTo && onJumpTo(msg.replyTo)}
          >
            <span className="reply-bar" />
            <span className="reply-preview-body">
              <span className="reply-preview-author">{replyTarget ? replyTarget.displayName : tr('Original message')}</span>
              <span className="reply-preview-text">
                {replyTarget
                  ? replyTarget.redacted
                    ? tr('(deleted message)')
                    : replyTarget.content || (replyTarget.attachments.length > 0 ? tr('Attachment') : '')
                  : tr('Original message unavailable')}
              </span>
            </span>
          </button>
        )}
        {msg.forwardedFrom && !msg.redacted && (
          <div className="msg-forwarded">
            <UiIcon name="forward" size={12} />
            <span>{tr('Forwarded from {name}', { name: msg.forwardedFrom.display_name })}</span>
            {msg.forwardedFrom.channel_name && <span className="msg-forwarded-origin">#{msg.forwardedFrom.channel_name}</span>}
            {msg.forwardedFrom.community_name && <span className="msg-forwarded-origin">{msg.forwardedFrom.community_name}</span>}
          </div>
        )}
        <div className="msg-head">
          {msg.webhook ? (
            <>
              <span className="msg-author">{msg.displayName}</span>
              <span className="badge webhook-badge">{tr('Webhook')}</span>
            </>
          ) : (
            <button
              type="button"
              className="msg-author-btn"
              title={tr('View profile')}
              onClick={() => onShowProfile?.(msg.actor)}
            >
              {msg.displayName}
            </button>
          )}
          {msg.isBot && <span className="badge bot-badge">{tr('BOT')}</span>}
          <span className="msg-time">{formatTime(msg.createdAt)}</span>
          {msg.edited && <span className="msg-edited">{tr('(edited)')}</span>}
          {msg.actorSigned && (
            <span className="msg-signed-icon" title={tr("Signed with the author's identity key")}>
              <UiIcon name="shield" size={11} />
            </span>
          )}
          {bookmarked && (
            <span className="msg-saved-icon" title={tr('Saved message')}>
              <UiIcon name="bookmark" size={11} />
            </span>
          )}
          {msg.pinned && (
            <span className="msg-pinned-badge" title={tr('Pinned message')}>
              <UiIcon name="pin" size={11} /> {tr('Pinned')}
            </span>
          )}
          {!msg.redacted && !editing && (
            <>
              <span className="msg-actions">{renderActions(false)}</span>
              <span className="msg-menu-wrap" ref={menuRef as React.RefObject<HTMLSpanElement>}>
                <button
                  type="button"
                  className="msg-more-btn"
                  title={tr('Message actions')}
                  aria-label={tr('Message actions')}
                  aria-expanded={menuOpen}
                  onClick={() => setMenuOpen((open) => !open)}
                >
                  ⋯
                </button>
                {menuOpen && (
                  <div className="msg-menu" role="menu">
                    {renderActions(true)}
                  </div>
                )}
              </span>
            </>
          )}
        </div>
        {editing ? (
          <div className="msg-edit">
            <input
              value={text}
              onChange={(e) => setText(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === 'Enter') saveEdit();
                if (e.key === 'Escape') setEditing(false);
              }}
              autoFocus
            />
            <button onClick={saveEdit}>{tr('Save')}</button>
            <button onClick={() => setEditing(false)}>{tr('Cancel')}</button>
          </div>
        ) : (
          <div className="msg-content">
            {msg.redacted ? <em>{tr('(deleted message)')}</em> : renderMessageContent(msg.content, members, meHandle, roles, assetCtx)}
          </div>
        )}
        {!msg.redacted && msg.attachments.length > 0 && (
          <div className="msg-attachments">
            {msg.attachments.map((att) => (
              <AttachmentPreview
                key={att.attachment_id}
                filename={att.filename}
                contentType={att.content_type}
                loadBlob={() => loadAttachmentBlob(att.attachment_id)}
              />
            ))}
          </div>
        )}
        {!msg.redacted && (
          <div className="msg-reactions">
            {Object.entries(msg.reactions).map(([emoji, actors]) => (
              <button
                key={emoji}
                className={`reaction-chip ${actors.includes(meHandle) ? 'mine' : ''}`}
                title={actors.join(', ')}
                onClick={() => onReact(msg.id, emoji)}
              >
                {emoji} {actors.length}
              </button>
            ))}
            {QUICK_EMOJI.map((emoji) => (
              <button key={emoji} className="reaction-add" title={tr('React {emoji}', { emoji })} onClick={() => onReact(msg.id, emoji)}>
                {emoji}
              </button>
            ))}
          </div>
        )}
      </div>
    </div>
    {historyOpen && (
      <EditHistoryModal
        api={api}
        messageId={msg.id}
        authorName={msg.displayName}
        renderContent={(content) => renderMessageContent(content, members, meHandle, roles, assetCtx)}
        onClose={() => setHistoryOpen(false)}
      />
    )}
    </>
  );
}

// ---------------- Main app ----------------

type VoicePeerState = {
  handle: string;
  video: boolean;
  stream: MediaStream | null;
};

type MediaDeviceOptions = {
  mics: { id: string; label: string }[];
  cams: { id: string; label: string }[];
  speakers: { id: string; label: string }[];
};

function storedVoiceDevice(key: string): string {
  try {
    return localStorage.getItem(key) || '';
  } catch {
    return '';
  }
}

function persistVoiceDevice(key: string, value: string) {
  try {
    localStorage.setItem(key, value);
  } catch {
    // ignore storage errors
  }
}

function StreamView({
  stream,
  muted,
  sinkId,
  volume = 1,
}: {
  stream: MediaStream | null;
  muted?: boolean;
  sinkId?: string;
  volume?: number;
}) {
  const ref = useRef<HTMLVideoElement | null>(null);
  const trackKey = stream ? stream.getTracks().map((t) => t.id).join(',') : '';
  useEffect(() => {
    if (ref.current) {
      ref.current.srcObject = stream;
      ref.current.volume = Math.max(0, Math.min(1, volume));
    }
  }, [stream, trackKey, volume]);
  useEffect(() => {
    const el = ref.current as (HTMLVideoElement & { setSinkId?: (id: string) => Promise<void> }) | null;
    if (!el || !sinkId || typeof el.setSinkId !== 'function') return;
    el.setSinkId(sinkId).catch(() => {});
  }, [sinkId, stream, trackKey]);
  return <video className="voice-video" ref={ref} autoPlay playsInline muted={muted} />;
}

// One shared Web Audio context per tab for lightweight voice-activity detection.
let sharedVoiceAudioContext: AudioContext | null = null;

function getVoiceAudioContext(): AudioContext | null {
  if (typeof window === 'undefined') return null;
  const Ctor =
    window.AudioContext ||
    (window as typeof window & { webkitAudioContext?: typeof AudioContext }).webkitAudioContext;
  if (!Ctor) return null;
  if (!sharedVoiceAudioContext || sharedVoiceAudioContext.state === 'closed') {
    try {
      sharedVoiceAudioContext = new Ctor();
    } catch {
      return null;
    }
  }
  if (sharedVoiceAudioContext.state === 'suspended') {
    sharedVoiceAudioContext.resume().catch(() => {});
  }
  return sharedVoiceAudioContext;
}

// Detects whether a media stream currently carries speech-level audio.
function useSpeaking(stream: MediaStream | null, enabled: boolean): boolean {
  const [speaking, setSpeaking] = useState(false);
  const audioKey = stream ? stream.getAudioTracks().map((track) => track.id).join(',') : '';
  useEffect(() => {
    if (!stream || !enabled || audioKey === '') {
      setSpeaking(false);
      return;
    }
    const ctx = getVoiceAudioContext();
    if (!ctx) {
      setSpeaking(false);
      return;
    }
    let source: MediaStreamAudioSourceNode;
    try {
      source = ctx.createMediaStreamSource(stream);
    } catch {
      setSpeaking(false);
      return;
    }
    const analyser = ctx.createAnalyser();
    analyser.fftSize = 512;
    analyser.smoothingTimeConstant = 0.5;
    const silence = ctx.createGain();
    silence.gain.value = 0;
    source.connect(analyser);
    analyser.connect(silence);
    silence.connect(ctx.destination);

    const samples = new Uint8Array(analyser.fftSize);
    let raf = 0;
    let lastLoud = 0;
    let active = false;
    const tick = () => {
      analyser.getByteTimeDomainData(samples);
      let sum = 0;
      for (let i = 0; i < samples.length; i++) {
        const v = (samples[i] - 128) / 128;
        sum += v * v;
      }
      const rms = Math.sqrt(sum / samples.length);
      const now = performance.now();
      if (rms > 0.05) lastLoud = now;
      const next = now - lastLoud < 320;
      if (next !== active) {
        active = next;
        setSpeaking(next);
      }
      raf = requestAnimationFrame(tick);
    };
    raf = requestAnimationFrame(tick);
    return () => {
      cancelAnimationFrame(raf);
      try {
        source.disconnect();
        analyser.disconnect();
        silence.disconnect();
      } catch {
        // ignore disconnect errors
      }
      setSpeaking(false);
    };
  }, [stream, enabled, audioKey]);
  return speaking;
}

function streamHasVideo(stream: MediaStream | null): boolean {
  return !!stream && stream.getVideoTracks().some((track) => track.readyState !== 'ended');
}

function VoicePeerTile({
  peer,
  deafened,
  sinkId,
  volume,
  muted,
  onExpand,
  expandTitle,
}: {
  peer: VoicePeerState;
  deafened: boolean;
  sinkId?: string;
  volume: number;
  muted?: boolean;
  onExpand?: () => void;
  expandTitle?: string;
}) {
  const speaking = useSpeaking(peer.stream, true);
  const hasVideo = streamHasVideo(peer.stream);
  const expand = () => {
    if (hasVideo) onExpand?.();
  };
  return (
    <div
      className={`voice-tile ${speaking ? 'speaking' : ''} ${hasVideo ? 'has-video clickable' : ''}`}
      onClick={hasVideo ? expand : undefined}
      role={hasVideo ? 'button' : undefined}
      tabIndex={hasVideo ? 0 : undefined}
      title={hasVideo ? expandTitle : undefined}
      onKeyDown={
        hasVideo
          ? (e) => {
              if (e.key === 'Enter' || e.key === ' ') {
                e.preventDefault();
                expand();
              }
            }
          : undefined
      }
    >
      {peer.stream ? (
        <StreamView stream={peer.stream} muted={deafened || muted} sinkId={sinkId} volume={volume} />
      ) : (
        <div className="voice-avatar">{initials(peer.handle.split('@')[0])}</div>
      )}
      <span className="voice-label">{peer.handle.split('@')[0]}</span>
      {hasVideo && (
        <span className="voice-expand" aria-hidden="true">
          <UiIcon name="maximize" size={14} />
        </span>
      )}
    </div>
  );
}

function VoicePanel({
  channelName,
  localName,
  localStream,
  screenStream,
  muted,
  deafened,
  peers,
  devices,
  selectedMic,
  selectedCam,
  selectedSpeaker,
  supportsSpeakerSelection,
  pushToTalk,
  pttActive,
  noiseMode,
  peerVolumes,
  onToggleMute,
  onToggleDeafen,
  onToggleScreenShare,
  onTogglePushToTalk,
  onPttDown,
  onPttUp,
  onChangeNoiseMode,
  onPeerVolume,
  onChangeMic,
  onChangeCam,
  onChangeSpeaker,
  onLeave,
}: {
  channelName: string;
  localName: string;
  localStream: MediaStream | null;
  screenStream: MediaStream | null;
  muted: boolean;
  deafened: boolean;
  peers: Record<string, VoicePeerState>;
  devices: MediaDeviceOptions;
  selectedMic: string;
  selectedCam: string;
  selectedSpeaker: string;
  supportsSpeakerSelection: boolean;
  pushToTalk: boolean;
  pttActive: boolean;
  noiseMode: NoiseMode;
  peerVolumes: Record<string, number>;
  onToggleMute: () => void;
  onToggleDeafen: () => void;
  onToggleScreenShare: () => void;
  onTogglePushToTalk: () => void;
  onPttDown: () => void;
  onPttUp: () => void;
  onChangeNoiseMode: (mode: NoiseMode) => void;
  onPeerVolume: (handle: string, volume: number) => void;
  onChangeMic: (deviceId: string) => void;
  onChangeCam: (deviceId: string) => void;
  onChangeSpeaker: (deviceId: string) => void;
  onLeave: () => void;
}) {
  const { t: tr } = useI18n();
  const [stageFullscreen, setStageFullscreen] = useState(false);
  const [expandedKey, setExpandedKey] = useState<string | null>(null);
  const peerList = Object.values(peers).sort((a, b) => a.handle.localeCompare(b.handle));
  const effectiveMuted = muted || (pushToTalk && !pttActive);
  const localSpeaking = useSpeaking(localStream, !effectiveMuted);
  const sharing = !!screenStream;
  const localDisplayStream = screenStream ?? localStream;
  const localHasVideo = streamHasVideo(localDisplayStream);
  const expandedPeer = expandedKey && expandedKey !== '__local__' ? peerList.find((p) => p.handle === expandedKey) : undefined;
  const expandedStream = expandedKey === '__local__' ? localDisplayStream : expandedPeer?.stream ?? null;
  const expandedHasVideo = streamHasVideo(expandedStream);
  const expandedLabel = expandedKey === '__local__' ? tr('You') : expandedPeer?.handle.split('@')[0] ?? '';

  useEffect(() => {
    if (expandedKey && !expandedHasVideo) setExpandedKey(null);
  }, [expandedKey, expandedHasVideo]);

  useEffect(() => {
    if (!stageFullscreen && !expandedKey) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== 'Escape') return;
      if (expandedKey) setExpandedKey(null);
      else setStageFullscreen(false);
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [stageFullscreen, expandedKey]);

  const localLabel = `${tr('You')}${sharing ? ` ${tr('· sharing screen')}` : ''}${effectiveMuted ? ` ${tr('· muted')}` : ''}`;
  const localTile = localHasVideo ? (
    <div
      className={`voice-tile local has-video clickable ${localSpeaking ? 'speaking' : ''}`}
      onClick={() => setExpandedKey('__local__')}
      role="button"
      tabIndex={0}
      title={tr('Click to view full screen')}
      onKeyDown={(e) => {
        if (e.key === 'Enter' || e.key === ' ') {
          e.preventDefault();
          setExpandedKey('__local__');
        }
      }}
    >
      <StreamView stream={localDisplayStream} muted />
      <span className="voice-label">{localLabel}</span>
      <span className="voice-expand" aria-hidden="true">
        <UiIcon name="maximize" size={14} />
      </span>
    </div>
  ) : (
    <div className={`voice-tile local ${localSpeaking ? 'speaking' : ''}`}>
      <div className="voice-avatar">{initials(localName)}</div>
      <span className="voice-label">{localLabel}</span>
    </div>
  );
  const videoTiles = localHasVideo ? [localTile] : [];
  const audioTiles = localHasVideo ? [] : [localTile];
  for (const p of peerList) {
    const tile = (
      <VoicePeerTile
        key={p.handle}
        peer={p}
        deafened={deafened}
        sinkId={selectedSpeaker || undefined}
        volume={peerVolumes[p.handle] ?? 1}
        muted={expandedKey === p.handle}
        onExpand={() => setExpandedKey(p.handle)}
        expandTitle={tr('Click to view full screen')}
      />
    );
    if (streamHasVideo(p.stream)) videoTiles.push(tile);
    else audioTiles.push(tile);
  }

  return (
    <>
      <div className={`voice-panel ${stageFullscreen ? 'stage-fullscreen' : ''}`}>
        <div className="voice-panel-head">
          <span className="voice-title">
            <UiIcon name="voice" size={15} />
            {tr('Voice — #{name}', { name: channelName })}
          </span>
          <div className="voice-head-actions">
            <button
              type="button"
              className="secondary small"
              onClick={() => setStageFullscreen((v) => !v)}
              title={stageFullscreen ? tr('Exit full screen') : tr('Full screen')}
            >
              <UiIcon name={stageFullscreen ? 'minimize' : 'maximize'} size={13} />{' '}
              <span className="voice-join-label">{stageFullscreen ? tr('Exit full screen') : tr('Full screen')}</span>
            </button>
            <button type="button" className="danger small" onClick={onLeave}>
              {tr('Leave')}
            </button>
          </div>
        </div>
        <div className={`voice-tiles ${videoTiles.length > 0 ? 'with-video' : 'audio-only'}`}>
          {videoTiles.length > 0 && <div className="voice-video-grid">{videoTiles}</div>}
          {audioTiles.length > 0 && (
            <div className={videoTiles.length > 0 ? 'voice-audio-strip' : 'voice-audio-grid'}>{audioTiles}</div>
          )}
        </div>
      <details className="voice-devices">
        <summary>{tr('Audio & video devices')}</summary>
        <div className="voice-device-grid">
          <label>
            {tr('Microphone')}
            <select value={selectedMic} onChange={(e) => onChangeMic(e.target.value)}>
              <option value="">{tr('System default')}</option>
              {devices.mics.map((d, idx) => (
                <option key={d.id || idx} value={d.id}>
                  {d.label || `${tr('Microphone')} ${idx + 1}`}
                </option>
              ))}
            </select>
          </label>
          <label>
            {tr('Camera')}
            <select value={selectedCam} onChange={(e) => onChangeCam(e.target.value)}>
              <option value="">{tr('System default')}</option>
              {devices.cams.map((d, idx) => (
                <option key={d.id || idx} value={d.id}>
                  {d.label || `${tr('Camera')} ${idx + 1}`}
                </option>
              ))}
            </select>
          </label>
          {supportsSpeakerSelection && (
            <label>
              {tr('Speaker')}
              <select value={selectedSpeaker} onChange={(e) => onChangeSpeaker(e.target.value)}>
                <option value="">{tr('System default')}</option>
                {devices.speakers.map((d, idx) => (
                  <option key={d.id || idx} value={d.id}>
                    {d.label || `${tr('Speaker')} ${idx + 1}`}
                  </option>
                ))}
              </select>
            </label>
          )}
          <label>
            {tr('Noise filter')}
            <select
              value={noiseMode}
              onChange={(e) => onChangeNoiseMode(e.target.value as NoiseMode)}
              aria-label={tr('Noise filter')}
            >
              <option value="off">{tr('Off')}</option>
              <option value="standard">{tr('Standard')}</option>
              <option value="strong">{tr('Strong (RNNoise)')}</option>
            </select>
          </label>
        </div>
      </details>
      {peerList.length > 0 && (
        <details className="voice-devices">
          <summary>{tr('Per-participant volume')}</summary>
          <div className="voice-volume-list">
            {peerList.map((p) => (
              <label key={p.handle} className="voice-volume-row">
                <span>{p.handle.split('@')[0]}</span>
                <input
                  type="range"
                  min={0}
                  max={1}
                  step={0.05}
                  value={peerVolumes[p.handle] ?? 1}
                  onChange={(e) => onPeerVolume(p.handle, Number(e.target.value))}
                />
                <span>{Math.round((peerVolumes[p.handle] ?? 1) * 100)}%</span>
              </label>
            ))}
          </div>
        </details>
      )}
      <div className="voice-panel-actions">
        <div className="inline-actions">
          <button className="secondary small" onClick={onToggleMute}>
            {muted ? tr('Unmute') : tr('Mute')}
          </button>
          <button className="secondary small" onClick={onToggleDeafen}>
            {deafened ? tr('Undeafen') : tr('Deafen')}
          </button>
          <button className="secondary small" onClick={onTogglePushToTalk}>
            {pushToTalk ? tr('PTT: ON') : tr('PTT: OFF')}
          </button>
          {pushToTalk && (
            <button
              type="button"
              className={`secondary small ptt-btn ${pttActive ? 'active' : ''}`}
              onPointerDown={(e) => {
                e.preventDefault();
                (e.currentTarget as HTMLButtonElement).setPointerCapture?.(e.pointerId);
                onPttDown();
              }}
              onPointerUp={onPttUp}
              onPointerCancel={onPttUp}
              onPointerLeave={onPttUp}
            >
              {pttActive ? tr('Talking…') : tr('Hold to talk')}
            </button>
          )}
          <button type="button" className="secondary small" onClick={onToggleScreenShare}>
            <UiIcon name="monitor" size={13} /> {sharing ? tr('Stop sharing') : tr('Share screen')}
          </button>
        </div>
        <span className="voice-count">{tr('{count} in call', { count: peerList.length + (localStream ? 1 : 0) })}</span>
      </div>
      </div>
      {expandedKey && expandedHasVideo && expandedStream && (
        <div
          className="voice-fullscreen"
          role="dialog"
          aria-modal="true"
          aria-label={tr('Full screen video')}
          onClick={() => setExpandedKey(null)}
        >
          <StreamView
            stream={expandedStream}
            muted={expandedKey === '__local__' ? true : deafened}
            sinkId={expandedKey === '__local__' ? undefined : selectedSpeaker || undefined}
            volume={expandedKey === '__local__' ? 1 : peerVolumes[expandedKey] ?? 1}
          />
          <div className="voice-fullscreen-bar">
            <span>{expandedLabel}</span>
            <button
              type="button"
              className="secondary small"
              onClick={(e) => {
                e.stopPropagation();
                setExpandedKey(null);
              }}
            >
              <UiIcon name="minimize" size={14} /> {tr('Exit full screen')}
            </button>
          </div>
        </div>
      )}
    </>
  );
}

function MainApp({
  session,
  accounts,
  onSessionUpdate,
  onLogout,
  onSwitchAccount,
  onAddAccount,
  onRemoveAccount,
}: {
  session: StoredSession;
  accounts: StoredSession[];
  onSessionUpdate: (patch: Partial<StoredSession>) => void;
  onLogout: () => void;
  onSwitchAccount: (session: StoredSession) => void;
  onAddAccount: () => void;
  onRemoveAccount: (session: StoredSession) => void;
}) {
  const { t: tr, lang, setLang } = useI18n();
  const api = useMemo(() => {
    const a = new Api(session.serverUrl, session.access_token, session.refresh_token, session.device.device_id);
    a.onTokens = (access, refresh) => onSessionUpdate({ access_token: access, refresh_token: refresh });
    a.getStoredTokens = () => readStoredSessionTokens(a.baseUrl, session.user.user_id, session.device.device_id);
    return a;
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [session.serverUrl]);

  useEffect(() => {
    if (api.accessToken !== session.access_token) api.accessToken = session.access_token;
    if (api.refreshToken !== session.refresh_token) api.refreshToken = session.refresh_token;
  }, [api, session.access_token, session.refresh_token]);

  const [me, setMe] = useState<User>(session.user);
  const [communities, setCommunities] = useState<CommunitySummary[]>([]);
  const [selectedCommunityId, setSelectedCommunityId] = useState<string | null>(null);
  const [community, setCommunity] = useState<Community | null>(null);
  const [communityAssets, setCommunityAssets] = useState<CommunityAssets>({ emojis: [], stickers: [] });
  const [members, setMembers] = useState<Member[]>([]);
  const [selectedChannelId, setSelectedChannelId] = useState<string | null>(null);
  const [mobileChatOpen, setMobileChatOpen] = useState(false);
  const [eventsByChannel, setEventsByChannel] = useState<Record<string, LinoaEvent[]>>({});
  const [connection, setConnection] = useState<'connecting' | 'online' | 'offline'>('connecting');
  const [toast, setToast] = useState<string | null>(null);
  const [serverSetup, setServerSetup] = useState<ServerSetupState | null>(null);
  const [accountOpen, setAccountOpen] = useState(false);
  const [accountsOpen, setAccountsOpen] = useState(false);
  const [appsOpen, setAppsOpen] = useState(false);
  const [verifyOpen, setVerifyOpen] = useState(false);
  const [groupMembersOpen, setGroupMembersOpen] = useState(false);
  const [searchOpen, setSearchOpen] = useState(false);
  const [pinnedOpen, setPinnedOpen] = useState(false);
  const [scheduleOpen, setScheduleOpen] = useState(false);
  const [bookmarksOpen, setBookmarksOpen] = useState(false);
  const [bookmarkedIds, setBookmarkedIds] = useState<Set<string>>(() => new Set());
  const pendingBookmarkRef = useRef<{ communityId: string; channelId: string; eventId: string } | null>(null);
  const [profileHandle, setProfileHandle] = useState<string | null>(null);
  const [threadRootId, setThreadRootId] = useState<string | null>(null);
  const [threadEvents, setThreadEvents] = useState<LinoaEvent[]>([]);
  const [threadLoading, setThreadLoading] = useState(false);
  const [threadDraft, setThreadDraft] = useState('');
  const [threadSending, setThreadSending] = useState(false);
  const [threadMuted, setThreadMuted] = useState(false);
  const [forwardingMsg, setForwardingMsg] = useState<MessageView | null>(null);
  const [reportingMsg, setReportingMsg] = useState<MessageView | null>(null);
  const [communitySettingsOpen, setCommunitySettingsOpen] = useState(false);
  const [myAvatarUrl, setMyAvatarUrl] = useState<string | null>(null);

  // discover modal
  const [discoverOpen, setDiscoverOpen] = useState(false);
  const [discoverList, setDiscoverList] = useState<CommunitySummary[] | null>(null);
  const [discoverLoading, setDiscoverLoading] = useState(false);
  const [inviteCode, setInviteCode] = useState('');
  const [inviteBusy, setInviteBusy] = useState(false);
  const [handleInput, setHandleInput] = useState('');
  const [handleBusy, setHandleBusy] = useState(false);

  // create community modal
  const [createOpen, setCreateOpen] = useState(false);
  const [newName, setNewName] = useState('');
  const [newDesc, setNewDesc] = useState('');
  const [newPolicy, setNewPolicy] = useState('open');
  const [creating, setCreating] = useState(false);

  // add channel
  const [addingChannel, setAddingChannel] = useState(false);
  const [newChannelName, setNewChannelName] = useState('');
  const [deletingChannelId, setDeletingChannelId] = useState<string | null>(null);
  const [editingChannel, setEditingChannel] = useState<Channel | null>(null);

  // composer
  const [draft, setDraft] = useState('');
  const [sending, setSending] = useState(false);
  const [pendingAttachments, setPendingAttachments] = useState<AttachmentRef[]>([]);
  const [uploading, setUploading] = useState(false);
  const [replyToId, setReplyToId] = useState<string | null>(null);
  const [stickerPickerOpen, setStickerPickerOpen] = useState(false);
  const [stickerPickerTab, setStickerPickerTab] = useState<'sticker' | 'emoji'>('sticker');
  const [mentionState, setMentionState] = useState<{ at: number; end: number; query: string } | null>(null);
  const [mentionIndex, setMentionIndex] = useState(0);
  const [botCommands, setBotCommands] = useState<BotCommand[]>([]);
  const [commandState, setCommandState] = useState<{ query: string } | null>(null);
  const [commandIndex, setCommandIndex] = useState(0);
  const [unreadByChannel, setUnreadByChannel] = useState<Record<string, number>>({});
  const fileInputRef = useRef<HTMLInputElement | null>(null);
  const draftInputRef = useRef<HTMLInputElement | null>(null);
  const outboxKey = `linoa.outbox.v1:${session.serverUrl}:${me.handle}`;
  const [outbox, setOutbox] = useState<OutboxItem[]>(() => {
    try {
      const raw = localStorage.getItem(`linoa.outbox.v1:${session.serverUrl}:${session.user.handle}`);
      if (!raw) return [];
      const parsed = JSON.parse(raw);
      return Array.isArray(parsed) ? (parsed as OutboxItem[]) : [];
    } catch {
      return [];
    }
  });
  const outboxRef = useRef<OutboxItem[]>([]);
  const flushingOutboxRef = useRef(false);

  // typing
  const [typing, setTyping] = useState<Record<string, { actor: string; expiresAt: number }>>({});

  // voice / video call
  const [voiceChannelId, setVoiceChannelId] = useState<string | null>(null);
  const [voicePeers, setVoicePeers] = useState<Record<string, VoicePeerState>>({});
  const [localStream, setLocalStream] = useState<MediaStream | null>(null);
  const [screenStream, setScreenStream] = useState<MediaStream | null>(null);
  const [voiceMuted, setVoiceMuted] = useState(false);
  const [voiceDeafened, setVoiceDeafened] = useState(false);
  const [voiceJoining, setVoiceJoining] = useState(false);
  const [selectedMic, setSelectedMic] = useState(() => storedVoiceDevice('linoa.voice.mic'));
  const [selectedCam, setSelectedCam] = useState(() => storedVoiceDevice('linoa.voice.cam'));
  const [selectedSpeaker, setSelectedSpeaker] = useState(() => storedVoiceDevice('linoa.voice.spk'));
  const [pushToTalk, setPushToTalk] = useState(() => storedVoiceDevice('linoa.voice.ptt') === '1');
  const [pttActive, setPttActive] = useState(false);
  const [noiseMode, setNoiseMode] = useState<NoiseMode>(() => loadNoiseMode());
  const [peerVolumes, setPeerVolumes] = useState<Record<string, number>>(() => {
    try {
      const raw = localStorage.getItem('linoa.voice.volumes');
      return raw ? (JSON.parse(raw) as Record<string, number>) : {};
    } catch {
      return {};
    }
  });
  const [voiceDevices, setVoiceDevices] = useState<MediaDeviceOptions>({ mics: [], cams: [], speakers: [] });
  const supportsSpeakerSelection =
    typeof window !== 'undefined' && 'setSinkId' in HTMLMediaElement.prototype;

  // E2EE direct messages
  const [dmSnapshot, setDmSnapshot] = useState<DmSnapshot>({ ready: false, handle: '', conversations: [], requests: [], outbox: [] });
  const [dmView, setDmView] = useState(false);
  const [dmSelectedId, setDmSelectedId] = useState<string | null>(null);
  const [dmDraft, setDmDraft] = useState('');
  const draftsStorageKey = `linoa.drafts.v1:${session.serverUrl}:${session.user.handle}`;
  const draftsRef = useRef<Record<string, string> | null>(null);
  if (draftsRef.current === null) {
    try {
      const parsed = JSON.parse(localStorage.getItem(draftsStorageKey) || '{}') as Record<string, string>;
      draftsRef.current = parsed && typeof parsed === 'object' ? parsed : {};
    } catch {
      draftsRef.current = {};
    }
  }
  function readDraft(key: string): string {
    return draftsRef.current?.[key] ?? '';
  }
  function persistDraft(key: string, value: string) {
    const map = draftsRef.current ?? {};
    if (value) map[key] = value;
    else delete map[key];
    draftsRef.current = map;
    try {
      localStorage.setItem(draftsStorageKey, JSON.stringify(map));
    } catch {
      // ignore storage errors
    }
  }
  const [dmNewHandle, setDmNewHandle] = useState('');
  const [dmBusy, setDmBusy] = useState(false);
  const [dmSending, setDmSending] = useState(false);
  const [pendingDmAttachments, setPendingDmAttachments] = useState<DmAttachment[]>([]);
  const [dmUploading, setDmUploading] = useState(false);
  const dmFileInputRef = useRef<HTMLInputElement | null>(null);
  const [dmCall, setDmCall] = useState<DmCallState | null>(null);
  const dmCallRef = useRef<DmCallState | null>(null);
  const dmPcsRef = useRef<Map<string, RTCPeerConnection>>(new Map());
  const dmLocalStreamRef = useRef<MediaStream | null>(null);
  const dmPendingIceRef = useRef<Map<string, RTCIceCandidateInit[]>>(new Map());
  const dmPendingOffersRef = useRef<Map<string, string>>(new Map());
  const dmCallSignalHandlerRef = useRef<(signal: DmCallSignal, conversationId: string, sender: string) => void>(() => {});

  useEffect(() => {
    setPendingDmAttachments([]);
    setDmDraft(dmSelectedId ? readDraft(`dm:${dmSelectedId}`) : '');
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [dmSelectedId]);

  // Invite link landing
  const [invitePrompt, setInvitePrompt] = useState<{ host: string; code: string } | null>(null);
  const [invitePreview, setInvitePreview] = useState<Community | null>(null);
  const [inviteError, setInviteError] = useState<string | null>(null);
  const [inviteJoinBusy, setInviteJoinBusy] = useState(false);
  const inviteCheckRef = useRef(false);

  const wsRef = useRef<WebSocket | null>(null);
  const gatewayReadyRef = useRef(false);
  const subscribedCommunitiesRef = useRef<Set<string>>(new Set());
  const subscribedChannelsRef = useRef<Set<string>>(new Set());
  const selectedCommunityRef = useRef<string | null>(null);
  const selectedChannelRef = useRef<string | null>(null);
  const meHandleRef = useRef(me.handle);
  const membersRef = useRef<Member[]>([]);
  const communityRef = useRef<Community | null>(null);
  const dmViewRef = useRef(false);
  const selectChannelRef = useRef<(channelId: string, limit?: number) => Promise<void>>(async () => {});
  const communitiesRef = useRef<CommunitySummary[]>([]);
  const eventsRef = useRef<Record<string, LinoaEvent[]>>({});
  const scrollRef = useRef<HTMLDivElement | null>(null);
  const reconnectRef = useRef<number | undefined>(undefined);
  const typingTimersRef = useRef<Record<string, number>>({});
  const aliveRef = useRef(true);
  const voiceChannelRef = useRef<string | null>(null);
  const voiceMutedRef = useRef(false);
  const voiceJoinedRef = useRef(false);
  const pushToTalkRef = useRef(storedVoiceDevice('linoa.voice.ptt') === '1');
  const pttHeldRef = useRef(false);
  const noiseModeRef = useRef<NoiseMode>(loadNoiseMode());
  const voiceProcessorRef = useRef<ProcessedVoiceAudio | null>(null);
  const dmProcessorRef = useRef<ProcessedVoiceAudio | null>(null);
  const localStreamRef = useRef<MediaStream | null>(null);
  const screenStreamRef = useRef<MediaStream | null>(null);
  const peerConnsRef = useRef<Map<string, RTCPeerConnection>>(new Map());
  const iceServersRef = useRef<RTCIceServer[] | null>(null);
  const iceServersFetchedAtRef = useRef(0);
  const pendingCandidatesRef = useRef<Map<string, RTCIceCandidateInit[]>>(new Map());
  const remoteStreamsRef = useRef<Map<string, MediaStream>>(new Map());
  const e2eeRef = useRef<LinoaE2EE | null>(null);

  const applyMicEnabled = useCallback(() => {
    const muted = voiceMutedRef.current || (pushToTalkRef.current && !pttHeldRef.current);
    localStreamRef.current?.getAudioTracks().forEach((t) => {
      t.enabled = !muted;
    });
  }, []);

  const audioConstraints = useCallback((deviceId?: string): MediaTrackConstraints => {
    return {
      ...(deviceId ? { deviceId: { ideal: deviceId } } : {}),
      echoCancellation: true,
      noiseSuppression: noiseModeRef.current === 'standard',
      autoGainControl: true,
    };
  }, []);

  useEffect(() => {
    eventsRef.current = eventsByChannel;
  }, [eventsByChannel]);

  useEffect(() => {
    for (const [chId, evs] of Object.entries(eventsByChannel)) {
      cacheSet(session.serverUrl, session.user.handle, `events:${chId}`, evs.slice(-300));
    }
  }, [eventsByChannel, session.serverUrl, session.user.handle]);

  useEffect(() => {
    outboxRef.current = outbox;
    try {
      localStorage.setItem(outboxKey, JSON.stringify(outbox));
    } catch {
      // ignore storage errors
    }
  }, [outbox, outboxKey]);

  useEffect(() => {
    meHandleRef.current = me.handle;
  }, [me.handle]);

  useEffect(() => {
    membersRef.current = members;
  }, [members]);

  useEffect(() => {
    communityRef.current = community;
  }, [community]);

  useEffect(() => {
    dmViewRef.current = dmView;
  }, [dmView]);

  useEffect(() => {
    voiceMutedRef.current = voiceMuted;
  }, [voiceMuted]);

  useEffect(() => {
    const t = window.setInterval(() => {
      const now = Date.now();
      setTyping((prev) => {
        let changed = false;
        const next = { ...prev };
        for (const [ch, info] of Object.entries(next)) {
          if (info.expiresAt <= now) {
            delete next[ch];
            changed = true;
          }
        }
        return changed ? next : prev;
      });
    }, 1000);
    return () => window.clearInterval(t);
  }, []);

  const showToast = useCallback((msg: string) => {
    setToast(msg);
    window.setTimeout(() => setToast((cur) => (cur === msg ? null : cur)), 4000);
  }, []);

  const refreshMe = useCallback(async () => {
    const u = await api.getMe();
    setMe(u);
    cacheSet(session.serverUrl, session.user.handle, 'me', u);
  }, [api, session.serverUrl, session.user.handle]);

  const refreshCommunityAssets = useCallback(
    async (communityId: string) => {
      try {
        const res = await api.listCommunityAssets(communityId);
        if (selectedCommunityRef.current === communityId || communityRef.current?.community_id === communityId) {
          setCommunityAssets({ emojis: res.emojis ?? [], stickers: res.stickers ?? [] });
        }
      } catch {
        // Asset listing is best-effort; keep whatever list we already have.
      }
    },
    [api],
  );

  const assetContext = useMemo<AssetRenderContext | null>(
    () => (community ? { api, communityId: community.community_id, assets: communityAssets } : null),
    [api, community, communityAssets],
  );

  useEffect(() => {
    let cancelled = false;
    api
      .listBookmarks()
      .then((res) => {
        if (!cancelled) setBookmarkedIds(new Set((res.bookmarks ?? []).map((b) => b.event_id)));
      })
      .catch(() => {});
    return () => {
      cancelled = true;
    };
  }, [api]);

  useEffect(() => {
    let cancelled = false;
    let objectUrl: string | null = null;
    if (!me.avatar) {
      setMyAvatarUrl(null);
      return;
    }
    api
      .fetchAvatar(me.handle)
      .then((blob) => {
        if (cancelled) return;
        objectUrl = URL.createObjectURL(blob);
        setMyAvatarUrl(objectUrl);
      })
      .catch(() => {
        if (!cancelled) setMyAvatarUrl(null);
      });
    return () => {
      cancelled = true;
      if (objectUrl) URL.revokeObjectURL(objectUrl);
    };
  }, [api, me.avatar, me.handle]);

  const sendWs = useCallback((op: string, d: any) => {
    const ws = wsRef.current;
    if (ws && ws.readyState === WebSocket.OPEN) {
      ws.send(JSON.stringify({ op, d }));
    }
  }, []);

  const clearChannelSubscriptions = useCallback(() => {
    for (const channelId of Array.from(subscribedChannelsRef.current)) {
      sendWs('unsubscribe_channel', { channel_id: channelId });
    }
    subscribedChannelsRef.current.clear();
  }, [sendWs]);

  const syncChannelSubscriptions = useCallback(
    (channels: Channel[]) => {
      const desired = new Set(channels.map((c) => c.channel_id));
      for (const channelId of Array.from(subscribedChannelsRef.current)) {
        if (!desired.has(channelId)) {
          subscribedChannelsRef.current.delete(channelId);
          sendWs('unsubscribe_channel', { channel_id: channelId });
        }
      }
      if (!gatewayReadyRef.current) return;
      for (const ch of channels) {
        if (subscribedChannelsRef.current.has(ch.channel_id)) continue;
        subscribedChannelsRef.current.add(ch.channel_id);
        sendWs('subscribe_channel', { channel_id: ch.channel_id });
      }
    },
    [sendWs],
  );

  const subscribeCommunity = useCallback(
    (summary: CommunitySummary) => {
      if (!gatewayReadyRef.current) return;
      if (subscribedCommunitiesRef.current.has(summary.community_id)) return;
      subscribedCommunitiesRef.current.add(summary.community_id);
      sendWs('subscribe', { community_id: summary.community_id, since_seq: summary.latest_seq });
    },
    [sendWs],
  );

  const refreshCommunities = useCallback(async () => {
    const res = await api.listCommunities();
    communitiesRef.current = res.communities;
    setCommunities(res.communities);
    cacheSet(session.serverUrl, session.user.handle, 'communities', res.communities);
    res.communities.forEach(subscribeCommunity);
    return res.communities;
  }, [api, session.serverUrl, session.user.handle, subscribeCommunity]);

  const selectChannel = useCallback(
    async (channelId: string, messageLimit = 50) => {
      selectedChannelRef.current = channelId;
      setSelectedChannelId(channelId);
      setThreadRootId(null);
      setThreadEvents([]);
      setDraft(readDraft(`channel:${channelId}`));
      setPendingAttachments([]);
      setReplyToId(null);
      setMentionState(null);
      setUnreadByChannel((prev) => {
        if (!prev[channelId]) return prev;
        const next = { ...prev };
        delete next[channelId];
        return next;
      });
      try {
        const res = await api.listMessages(channelId, messageLimit);
        setEventsByChannel((cur) => {
          const merged = mergeEvents(res.events, cur[channelId] ?? []);
          eventsRef.current = { ...eventsRef.current, [channelId]: merged };
          cacheSet(session.serverUrl, session.user.handle, `events:${channelId}`, merged.slice(-300));
          return { ...cur, [channelId]: merged };
        });
        const maxSeq = res.events.reduce((m, ev) => Math.max(m, ev.seq), 0);
        subscribedChannelsRef.current.add(channelId);
        sendWs('subscribe_channel', maxSeq > 0 ? { channel_id: channelId, since_seq: maxSeq } : { channel_id: channelId });
        if (maxSeq > 0) {
          api.setRead(channelId, maxSeq).catch(() => {});
        }
      } catch (err) {
        if (isOfflineError(err)) {
          const cached = cacheGet<LinoaEvent[]>(session.serverUrl, session.user.handle, `events:${channelId}`);
          if (cached) {
            setEventsByChannel((cur) => {
              const merged = mergeEvents(cached, cur[channelId] ?? []);
              eventsRef.current = { ...eventsRef.current, [channelId]: merged };
              return { ...cur, [channelId]: merged };
            });
            showToast(tr('Offline — showing cached messages'));
            return;
          }
        }
        showToast(err instanceof ApiError ? err.message : tr('Failed to load messages'));
      }
    },
    [api, sendWs, session.serverUrl, session.user.handle, showToast],
  );

  useEffect(() => {
    selectChannelRef.current = selectChannel;
  }, [selectChannel]);

  const loadCommunity = useCallback(
    async (communityId: string) => {
      let communityData: Community | null = null;
      let memberList: Member[] = [];
      let hasMembership = false;
      let usedCache = false;
      try {
        const res = await api.getCommunity(communityId);
        communityData = res.community;
        hasMembership = !!res.membership;
        if (hasMembership) {
          const mres = await api.listMembers(communityId);
          memberList = mres.members;
        }
        cacheSet(session.serverUrl, session.user.handle, `community:${communityId}`, {
          community: communityData,
          members: memberList,
        });
      } catch (err) {
        if (isOfflineError(err)) {
          const cached = cacheGet<{ community: Community; members: Member[] }>(
            session.serverUrl,
            session.user.handle,
            `community:${communityId}`,
          );
          if (cached?.community) {
            communityData = cached.community;
            memberList = cached.members ?? [];
            hasMembership = memberList.length > 0;
            usedCache = true;
            showToast(tr('Offline — showing cached data'));
          }
        }
        if (!communityData) {
          showToast(err instanceof ApiError ? err.message : tr('Failed to load community'));
          return;
        }
      }
      setCommunity(communityData);
      setMembers(memberList);
      if (!hasMembership) {
        setCommunityAssets({ emojis: [], stickers: [] });
        return;
      }
      void refreshCommunityAssets(communityId);
      syncChannelSubscriptions(communityData.channels);
      if (!usedCache) {
        void (async () => {
          try {
            const rs = await api.listReadStates(communityId);
            const readMap = new Map(rs.read_states.map((r) => [r.channel_id, r.last_read_seq]));
            const counts: Record<string, number> = {};
            await Promise.all(
              communityData!.channels.map(async (ch) => {
                try {
                  const last = readMap.get(ch.channel_id) ?? 0;
                  const hist = await api.listMessagesAfter(ch.channel_id, last, 100);
                  const unread = hist.events.filter(
                    (ev) =>
                      ev.type === 'message.created' &&
                      ev.actor !== meHandleRef.current &&
                      ev.payload?.redacted !== true,
                  ).length;
                  if (unread > 0) counts[ch.channel_id] = unread;
                } catch {
                  // ignore per-channel unread restoration failure
                }
              }),
            );
            setUnreadByChannel((prev) => {
              const next = { ...counts, ...prev };
              const selected = selectedChannelRef.current;
              if (selected) delete next[selected];
              return next;
            });
          } catch {
            // ignore read-state restoration errors
          }
        })();
      }
      const currentChannel = selectedChannelRef.current;
      if (!currentChannel || !communityData.channels.some((c) => c.channel_id === currentChannel)) {
        if (communityData.channels.length > 0) {
          await selectChannel(communityData.channels[0].channel_id);
        } else {
          selectedChannelRef.current = null;
          setSelectedChannelId(null);
        }
      }
    },
    [api, refreshCommunityAssets, selectChannel, session.serverUrl, session.user.handle, showToast, syncChannelSubscriptions, tr],
  );

  const selectCommunity = useCallback(
    (communityId: string) => {
      clearChannelSubscriptions();
      selectedCommunityRef.current = communityId;
      const summary = communitiesRef.current.find((c) => c.community_id === communityId);
      if (summary) subscribeCommunity(summary);
      setDmView(false);
      setSelectedCommunityId(communityId);
      selectedChannelRef.current = null;
      setSelectedChannelId(null);
      setAddingChannel(false);
      setMobileChatOpen(false);
      setReplyToId(null);
      setStickerPickerOpen(false);
      setCommunityAssets({ emojis: [], stickers: [] });
      loadCommunity(communityId);
    },
    [clearChannelSubscriptions, loadCommunity, subscribeCommunity],
  );

  useEffect(() => {
    const pending = pendingBookmarkRef.current;
    if (!pending || !community || community.community_id !== pending.communityId) return;
    pendingBookmarkRef.current = null;
    setDmView(false);
    setMobileChatOpen(true);
    void selectChannel(pending.channelId, 200).then(() => {
      window.setTimeout(() => jumpToMessage(pending.eventId), 300);
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [community?.community_id, selectChannel]);

  useEffect(() => {
    const cid = community?.community_id;
    setCommandState(null);
    setCommandIndex(0);
    if (!cid) {
      setBotCommands([]);
      return;
    }
    let cancelled = false;
    api
      .listBotCommands(cid)
      .then((res) => {
        if (!cancelled) setBotCommands(res.commands ?? []);
      })
      .catch(() => {
        if (!cancelled) setBotCommands([]);
      });
    return () => {
      cancelled = true;
    };
  }, [api, community?.community_id]);

  useEffect(() => {
    setCommandState(null);
    setCommandIndex(0);
  }, [selectedChannelId]);

  // Initial load
  useEffect(() => {
    (async () => {
      try {
        const [meRes, commRes] = await Promise.all([api.getMe(), api.listCommunities()]);
        setMe(meRes);
        cacheSet(session.serverUrl, session.user.handle, 'me', meRes);
        cacheSet(session.serverUrl, session.user.handle, 'communities', commRes.communities);
        if (meRes.is_server_admin) {
          try {
            const ss = await api.getServerSetup();
            setServerSetup(ss);
          } catch {
            // ignore; retried when opening server settings
          }
        }
        communitiesRef.current = commRes.communities;
        setCommunities(commRes.communities);
        commRes.communities.forEach(subscribeCommunity);
        if (commRes.communities.length > 0) {
          selectCommunity(commRes.communities[0].community_id);
        }
      } catch (err) {
        if (err instanceof ApiError && err.status === 401) {
          onLogout();
          return;
        }
        const cachedMe = cacheGet<User>(session.serverUrl, session.user.handle, 'me') ?? session.user;
        const cachedCommunities =
          cacheGet<CommunitySummary[]>(session.serverUrl, session.user.handle, 'communities') ?? [];
        if (cachedCommunities.length > 0 || cacheGet(session.serverUrl, session.user.handle, 'me')) {
          setMe(cachedMe);
          communitiesRef.current = cachedCommunities;
          setCommunities(cachedCommunities);
          cachedCommunities.forEach(subscribeCommunity);
          if (cachedCommunities.length > 0) {
            selectCommunity(cachedCommunities[0].community_id);
          }
          showToast(tr('Offline — showing cached data'));
          return;
        }
        showToast(err instanceof ApiError ? err.message : tr('Failed to load data'));
      }
    })();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  useEffect(() => {
    let cancelled = false;
    api
      .getNotificationPrefs()
      .then((res) => {
        if (cancelled) return;
        const synced = sanitizeNotifyPrefs(res);
        if (
          Object.keys(synced.communities).length > 0 ||
          Object.keys(synced.channels).length > 0 ||
          Object.keys(synced.threads).length > 0 ||
          synced.quiet_hours.enabled
        ) {
          saveNotifyPrefs(session.serverUrl, me.handle, synced);
        }
      })
      .catch(() => {});
    return () => {
      cancelled = true;
    };
  }, [api, session.serverUrl, me.handle]);

  const closePeer = useCallback((handle: string) => {
    const pc = peerConnsRef.current.get(handle);
    if (pc) {
      pc.onicecandidate = null;
      pc.ontrack = null;
      pc.close();
      peerConnsRef.current.delete(handle);
    }
    pendingCandidatesRef.current.delete(handle);
    remoteStreamsRef.current.delete(handle);
  }, []);

  const cleanupVoiceLocal = useCallback(() => {
    for (const pc of peerConnsRef.current.values()) {
      pc.onicecandidate = null;
      pc.ontrack = null;
      pc.close();
    }
    peerConnsRef.current.clear();
    pendingCandidatesRef.current.clear();
    remoteStreamsRef.current.clear();
    voiceProcessorRef.current?.dispose();
    voiceProcessorRef.current = null;
    const s = localStreamRef.current;
    if (s) s.getTracks().forEach((t) => t.stop());
    localStreamRef.current = null;
    const screen = screenStreamRef.current;
    if (screen) {
      screen.getTracks().forEach((t) => {
        t.onended = null;
        t.stop();
      });
    }
    screenStreamRef.current = null;
    setScreenStream(null);
    voiceChannelRef.current = null;
    voiceJoinedRef.current = false;
    setLocalStream(null);
    setVoiceChannelId(null);
    setVoicePeers({});
    setVoiceMuted(false);
    setVoiceDeafened(false);
  }, []);

  const leaveVoice = useCallback(() => {
    const ch = voiceChannelRef.current;
    if (ch) {
      sendWs('voice.leave', { channel_id: ch });
    }
    cleanupVoiceLocal();
  }, [cleanupVoiceLocal, sendWs]);

  const stopScreenShare = useCallback(async () => {
    const screen = screenStreamRef.current;
    if (!screen) return;
    screen.getTracks().forEach((tr) => {
      tr.onended = null;
      tr.stop();
    });
    screenStreamRef.current = null;
    setScreenStream(null);
    const camVideo = localStreamRef.current?.getVideoTracks()[0] ?? null;
    for (const [handle, pc] of Array.from(peerConnsRef.current.entries())) {
      const sender = pc.getSenders().find((s) => s.track?.kind === 'video');
      if (!sender) continue;
      if (camVideo) {
        await sender.replaceTrack(camVideo).catch(() => {});
        continue;
      }
      try {
        pc.removeTrack(sender);
      } catch {
        // ignore
      }
      try {
        const offer = await pc.createOffer();
        await pc.setLocalDescription(offer);
        if (voiceChannelRef.current) {
          sendWs('voice.signal', {
            channel_id: voiceChannelRef.current,
            to: handle,
            data: { type: 'offer', sdp: pc.localDescription?.sdp ?? offer.sdp },
          });
        }
      } catch {
        // best-effort renegotiation
      }
    }
  }, [sendWs]);

  const startScreenShare = useCallback(async () => {
    if (screenStreamRef.current) return;
    if (!navigator.mediaDevices?.getDisplayMedia) {
      showToast(tr('Screen sharing is not supported in this browser'));
      return;
    }
    try {
      const stream = await navigator.mediaDevices.getDisplayMedia({ video: true, audio: false });
      const track = stream.getVideoTracks()[0];
      if (!track) {
        stream.getTracks().forEach((t) => t.stop());
        return;
      }
      screenStreamRef.current = stream;
      setScreenStream(stream);
      track.onended = () => {
        void stopScreenShare();
      };
      for (const [handle, pc] of Array.from(peerConnsRef.current.entries())) {
        const videoSender = pc.getSenders().find((s) => s.track?.kind === 'video');
        if (videoSender) {
          await videoSender.replaceTrack(track).catch(() => {});
          continue;
        }
        pc.addTrack(track, stream);
        try {
          const offer = await pc.createOffer();
          await pc.setLocalDescription(offer);
          if (voiceChannelRef.current) {
            sendWs('voice.signal', {
              channel_id: voiceChannelRef.current,
              to: handle,
              data: { type: 'offer', sdp: pc.localDescription?.sdp ?? offer.sdp },
            });
          }
        } catch {
          // best-effort renegotiation
        }
      }
    } catch (err) {
      if (err instanceof DOMException && err.name === 'NotAllowedError') return;
      showToast(tr('Could not start screen sharing: ') + (err instanceof Error ? err.message : String(err)));
    }
  }, [sendWs, showToast, stopScreenShare]);

  const toggleScreenShare = useCallback(() => {
    if (screenStreamRef.current) {
      void stopScreenShare();
    } else {
      void startScreenShare();
    }
  }, [startScreenShare, stopScreenShare]);

  const resolveIceServers = useCallback(async (): Promise<RTCIceServer[]> => {
    const now = Date.now();
    if (iceServersRef.current && now - iceServersFetchedAtRef.current < 5 * 60 * 1000) {
      return iceServersRef.current;
    }
    try {
      const res = await api.getIceServers();
      const serverList = Array.isArray(res.ice_servers) ? res.ice_servers : [];
      if (serverList.length > 0) {
        const urlsOf = (s: RTCIceServer) => (Array.isArray(s.urls) ? s.urls : [s.urls]);
        const hasStun = serverList.some((s) =>
          urlsOf(s).some((u) => typeof u === 'string' && (u.startsWith('stun:') || u.startsWith('stuns:'))),
        );
        const stunFallback = getIceServers().filter((s) =>
          urlsOf(s).every((u) => typeof u === 'string' && (u.startsWith('stun:') || u.startsWith('stuns:'))),
        );
        const final = hasStun ? serverList : [...serverList, ...stunFallback];
        iceServersRef.current = final;
        iceServersFetchedAtRef.current = now;
        return final;
      }
    } catch {
      // Fall back to client-side static ICE configuration.
    }
    iceServersRef.current = getIceServers();
    iceServersFetchedAtRef.current = now;
    return iceServersRef.current;
  }, [api]);

  const closeDmPeer = useCallback((handle: string) => {
    const pc = dmPcsRef.current.get(handle);
    if (pc) {
      pc.onicecandidate = null;
      pc.ontrack = null;
      try {
        pc.close();
      } catch {
        // ignore
      }
      dmPcsRef.current.delete(handle);
    }
    dmPendingIceRef.current.delete(handle);
    dmPendingOffersRef.current.delete(handle);
  }, []);

  const cleanupDmCall = useCallback(() => {
    for (const handle of Array.from(dmPcsRef.current.keys())) {
      closeDmPeer(handle);
    }
    dmPcsRef.current.clear();
    dmProcessorRef.current?.dispose();
    dmProcessorRef.current = null;
    const stream = dmLocalStreamRef.current;
    if (stream) {
      stream.getTracks().forEach((t) => t.stop());
      dmLocalStreamRef.current = null;
    }
    dmPendingIceRef.current.clear();
    dmPendingOffersRef.current.clear();
    dmCallRef.current = null;
    setDmCall(null);
  }, [closeDmPeer]);

  const getOrCreateDmPeer = useCallback(
    async (call: DmCallState, handle: string): Promise<RTCPeerConnection> => {
      const existing = dmPcsRef.current.get(handle);
      if (existing) return existing;
      const iceServers = await resolveIceServers();
      const pc = new RTCPeerConnection({ iceServers });
      dmPcsRef.current.set(handle, pc);
      pc.onicecandidate = (ev) => {
        if (!ev.candidate) return;
        const mgr = e2eeRef.current;
        if (mgr) {
          void mgr
            .sendCallSignal(call.conversationId, {
              call_id: call.callId,
              action: 'ice',
              candidate: ev.candidate.toJSON(),
              to: handle,
            })
            .catch(() => {});
        }
      };
      pc.ontrack = (ev) => {
        const cur = dmCallRef.current;
        if (!cur || cur.callId !== call.callId) return;
        const prev = cur.peers[handle] ?? { handle, status: 'connecting' as const };
        const remote = prev.remoteStream ?? new MediaStream();
        if (!remote.getTracks().some((t) => t.id === ev.track.id)) remote.addTrack(ev.track);
        const peers = { ...cur.peers, [handle]: { ...prev, remoteStream: remote, status: 'active' as const } };
        const next: DmCallState = { ...cur, peers, status: 'active' };
        dmCallRef.current = next;
        setDmCall(next);
      };
      const local = dmLocalStreamRef.current;
      if (local) {
        const sendAudio = dmProcessorRef.current?.track;
        local.getTracks().forEach((t) => {
          if (t.kind === 'audio') {
            if (sendAudio) pc.addTrack(sendAudio, local);
          } else {
            pc.addTrack(t, local);
          }
        });
      }
      return pc;
    },
    [resolveIceServers],
  );

  const flushDmIce = useCallback(async (pc: RTCPeerConnection, handle: string) => {
    const pending = dmPendingIceRef.current.get(handle) ?? [];
    dmPendingIceRef.current.delete(handle);
    for (const c of pending) {
      try {
        await pc.addIceCandidate(c);
      } catch {
        // ignore stale candidates
      }
    }
  }, []);

  const dmWithPeer = useCallback(
    (call: DmCallState, handle: string): DmCallState => {
      if (!handle || handle === me.handle) return call;
      if (call.peers[handle]) return call;
      const peers = { ...call.peers, [handle]: { handle, status: 'connecting' as const } };
      const status = call.status === 'incoming' ? 'incoming' : call.status === 'ringing' ? 'connecting' : call.status;
      return { ...call, peers, status };
    },
    [me.handle],
  );

  const initiateDmOffer = useCallback(
    async (call: DmCallState, target: string) => {
      const mgr = e2eeRef.current;
      if (!mgr || dmPcsRef.current.has(target)) return;
      const pc = await getOrCreateDmPeer(call, target);
      if (pc.signalingState !== 'stable' || pc.localDescription) return;
      const offer = await pc.createOffer();
      await pc.setLocalDescription(offer);
      await mgr.sendCallSignal(call.conversationId, {
        call_id: call.callId,
        action: 'offer',
        media: call.media,
        sdp: offer.sdp ?? '',
        to: target,
      });
    },
    [getOrCreateDmPeer],
  );

  const syncDmConnections = useCallback(
    async (call: DmCallState) => {
      const targets = Object.keys(call.peers).filter((h) => h !== me.handle && me.handle < h);
      for (const target of targets) {
        if (!dmPcsRef.current.has(target)) {
          try {
            await initiateDmOffer(call, target);
          } catch {
            // A failed connection attempt leaves that peer out of the call.
          }
        }
      }
    },
    [initiateDmOffer, me.handle],
  );

  const handleDmOffer = useCallback(
    async (call: DmCallState, sender: string, sdp: string) => {
      const mgr = e2eeRef.current;
      try {
        const pc = await getOrCreateDmPeer(call, sender);
        if (pc.signalingState !== 'stable') return;
        await pc.setRemoteDescription({ type: 'offer', sdp });
        await flushDmIce(pc, sender);
        const answer = await pc.createAnswer();
        await pc.setLocalDescription(answer);
        if (mgr) {
          await mgr.sendCallSignal(call.conversationId, {
            call_id: call.callId,
            action: 'answer',
            sdp: answer.sdp ?? '',
            to: sender,
          });
        }
        const cur = dmCallRef.current;
        if (cur && cur.callId === call.callId) {
          const prev = cur.peers[sender] ?? { handle: sender, status: 'connecting' as const };
          const peers = { ...cur.peers, [sender]: { ...prev, status: 'active' as const } };
          const next: DmCallState = { ...cur, peers, status: 'active' };
          dmCallRef.current = next;
          setDmCall(next);
        }
      } catch {
        showToast(tr('Call connection failed'));
      }
    },
    [flushDmIce, getOrCreateDmPeer, showToast, tr],
  );

  const handleDmCallSignal = useCallback(
    async (signal: DmCallSignal, conversationId: string, sender: string) => {
      if (sender === me.handle) return;
      if (signal.to && signal.to !== me.handle) return;
      const cur = dmCallRef.current;
      const mgr = e2eeRef.current;
      const update = (next: DmCallState | null) => {
        dmCallRef.current = next;
        setDmCall(next);
      };
      if (signal.action === 'invite') {
        if (cur && cur.callId !== signal.call_id) {
          if (mgr) {
            void mgr.sendCallSignal(conversationId, { call_id: signal.call_id, action: 'busy', to: sender }).catch(() => {});
          }
          return;
        }
        if (cur) return;
        update({
          callId: signal.call_id,
          conversationId,
          caller: sender,
          invitees: [sender],
          peers: { [sender]: { handle: sender, status: 'connecting' } },
          media: signal.media === 'video' ? 'video' : 'audio',
          direction: 'incoming',
          status: 'incoming',
          muted: false,
          videoEnabled: signal.media === 'video',
        });
        return;
      }
      if (!cur || cur.callId !== signal.call_id) return;
      if (signal.action === 'accept') {
        const next = dmWithPeer(cur, sender);
        update(next);
        if (next.status !== 'incoming' && next.status !== 'ringing' && me.handle < sender) {
          try {
            await initiateDmOffer(next, sender);
          } catch {
            // ignore failed offer
          }
        }
        return;
      }
      if (signal.action === 'offer') {
        if (!signal.sdp) return;
        const next = dmWithPeer(cur, sender);
        if (next.status === 'incoming') {
          dmPendingOffersRef.current.set(sender, signal.sdp);
          update(next);
          return;
        }
        update(next);
        await handleDmOffer(next, sender, signal.sdp);
        return;
      }
      if (signal.action === 'answer') {
        if (!signal.sdp) return;
        const pc = dmPcsRef.current.get(sender);
        if (!pc) return;
        try {
          await pc.setRemoteDescription({ type: 'answer', sdp: signal.sdp });
          await flushDmIce(pc, sender);
          const latest = dmCallRef.current;
          if (!latest || latest.callId !== signal.call_id) return;
          const prev = latest.peers[sender] ?? { handle: sender, status: 'connecting' as const };
          const peers = { ...latest.peers, [sender]: { ...prev, status: 'active' as const } };
          const next: DmCallState = { ...latest, peers, status: 'active' };
          update(next);
        } catch {
          showToast(tr('Call connection failed'));
          closeDmPeer(sender);
        }
        return;
      }
      if (signal.action === 'ice') {
        if (!signal.candidate) return;
        const pc = dmPcsRef.current.get(sender);
        if (pc && pc.remoteDescription) {
          try {
            await pc.addIceCandidate(signal.candidate);
          } catch {
            // ignore stale candidates
          }
        } else {
          const arr = dmPendingIceRef.current.get(sender) ?? [];
          arr.push(signal.candidate);
          dmPendingIceRef.current.set(sender, arr);
        }
        return;
      }
      if (signal.action === 'decline' || signal.action === 'busy') {
        if (cur.status === 'incoming') return;
        if (cur.status === 'ringing') {
          const remaining = cur.invitees.filter((h) => h !== sender);
          if (remaining.length === 0) {
            showToast(signal.action === 'decline' ? tr('Call declined') : tr('The other user is in another call'));
            cleanupDmCall();
          } else {
            update({ ...cur, invitees: remaining });
          }
          return;
        }
        closeDmPeer(sender);
        const peers = { ...cur.peers };
        delete peers[sender];
        if (Object.keys(peers).length === 0) {
          showToast(signal.action === 'decline' ? tr('Call declined') : tr('The other user is in another call'));
          cleanupDmCall();
        } else {
          update({ ...cur, peers });
        }
        return;
      }
      if (signal.action === 'hangup') {
        if (cur.status === 'incoming') {
          if (sender === cur.caller) cleanupDmCall();
          return;
        }
        closeDmPeer(sender);
        const peers = { ...cur.peers };
        delete peers[sender];
        if (Object.keys(peers).length === 0) {
          if (cur.status === 'active') showToast(tr('Call ended'));
          cleanupDmCall();
        } else {
          update({ ...cur, peers });
        }
      }
    },
    [cleanupDmCall, closeDmPeer, dmWithPeer, flushDmIce, handleDmOffer, initiateDmOffer, me.handle, showToast, tr],
  );

  useEffect(() => {
    dmCallSignalHandlerRef.current = (signal, conversationId, sender) => {
      void handleDmCallSignal(signal, conversationId, sender);
    };
  }, [handleDmCallSignal]);

  const prepareDmLocalMedia = useCallback(
    async (media: 'audio' | 'video'): Promise<MediaStream> => {
      warmVoiceAudioContext();
      const stream = await navigator.mediaDevices.getUserMedia({ audio: audioConstraints(), video: media === 'video' });
      dmLocalStreamRef.current = stream;
      dmProcessorRef.current?.dispose();
      dmProcessorRef.current = null;
      const rawAudio = stream.getAudioTracks()[0];
      if (rawAudio) {
        dmProcessorRef.current = await createProcessedVoiceAudio(rawAudio, noiseModeRef.current);
      }
      return stream;
    },
    [audioConstraints],
  );

  const startDmCall = useCallback(
    async (conversation: DmConversation, media: 'audio' | 'video') => {
      if (dmCallRef.current) {
        showToast(tr('Already in a call'));
        return;
      }
      const others = conversation.members.filter((m) => m !== me.handle);
      if (others.length === 0) {
        showToast(tr('No one else is in this conversation'));
        return;
      }
      if (!navigator.mediaDevices?.getUserMedia) {
        showToast(tr('Audio/video calls are not supported in this browser'));
        return;
      }
      const mgr = e2eeRef.current;
      if (!mgr) {
        showToast(tr('E2EE is not ready yet'));
        return;
      }
      try {
        const stream = await prepareDmLocalMedia(media);
        const callId =
          typeof crypto !== 'undefined' && 'randomUUID' in crypto
            ? crypto.randomUUID().replace(/-/g, '')
            : `${Date.now()}${Math.floor(Math.random() * 1e12)}`;
        const call: DmCallState = {
          callId,
          conversationId: conversation.conversationId,
          invitees: others,
          peers: {},
          media,
          direction: 'outgoing',
          status: 'ringing',
          localStream: stream,
          muted: false,
          videoEnabled: media === 'video',
        };
        dmCallRef.current = call;
        setDmCall(call);
        await mgr.sendCallSignal(conversation.conversationId, {
          call_id: callId,
          action: 'invite',
          media,
        });
      } catch (err) {
        cleanupDmCall();
        showToast(
          err instanceof DOMException && err.name === 'NotAllowedError'
            ? tr('Microphone/camera permission denied')
            : tr('Could not start call: ') + (err instanceof Error ? err.message : String(err)),
        );
      }
    },
    [cleanupDmCall, me.handle, prepareDmLocalMedia, showToast, tr],
  );

  const acceptDmCall = useCallback(async () => {
    const cur = dmCallRef.current;
    const mgr = e2eeRef.current;
    if (!cur || cur.direction !== 'incoming' || cur.status !== 'incoming' || !mgr) return;
    try {
      const stream = await prepareDmLocalMedia(cur.media);
      const updated: DmCallState = { ...cur, localStream: stream, status: 'connecting' };
      dmCallRef.current = updated;
      setDmCall(updated);
      await mgr.sendCallSignal(cur.conversationId, { call_id: cur.callId, action: 'accept' });
      const pending = Array.from(dmPendingOffersRef.current.entries());
      dmPendingOffersRef.current.clear();
      for (const [handle, sdp] of pending) {
        await handleDmOffer(updated, handle, sdp);
      }
      await syncDmConnections(updated);
    } catch (err) {
      try {
        await mgr.sendCallSignal(cur.conversationId, { call_id: cur.callId, action: 'decline', to: cur.caller });
      } catch {
        // ignore
      }
      cleanupDmCall();
      showToast(
        err instanceof DOMException && err.name === 'NotAllowedError'
          ? tr('Microphone/camera permission denied')
          : tr('Could not accept call'),
      );
    }
  }, [cleanupDmCall, handleDmOffer, prepareDmLocalMedia, showToast, syncDmConnections, tr]);

  const declineDmCall = useCallback(() => {
    const cur = dmCallRef.current;
    const mgr = e2eeRef.current;
    if (cur && mgr) {
      void mgr
        .sendCallSignal(cur.conversationId, {
          call_id: cur.callId,
          action: 'decline',
          to: cur.status === 'incoming' ? cur.caller : undefined,
        })
        .catch(() => {});
    }
    cleanupDmCall();
  }, [cleanupDmCall]);

  const hangupDmCall = useCallback(() => {
    const cur = dmCallRef.current;
    const mgr = e2eeRef.current;
    if (cur && mgr) {
      void mgr.sendCallSignal(cur.conversationId, { call_id: cur.callId, action: 'hangup' }).catch(() => {});
    }
    cleanupDmCall();
  }, [cleanupDmCall]);

  const toggleDmMute = useCallback(() => {
    const cur = dmCallRef.current;
    if (!cur) return;
    const muted = !cur.muted;
    dmLocalStreamRef.current?.getAudioTracks().forEach((t) => {
      t.enabled = !muted;
    });
    const next = { ...cur, muted };
    dmCallRef.current = next;
    setDmCall(next);
  }, []);

  const toggleDmVideo = useCallback(() => {
    const cur = dmCallRef.current;
    if (!cur || cur.media !== 'video') return;
    const enabled = !cur.videoEnabled;
    dmLocalStreamRef.current?.getVideoTracks().forEach((t) => {
      t.enabled = enabled;
    });
    const next = { ...cur, videoEnabled: enabled };
    dmCallRef.current = next;
    setDmCall(next);
  }, []);

  const changeDmAudio = useCallback(async () => {
    const cur = dmCallRef.current;
    const old = dmLocalStreamRef.current;
    if (!cur || !old) return;
    try {
      warmVoiceAudioContext();
      const audioStream = await navigator.mediaDevices.getUserMedia({ audio: audioConstraints() });
      const rawTrack = audioStream.getAudioTracks()[0];
      if (!rawTrack) return;
      const processor = await createProcessedVoiceAudio(rawTrack, noiseModeRef.current);
      rawTrack.enabled = !cur.muted;
      for (const pc of dmPcsRef.current.values()) {
        const sender = pc.getSenders().find((s) => s.track?.kind === 'audio');
        if (sender) await sender.replaceTrack(processor.track).catch(() => {});
      }
      const oldProcessor = dmProcessorRef.current;
      dmProcessorRef.current = processor;
      const nextStream = new MediaStream([rawTrack, ...old.getVideoTracks()]);
      old.getAudioTracks().forEach((t) => {
        old.removeTrack(t);
        t.stop();
      });
      dmLocalStreamRef.current = nextStream;
      oldProcessor?.dispose();
      const next = { ...cur, localStream: nextStream };
      dmCallRef.current = next;
      setDmCall(next);
    } catch (err) {
      showToast(tr('Could not switch microphone: ') + (err instanceof Error ? err.message : String(err)));
    }
  }, [audioConstraints, showToast, tr]);

  useEffect(() => {
    if (!dmCall) return;
    let cancelled = false;
    const iv = window.setInterval(async () => {
      if (cancelled) return;
      const mgr = e2eeRef.current;
      if (!mgr) return;
      try {
        await mgr.poll();
        if (!cancelled) setDmSnapshot(mgr.snapshot());
      } catch {
        // ignore transient poll errors during call
      }
    }, 300);
    return () => {
      cancelled = true;
      window.clearInterval(iv);
    };
  }, [dmCall?.callId]);

  useEffect(() => {
    return () => cleanupDmCall();
  }, [cleanupDmCall]);

  const createPeer = useCallback(
    async (handle: string, initiator: boolean): Promise<RTCPeerConnection> => {
      const existing = peerConnsRef.current.get(handle);
      if (existing) return existing;
      const iceServers = await resolveIceServers();
      const pc = new RTCPeerConnection({ iceServers });
      peerConnsRef.current.set(handle, pc);
      const remote = new MediaStream();
      remoteStreamsRef.current.set(handle, remote);
      setVoicePeers((prev) =>
        prev[handle] ? prev : { ...prev, [handle]: { handle, video: false, stream: null } },
      );
      pc.onicecandidate = (ev) => {
        if (ev.candidate && voiceChannelRef.current) {
          sendWs('voice.signal', {
            channel_id: voiceChannelRef.current,
            to: handle,
            data: { type: 'candidate', candidate: ev.candidate.toJSON() },
          });
        }
      };
      pc.ontrack = (ev) => {
        const s = remoteStreamsRef.current.get(handle) ?? new MediaStream();
        if (!s.getTracks().some((tr) => tr.id === ev.track.id)) {
          s.addTrack(ev.track);
        }
        remoteStreamsRef.current.set(handle, s);
        setVoicePeers((prev) => ({
          ...prev,
          [handle]: { ...(prev[handle] ?? { handle, video: false, stream: null }), stream: s },
        }));
      };
      const local = localStreamRef.current;
      const screen = screenStreamRef.current;
      if (local) {
        const sendAudio = voiceProcessorRef.current?.track;
        local.getTracks().forEach((tr) => {
          if (screen && tr.kind === 'video') return;
          if (tr.kind === 'audio') {
            if (sendAudio) pc.addTrack(sendAudio, local);
            return;
          }
          pc.addTrack(tr, local);
        });
      }
      const screenTrack = screen?.getVideoTracks()[0];
      if (screen && screenTrack) {
        pc.addTrack(screenTrack, screen);
      }
      if (initiator) {
        const offer = await pc.createOffer();
        await pc.setLocalDescription(offer);
        if (voiceChannelRef.current) {
          sendWs('voice.signal', {
            channel_id: voiceChannelRef.current,
            to: handle,
            data: { type: 'offer', sdp: pc.localDescription?.sdp ?? offer.sdp },
          });
        }
      }
      return pc;
    },
    [resolveIceServers, sendWs],
  );

  const handleVoiceSignal = useCallback(
    async (from: string, data: any) => {
      if (!from || !data || !data.type || !voiceChannelRef.current) return;
      if (data.type === 'offer') {
        const old = peerConnsRef.current.get(from);
        if (old) {
          old.onicecandidate = null;
          old.ontrack = null;
          old.close();
          peerConnsRef.current.delete(from);
        }
        pendingCandidatesRef.current.set(from, []);
        const pc = await createPeer(from, false);
        await pc.setRemoteDescription({ type: 'offer', sdp: data.sdp });
        const pending = pendingCandidatesRef.current.get(from) ?? [];
        for (const c of pending) await pc.addIceCandidate(c).catch(() => {});
        pendingCandidatesRef.current.delete(from);
        const answer = await pc.createAnswer();
        await pc.setLocalDescription(answer);
        if (voiceChannelRef.current) {
          sendWs('voice.signal', {
            channel_id: voiceChannelRef.current,
            to: from,
            data: { type: 'answer', sdp: pc.localDescription?.sdp ?? answer.sdp },
          });
        }
      } else if (data.type === 'answer') {
        const pc = peerConnsRef.current.get(from);
        if (!pc) return;
        await pc.setRemoteDescription({ type: 'answer', sdp: data.sdp });
        const pending = pendingCandidatesRef.current.get(from) ?? [];
        for (const c of pending) await pc.addIceCandidate(c).catch(() => {});
        pendingCandidatesRef.current.delete(from);
      } else if (data.type === 'candidate' && data.candidate) {
        const pc = peerConnsRef.current.get(from);
        if (pc && pc.remoteDescription) {
          await pc.addIceCandidate(data.candidate).catch(() => {});
        } else {
          const arr = pendingCandidatesRef.current.get(from) ?? [];
          arr.push(data.candidate);
          pendingCandidatesRef.current.set(from, arr);
        }
      }
    },
    [createPeer, sendWs],
  );

  const refreshMediaDevices = useCallback(async () => {
    if (!navigator.mediaDevices?.enumerateDevices) return;
    try {
      const list = await navigator.mediaDevices.enumerateDevices();
      const map = (kind: MediaDeviceKind) =>
        list.filter((d) => d.kind === kind).map((d) => ({ id: d.deviceId, label: d.label }));
      setVoiceDevices({ mics: map('audioinput'), cams: map('videoinput'), speakers: map('audiooutput') });
    } catch {
      // ignore enumeration failures
    }
  }, []);

  useEffect(() => {
    refreshMediaDevices();
    const md = navigator.mediaDevices;
    if (!md?.addEventListener) return;
    md.addEventListener('devicechange', refreshMediaDevices);
    return () => md.removeEventListener('devicechange', refreshMediaDevices);
  }, [refreshMediaDevices]);

  const joinVoice = useCallback(
    async (channelId: string, video: boolean) => {
      if (!gatewayReadyRef.current) {
        showToast(tr('Not connected to the gateway'));
        return;
      }
      if (voiceChannelRef.current) {
        leaveVoice();
      }
      setVoiceJoining(true);
      getVoiceAudioContext();
      warmVoiceAudioContext();
      void resolveIceServers();
      try {
        if (!navigator.mediaDevices?.getUserMedia) {
          throw new Error('getUserMedia is not available in this browser');
        }
        const constraints: MediaStreamConstraints = {
          audio: audioConstraints(selectedMic || undefined),
          video: video ? (selectedCam ? { deviceId: { ideal: selectedCam } } : true) : false,
        };
        const stream = await navigator.mediaDevices.getUserMedia(constraints);
        localStreamRef.current = stream;
        voiceProcessorRef.current?.dispose();
        voiceProcessorRef.current = null;
        const rawAudio = stream.getAudioTracks()[0];
        if (rawAudio) {
          voiceProcessorRef.current = await createProcessedVoiceAudio(rawAudio, noiseModeRef.current);
        }
        setLocalStream(stream);
        setVoiceMuted(false);
        voiceMutedRef.current = false;
        pttHeldRef.current = false;
        setPttActive(false);
        applyMicEnabled();
        voiceChannelRef.current = channelId;
        voiceJoinedRef.current = false;
        setVoiceChannelId(channelId);
        setVoicePeers({});
        sendWs('voice.join', { channel_id: channelId, video });
        void refreshMediaDevices();
      } catch (err) {
        cleanupVoiceLocal();
        showToast(tr('Could not access microphone/camera: ') + (err instanceof Error ? err.message : String(err)));
      } finally {
        setVoiceJoining(false);
      }
    },
    [applyMicEnabled, audioConstraints, cleanupVoiceLocal, leaveVoice, refreshMediaDevices, resolveIceServers, selectedCam, selectedMic, sendWs, showToast],
  );

  const toggleVoiceMute = useCallback(() => {
    const next = !voiceMutedRef.current;
    voiceMutedRef.current = next;
    setVoiceMuted(next);
    applyMicEnabled();
  }, [applyMicEnabled]);

  const toggleVoiceDeafen = useCallback(() => {
    setVoiceDeafened((prev) => !prev);
  }, []);

  const togglePushToTalk = useCallback(() => {
    const next = !pushToTalkRef.current;
    pushToTalkRef.current = next;
    setPushToTalk(next);
    persistVoiceDevice('linoa.voice.ptt', next ? '1' : '0');
    if (!next) {
      pttHeldRef.current = false;
      setPttActive(false);
    }
    applyMicEnabled();
  }, [applyMicEnabled]);

  const setPttHeld = useCallback(
    (active: boolean) => {
      if (!pushToTalkRef.current) return;
      if (pttHeldRef.current === active) return;
      pttHeldRef.current = active;
      setPttActive(active);
      applyMicEnabled();
    },
    [applyMicEnabled],
  );

  useEffect(() => {
    if (!voiceChannelId || !pushToTalk) return;
    const targetIsEditable = (target: EventTarget | null): boolean => {
      const el = target as HTMLElement | null;
      if (!el) return false;
      return el.tagName === 'INPUT' || el.tagName === 'TEXTAREA' || el.tagName === 'SELECT' || el.isContentEditable;
    };
    const down = (e: KeyboardEvent) => {
      if (e.code !== 'Space' || e.repeat || e.ctrlKey || e.metaKey || e.altKey) return;
      if (targetIsEditable(e.target)) return;
      e.preventDefault();
      setPttHeld(true);
    };
    const up = (e: KeyboardEvent) => {
      if (e.code === 'Space') setPttHeld(false);
    };
    const blur = () => setPttHeld(false);
    window.addEventListener('keydown', down);
    window.addEventListener('keyup', up);
    window.addEventListener('blur', blur);
    return () => {
      window.removeEventListener('keydown', down);
      window.removeEventListener('keyup', up);
      window.removeEventListener('blur', blur);
      setPttHeld(false);
    };
  }, [voiceChannelId, pushToTalk, setPttHeld]);

  const setPeerVolume = useCallback((handle: string, volume: number) => {
    const clamped = Math.max(0, Math.min(1, volume));
    setPeerVolumes((prev) => {
      const next = { ...prev, [handle]: clamped };
      try {
        localStorage.setItem('linoa.voice.volumes', JSON.stringify(next));
      } catch {
        // ignore storage errors
      }
      return next;
    });
  }, []);

  const replaceLocalTrack = useCallback((kind: 'audio' | 'video', newTrack: MediaStreamTrack) => {
    const old = localStreamRef.current;
    const remaining = old ? old.getTracks().filter((t) => t.kind !== kind) : [];
    if (old) {
      old
        .getTracks()
        .filter((t) => t.kind === kind)
        .forEach((t) => {
          old.removeTrack(t);
          t.stop();
        });
    }
    const next = new MediaStream([...remaining, newTrack]);
    localStreamRef.current = next;
    setLocalStream(next);
  }, []);

  const changeMic = useCallback(
    async (deviceId: string) => {
      setSelectedMic(deviceId);
      persistVoiceDevice('linoa.voice.mic', deviceId);
      if (!voiceChannelRef.current) return;
      try {
        warmVoiceAudioContext();
        const stream = await navigator.mediaDevices.getUserMedia({
          audio: audioConstraints(deviceId || undefined),
        });
        const track = stream.getAudioTracks()[0];
        if (!track) return;
        const processor = await createProcessedVoiceAudio(track, noiseModeRef.current);
        track.enabled = !(voiceMutedRef.current || (pushToTalkRef.current && !pttHeldRef.current));
        const oldProcessor = voiceProcessorRef.current;
        voiceProcessorRef.current = processor;
        for (const pc of peerConnsRef.current.values()) {
          const sender = pc.getSenders().find((s) => s.track?.kind === 'audio');
          if (sender) await sender.replaceTrack(processor.track).catch(() => {});
        }
        replaceLocalTrack('audio', track);
        oldProcessor?.dispose();
        void refreshMediaDevices();
      } catch (err) {
        showToast(tr('Could not switch microphone: ') + (err instanceof Error ? err.message : String(err)));
      }
    },
    [audioConstraints, refreshMediaDevices, replaceLocalTrack, showToast],
  );

  const changeCam = useCallback(
    async (deviceId: string) => {
      setSelectedCam(deviceId);
      persistVoiceDevice('linoa.voice.cam', deviceId);
      if (!voiceChannelRef.current) return;
      const old = localStreamRef.current;
      if (!old || old.getVideoTracks().length === 0) return;
      if (screenStreamRef.current) {
        showToast(tr('Stop screen sharing before switching cameras'));
        return;
      }
      try {
        const stream = await navigator.mediaDevices.getUserMedia({
          video: deviceId ? { deviceId: { ideal: deviceId } } : true,
        });
        const track = stream.getVideoTracks()[0];
        if (!track) return;
        for (const pc of peerConnsRef.current.values()) {
          const sender = pc.getSenders().find((s) => s.track?.kind === 'video');
          if (sender) await sender.replaceTrack(track).catch(() => {});
        }
        replaceLocalTrack('video', track);
        void refreshMediaDevices();
      } catch (err) {
        showToast(tr('Could not switch camera: ') + (err instanceof Error ? err.message : String(err)));
      }
    },
    [refreshMediaDevices, replaceLocalTrack, showToast],
  );

  const changeNoiseMode = useCallback(
    (mode: NoiseMode) => {
      noiseModeRef.current = mode;
      setNoiseMode(mode);
      saveNoiseMode(mode);
      if (voiceChannelRef.current) {
        void changeMic(selectedMic);
      } else if (dmCallRef.current && dmLocalStreamRef.current) {
        void changeDmAudio();
      }
    },
    [changeDmAudio, changeMic, selectedMic],
  );

  const changeSpeaker = useCallback((deviceId: string) => {
    setSelectedSpeaker(deviceId);
    persistVoiceDevice('linoa.voice.spk', deviceId);
  }, []);

  // Invite link (/invite/{code}) opened in the browser
  useEffect(() => {
    if (inviteCheckRef.current) return;
    inviteCheckRef.current = true;
    const m = window.location.pathname.match(/^\/invite\/([^/]+)/);
    if (!m) return;
    const code = decodeURIComponent(m[1]);
    const host = window.location.host;
    (async () => {
      try {
        const res = await api.resolveInvite(host, code);
        setInvitePreview(res.community);
        setInvitePrompt({ host, code });
      } catch (err) {
        showToast(err instanceof ApiError ? err.message : tr('Failed to resolve invite'));
      }
    })();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [api]);

  // E2EE (MLS) manager: bootstrap keys, poll mailbox
  useEffect(() => {
    let cancelled = false;
    let iv: number | undefined;
    const mgr = new LinoaE2EE(api, me.handle, session.device.device_id);
    e2eeRef.current = mgr;
    mgr.setCallSignalHandler((signal, conversationId, sender) => {
      dmCallSignalHandlerRef.current(signal, conversationId, sender);
    });
    const refresh = () => {
      if (!cancelled) setDmSnapshot(mgr.snapshot());
    };
    (async () => {
      try {
        await mgr.init();
        if (cancelled) return;
        await mgr.refreshRequests();
        await mgr.flushOutbox();
        await mgr.poll();
        refresh();
        iv = window.setInterval(async () => {
          if (cancelled || e2eeRef.current !== mgr) return;
          try {
            await mgr.flushOutbox();
            await mgr.poll();
            await mgr.refreshRequests();
            refresh();
          } catch {
            // ignore transient poll errors
          }
        }, 3000);
      } catch (err) {
        if (!cancelled) {
          setDmSnapshot({ ...mgr.snapshot(), error: err instanceof Error ? err.message : String(err) });
        }
      }
    })();
    return () => {
      cancelled = true;
      if (iv) window.clearInterval(iv);
      if (e2eeRef.current === mgr) e2eeRef.current = null;
    };
  }, [api, me.handle, session.device.device_id]);

  // Gateway connection
  useEffect(() => {
    aliveRef.current = true;
    let ws: WebSocket | null = null;
    let heartbeatTimer: number | undefined;

    const stopHeartbeat = () => {
      if (heartbeatTimer !== undefined) {
        window.clearInterval(heartbeatTimer);
        heartbeatTimer = undefined;
      }
    };
    const startHeartbeat = (intervalMs: number) => {
      stopHeartbeat();
      const ms = Math.max(10000, Math.min(25000, intervalMs > 0 ? Math.floor(intervalMs * 0.8) : 20000));
      heartbeatTimer = window.setInterval(() => {
        if (ws && ws.readyState === WebSocket.OPEN) {
          ws.send(JSON.stringify({ op: 'heartbeat', d: {} }));
        }
      }, ms);
    };
    const rejoinVoiceAfterReconnect = () => {
      const ch = voiceChannelRef.current;
      if (!ch) return;
      // Rebuild peer connections and re-register with the voice room. Media is
      // peer-to-peer, but signaling and participant lists flow through the gateway.
      for (const h of Array.from(peerConnsRef.current.keys())) closePeer(h);
      pendingCandidatesRef.current.clear();
      remoteStreamsRef.current.clear();
      setVoicePeers((prev) => {
        const next: Record<string, VoicePeerState> = {};
        for (const [h, p] of Object.entries(prev)) next[h] = { ...p, stream: null };
        return next;
      });
      voiceJoinedRef.current = false;
      sendWs('voice.join', {
        channel_id: ch,
        video: (localStreamRef.current?.getVideoTracks().length ?? 0) > 0,
      });
    };

    const connect = () => {
      if (!aliveRef.current) return;
      setConnection('connecting');
      gatewayReadyRef.current = false;
      subscribedCommunitiesRef.current = new Set();
      subscribedChannelsRef.current = new Set();
      ws = new WebSocket(api.gatewayUrl());
      wsRef.current = ws;

      ws.onmessage = (raw) => {
        let frame: any;
        try {
          frame = JSON.parse(raw.data);
        } catch {
          return;
        }
        const op = frame.op;
        const d = frame.d ?? {};
        if (op === 'hello') {
          startHeartbeat(Number(d.heartbeat_interval_ms) || 30000);
          sendWs('identify', { token: api.accessToken, device_id: session.device.device_id });
        } else if (op === 'ready') {
          setConnection('online');
          gatewayReadyRef.current = true;
          subscribedCommunitiesRef.current = new Set();
          communitiesRef.current.forEach((c) => {
            subscribedCommunitiesRef.current.add(c.community_id);
            sendWs('subscribe', { community_id: c.community_id, since_seq: c.latest_seq });
          });
          syncChannelSubscriptions(communityRef.current?.channels ?? []);
          const openChannel = selectedChannelRef.current;
          if (openChannel && selectedChannelRef.current) {
            const evs = eventsRef.current[openChannel] ?? [];
            const maxSeq = evs.reduce((m, ev) => Math.max(m, ev.seq), 0);
            sendWs('subscribe_channel', maxSeq > 0 ? { channel_id: openChannel, since_seq: maxSeq } : { channel_id: openChannel });
          }
          rejoinVoiceAfterReconnect();
        } else if (op === 'presence') {
          const handle = d.handle as string | undefined;
          if (!handle) return;
          const presence = (d.presence as string) || 'offline';
          const statusText = (d.status_text as string) || '';
          const statusEmoji = (d.status_emoji as string) || '';
          setMembers((prev) =>
            prev.map((m) =>
              m.user.handle === handle
                ? {
                    ...m,
                    user: {
                      ...m.user,
                      profile: {
                        ...m.user.profile,
                        presence,
                        status_text: statusText,
                        status_emoji: statusEmoji,
                      },
                    },
                  }
                : m,
            ),
          );
          if (handle === meHandleRef.current) {
            setMe((prev) => ({
              ...prev,
              status_text: statusText,
              status_emoji: statusEmoji,
            }));
          }
        } else if (op === 'event') {
          const item = d.event;
          if (!item || item.type === 'redacted') return;
          const ev = item as LinoaEvent;
          if (ev.type === 'message.created' && ev.channel_id) {
            const mine = ev.actor === meHandleRef.current;
            const channelId = ev.channel_id;
            const viewingChannel = selectedChannelRef.current === channelId && !dmViewRef.current;
            const windowVisible = !document.hidden && document.visibilityState === 'visible';
            const payload = (ev.payload ?? {}) as NotifyPayload & { content?: string };
            if (!mine && ev.community_id === selectedCommunityRef.current && (!viewingChannel || !windowVisible)) {
              setUnreadByChannel((prev) => ({ ...prev, [channelId]: (prev[channelId] ?? 0) + 1 }));
            }
            if (viewingChannel && windowVisible) {
              api.setRead(channelId, ev.seq).catch(() => {});
            }
            const myRoles =
              membersRef.current.find((m) => m.user.handle === meHandleRef.current)?.roles ?? [];
            const notifyPrefs = loadNotifyPrefs(session.serverUrl, meHandleRef.current);
            const baseShouldNotify = !windowVisible || !viewingChannel;
            const notifyAllowed = shouldNotifyChannelMessage(
              notifyPrefs,
              ev.community_id,
              channelId,
              payload,
              meHandleRef.current,
              myRoles,
            );
            const shouldNotify = baseShouldNotify && notifyAllowed;
            if (!mine && shouldNotify) {
              playNotificationSound();
            }
            if (!mine && shouldNotify && typeof Notification !== 'undefined' && Notification.permission === 'granted') {
              const member = membersRef.current.find((m) => m.user.handle === ev.actor);
              const whName = (payload as { webhook?: { name?: string } }).webhook?.name;
              const senderName = whName || member?.user.profile.display_name || ev.actor;
              const ch = communityRef.current?.community_id === ev.community_id
                ? communityRef.current.channels.find((c) => c.channel_id === channelId)
                : undefined;
              const content = String(payload.content ?? '');
              const body = content || tr('Attachment');
              const title = ch ? `${senderName} · #${ch.name}` : senderName;
              try {
                const notification = new Notification(title, {
                  body: body.length > 240 ? `${body.slice(0, 239)}…` : body,
                  icon: '/icons/icon-192.png',
                  badge: '/icons/icon-192.png',
                  tag: `linoa-${ev.community_id}-${channelId}`,
                });
                notification.onclick = () => {
                  window.focus();
                  if (ev.community_id === selectedCommunityRef.current) {
                    setDmView(false);
                    setMobileChatOpen(true);
                    selectChannelRef.current(channelId).catch(() => {});
                  }
                  notification.close();
                };
              } catch {
                // Notifications can fail in some embedded browsers.
              }
            }
          }
          if (ev.type === 'community.deleted') {
            if (ev.community_id === selectedCommunityRef.current) {
              selectedCommunityRef.current = null;
              selectedChannelRef.current = null;
              setSelectedCommunityId(null);
              setSelectedChannelId(null);
              setCommunity(null);
              setMembers([]);
              setCommunityAssets({ emojis: [], stickers: [] });
              clearChannelSubscriptions();
              showToast(tr('This community was deleted'));
            }
            api
              .listCommunities()
              .then((res) => {
                communitiesRef.current = res.communities;
                setCommunities(res.communities);
              })
              .catch(() => {});
            return;
          }
          const isContent =
            ev.type.startsWith('message.') || ev.type.startsWith('reaction.') || ev.type.startsWith('x-linoa-pins.');
          if (isContent && ev.channel_id) {
            setEventsByChannel((cur) => {
              if (!cur[ev.channel_id as string]) return cur;
              const next = { ...cur, [ev.channel_id as string]: mergeEvents(cur[ev.channel_id as string], [ev]) };
              eventsRef.current = next;
              return next;
            });
          } else if (ev.community_id === selectedCommunityRef.current) {
            if (ev.type.startsWith('x-linoa-assets.')) {
              void refreshCommunityAssets(ev.community_id);
            }
            if (!isContent) {
              api
                .getCommunity(ev.community_id)
                .then(async (res) => {
                  if (selectedCommunityRef.current !== ev.community_id) return;
                  setCommunity(res.community);
                  if (res.membership) {
                    const mres = await api.listMembers(ev.community_id);
                    setMembers(mres.members);
                    syncChannelSubscriptions(res.community.channels);
                  }
                  const openChannel = selectedChannelRef.current;
                  if (openChannel && !res.community.channels.some((c) => c.channel_id === openChannel)) {
                    if (voiceChannelRef.current === openChannel) {
                      sendWs('voice.leave', { channel_id: openChannel });
                      cleanupVoiceLocal();
                    }
                    sendWs('unsubscribe_channel', { channel_id: openChannel });
                    selectedChannelRef.current = null;
                    setSelectedChannelId(null);
                    const first = [...res.community.channels].sort((a, b) => a.position - b.position)[0];
                    if (first) selectChannelRef.current(first.channel_id).catch(() => {});
                  }
                })
                .catch(() => {});
            }
          }
        } else if (op === 'voice.joined') {
          const chId = d.channel_id as string;
          if (voiceChannelRef.current !== chId) return;
          voiceJoinedRef.current = true;
          const peers = (Array.isArray(d.peers) ? d.peers : []) as { handle: string; video?: boolean }[];
          const presentPeers = new Set(peers.map((p) => p.handle));
          for (const h of Array.from(peerConnsRef.current.keys())) {
            if (!presentPeers.has(h)) closePeer(h);
          }
          setVoicePeers(() => {
            const next: Record<string, VoicePeerState> = {};
            for (const p of peers) {
              next[p.handle] = {
                handle: p.handle,
                video: !!p.video,
                stream: remoteStreamsRef.current.get(p.handle) ?? null,
              };
            }
            return next;
          });
          peers.forEach((p) => {
            createPeer(p.handle, true).catch(() => {});
          });
        } else if (op === 'voice.peer_joined') {
          const peer = d.peer as { handle?: string; video?: boolean } | undefined;
          if (!peer?.handle) return;
          const h = peer.handle;
          setVoicePeers((prev) =>
            prev[h]
              ? { ...prev, [h]: { ...prev[h], video: !!peer.video } }
              : { ...prev, [h]: { handle: h, video: !!peer.video, stream: null } },
          );
        } else if (op === 'voice.peer_left') {
          const h = d.handle as string;
          if (!h) return;
          closePeer(h);
          setVoicePeers((prev) => {
            const next = { ...prev };
            delete next[h];
            return next;
          });
        } else if (op === 'voice.signal') {
          handleVoiceSignal(d.from as string, d.data).catch(() => {});
        } else if (op === 'voice.left') {
          cleanupVoiceLocal();
        } else if (op === 'typing') {
          const channelId = d.channel_id as string;
          if (!channelId) return;
          setTyping((prev) => ({ ...prev, [channelId]: { actor: d.actor, expiresAt: Date.parse(d.expires_at) || Date.now() + 6000 } }));
        } else if (op === 'error') {
          if (d.code === 'replay_too_large') {
            showToast(tr('Too many missed events — refreshing history'));
          }
          const errCh = d.channel_id as string | undefined;
          if (errCh && voiceChannelRef.current === errCh) {
            if (!voiceJoinedRef.current) cleanupVoiceLocal();
            showToast(tr('Voice error: {message}', { message: d.message || d.code }));
          }
        }
      };

      ws.onclose = () => {
        stopHeartbeat();
        if (!aliveRef.current) return;
        gatewayReadyRef.current = false;
        setConnection('offline');
        // Keep the active call and peer connections alive through a transient
        // gateway drop; rejoin the signaling room once reconnected.
        reconnectRef.current = window.setTimeout(connect, 2000);
      };
      ws.onerror = () => {
        try {
          ws?.close();
        } catch {
          // ignore
        }
      };
    };

    connect();
    return () => {
      aliveRef.current = false;
      stopHeartbeat();
      cleanupVoiceLocal();
      if (reconnectRef.current) window.clearTimeout(reconnectRef.current);
      try {
        ws?.close();
      } catch {
        // ignore
      }
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [api]);

  const addEvent = useCallback((channelId: string, ev: LinoaEvent) => {
    setEventsByChannel((cur) => {
      if (!cur[channelId]) return cur;
      const next = { ...cur, [channelId]: mergeEvents(cur[channelId], [ev]) };
      eventsRef.current = next;
      return next;
    });
  }, []);

  const signActorEvent = useCallback(
    async (type: string, channelId: string, payload: unknown): Promise<ActorSignature | null> => {
      if (api.actorSignatureDisabled) return null;
      const mgr = e2eeRef.current;
      if (!mgr) return null;
      try {
        return await mgr.signActorSignature(type, channelId, payload);
      } catch {
        return null;
      }
    },
    [api],
  );

  const flushOutbox = useCallback(async () => {
    if (flushingOutboxRef.current) return;
    if (typeof navigator !== 'undefined' && !navigator.onLine) return;
    const pending = outboxRef.current;
    if (pending.length === 0) return;
    flushingOutboxRef.current = true;
    try {
      for (const item of pending) {
        try {
          const payload = buildMessagePayload({
            content: item.content,
            replyTo: item.replyTo,
            attachments: item.attachments,
            mentions: item.mentions,
            mentionEveryone: item.mentionEveryone,
            mentionRoles: item.mentionRoles ?? [],
          });
          const actorSignature = await signActorEvent('message.created', item.channelId, payload);
          const res = await api.sendMessage(
            item.channelId,
            item.content,
            item.replyTo,
            item.attachments,
            item.mentions,
            item.mentionEveryone,
            item.mentionRoles ?? [],
            item.idempotencyKey,
            actorSignature,
          );
          setOutbox((prev) => prev.filter((p) => p.id !== item.id));
          addEvent(item.channelId, res.event);
        } catch (err) {
          if (err instanceof ApiError && err.status === 0) break;
          setOutbox((prev) => prev.filter((p) => p.id !== item.id));
          showToast(
            err instanceof ApiError ? `${tr('Failed to send queued message')}: ${err.message}` : tr('Failed to send queued message'),
          );
        }
      }
    } finally {
      flushingOutboxRef.current = false;
    }
  }, [addEvent, api, showToast, signActorEvent, tr]);

  useEffect(() => {
    const onOnline = () => {
      void flushOutbox();
    };
    window.addEventListener('online', onOnline);
    if (typeof navigator === 'undefined' || navigator.onLine) void flushOutbox();
    return () => window.removeEventListener('online', onOnline);
  }, [flushOutbox]);

  useEffect(() => {
    if (connection === 'online') void flushOutbox();
  }, [connection, flushOutbox]);

  useEffect(() => {
    if (connection !== 'online') return;
    const mgr = e2eeRef.current;
    if (!mgr) return;
    void mgr.flushOutbox().then((changed) => {
      if (changed) setDmSnapshot(mgr.snapshot());
    });
  }, [connection]);

  const messages = useMemo(() => {
    if (!selectedChannelId) return [];
    return materialize(eventsByChannel[selectedChannelId] ?? [], members);
  }, [eventsByChannel, selectedChannelId, members]);
  const pendingForChannel = selectedChannelId ? outbox.filter((item) => item.channelId === selectedChannelId) : [];

  const threadMessages = useMemo(() => {
    if (!threadRootId) return [];
    return materialize(threadEvents, members);
  }, [threadEvents, members, threadRootId]);

  const threadCounts = useMemo(() => {
    const map = new Map<string, number>();
    if (!selectedChannelId) return map;
    for (const ev of eventsByChannel[selectedChannelId] ?? []) {
      if (ev.type === 'message.created' && ev.payload?.reply_to) {
        const root = String(ev.payload.reply_to);
        map.set(root, (map.get(root) ?? 0) + 1);
      }
    }
    return map;
  }, [eventsByChannel, selectedChannelId]);

  useEffect(() => {
    const el = scrollRef.current;
    if (el) el.scrollTop = el.scrollHeight;
  }, [messages.length, pendingForChannel.length, selectedChannelId, dmSnapshot, dmSelectedId]);

  const channelEventCount = selectedChannelId ? (eventsByChannel[selectedChannelId]?.length ?? 0) : 0;
  useEffect(() => {
    if (!threadRootId || !selectedChannelId) {
      setThreadEvents([]);
      return;
    }
    let cancelled = false;
    setThreadLoading(true);
    api
      .getThread(threadRootId)
      .then((res) => {
        if (!cancelled) setThreadEvents(res.events ?? []);
      })
      .catch((err) => {
        if (cancelled) return;
        showToast(err instanceof ApiError ? err.message : tr('Failed to load thread'));
        setThreadEvents([]);
      })
      .finally(() => {
        if (!cancelled) setThreadLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, [api, selectedChannelId, threadRootId, channelEventCount, showToast, tr]);

  const messageMap = useMemo(() => {
    const map = new Map<string, MessageView>();
    for (const m of messages) map.set(m.id, m);
    return map;
  }, [messages]);
  const replyPreview = replyToId ? messageMap.get(replyToId) ?? null : null;

  const selectedChannel = community?.channels.find((c) => c.channel_id === selectedChannelId) ?? null;
  const isOwner = community?.owner === me.handle;
  const canManageChannels = !!community && (isOwner || (community.permissions ?? []).includes('manage_channels'));
  const canManageMessages = !!community && (isOwner || (community.permissions ?? []).includes('manage_messages'));
  const canMentionEveryone = isOwner || (community?.permissions ?? []).includes('mention_everyone');
  const canMentionRoles = isOwner || (community?.permissions ?? []).includes('manage_roles');
  const commandCandidates =
    commandState && !mentionState && selectedChannel
      ? botCommands
          .filter((c) => c.name.startsWith(commandState.query) || (commandState.query.length > 0 && c.name.includes(commandState.query)))
          .slice(0, 8)
      : [];
  const mentionCandidates: MentionCandidate[] = [];
  if (mentionState && selectedChannel) {
    const q = mentionState.query.toLowerCase();
    for (const m of members) {
      const localpart = m.user.handle.split('@')[0];
      const displayName = m.user.profile.display_name || localpart;
      if (
        q === '' ||
        localpart.toLowerCase().includes(q) ||
        displayName.toLowerCase().includes(q) ||
        m.user.handle.toLowerCase().includes(q)
      ) {
        mentionCandidates.push({ kind: 'user', key: m.user.handle, localpart, handle: m.user.handle, displayName });
        if (mentionCandidates.length >= 8) break;
      }
    }
    if (community && mentionCandidates.length < 8) {
      for (const role of community.roles) {
        if (role.role_id === community.everyone_role_id) continue;
        if (!role.mentionable && !canMentionRoles) continue;
        if (q === '' || role.name.toLowerCase().includes(q)) {
          mentionCandidates.push({ kind: 'role', key: role.role_id, id: role.role_id, name: role.name, color: role.color });
          if (mentionCandidates.length >= 8) break;
        }
      }
    }
    if (canMentionEveryone && mentionCandidates.length < 8 && ('everyone'.includes(q) || q === '')) {
      mentionCandidates.push({ kind: 'everyone', key: '__everyone__' });
    }
  }
  const canOpenCommunitySettings =
    !!community &&
    (isOwner ||
      ['manage_community', 'manage_roles', 'moderate_members', 'manage_join_requests', 'create_invites'].some((perm) =>
        (community.permissions ?? []).includes(perm),
      ));

  function jumpToMessage(id: string) {
    const el = document.getElementById(`msg-${id}`);
    if (!el) {
      showToast(tr('Original message is not loaded'));
      return;
    }
    el.scrollIntoView({ behavior: 'smooth', block: 'center' });
    el.classList.remove('msg-highlight');
    window.setTimeout(() => el.classList.add('msg-highlight'), 10);
    window.setTimeout(() => el.classList.remove('msg-highlight'), 1600);
  }

  async function openSearchResult(result: SearchResult) {
    setSearchOpen(false);
    setMobileChatOpen(true);
    await selectChannel(result.channel_id, 200);
    window.setTimeout(() => jumpToMessage(result.event_id), 250);
  }

  async function openReportedMessage(channelId: string, eventId: string) {
    setCommunitySettingsOpen(false);
    setDmView(false);
    setMobileChatOpen(true);
    await selectChannel(channelId, 200);
    window.setTimeout(() => jumpToMessage(eventId), 300);
  }

  function openThread(msg: MessageView) {
    const channelId = selectedChannelRef.current;
    setThreadRootId(msg.id);
    setThreadEvents([]);
    setThreadDraft(channelId ? readDraft(`thread:${channelId}:${msg.id}`) : '');
    setThreadMuted(loadNotifyPrefs(session.serverUrl, me.handle).threads[msg.id] === 'none');
  }

  function toggleThreadMute() {
    const rootId = threadRootId;
    if (!rootId) return;
    const prefs = loadNotifyPrefs(session.serverUrl, me.handle);
    const threads = { ...prefs.threads };
    if (threads[rootId] === 'none') delete threads[rootId];
    else threads[rootId] = 'none';
    const next = { ...prefs, threads };
    saveNotifyPrefs(session.serverUrl, me.handle, next);
    const muted = threads[rootId] === 'none';
    setThreadMuted(muted);
    void api.setNotificationPrefs(next).catch(() => {
      showToast(tr('Failed to save notification preferences on the server'));
    });
    showToast(muted ? tr('Thread muted') : tr('Thread unmuted'));
  }

  async function sendThreadReply(e: React.FormEvent) {
    e.preventDefault();
    const content = threadDraft.trim();
    const channelId = selectedChannelRef.current;
    const rootId = threadRootId;
    if (!content || !channelId || !rootId || threadSending) return;
    setThreadSending(true);
    try {
      const idempotencyKey =
        typeof crypto !== 'undefined' && 'randomUUID' in crypto
          ? crypto.randomUUID().replace(/-/g, '')
          : Array.from({ length: 32 }, () => Math.floor(Math.random() * 36).toString(36)).join('');
      const replyMentions = detectMentions(content, members);
      const replyPayload = buildMessagePayload({
        content,
        replyTo: rootId,
        attachments: [],
        mentions: replyMentions,
        mentionEveryone: false,
        mentionRoles: [],
      });
      const replySig = await signActorEvent('message.created', channelId, replyPayload);
      const res = await api.sendMessage(
        channelId,
        content,
        rootId,
        [],
        replyMentions,
        false,
        [],
        idempotencyKey,
        replySig,
      );
      addEvent(channelId, res.event);
      setThreadEvents((prev) => {
        if (prev.some((ev) => ev.event_id === res.event.event_id)) return prev;
        return [...prev, res.event].sort((a, b) => a.seq - b.seq);
      });
      setThreadDraft('');
      persistDraft(`thread:${channelId}:${rootId}`, '');
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to send reply'));
    } finally {
      setThreadSending(false);
    }
  }

  async function openPinnedMessage(pin: PinnedMessage) {
    setPinnedOpen(false);
    setMobileChatOpen(true);
    await selectChannel(pin.channel_id, 200);
    window.setTimeout(() => jumpToMessage(pin.event_id), 250);
  }

  function openBookmark(bookmark: BookmarkView) {
    setBookmarksOpen(false);
    if (bookmark.community_id !== selectedCommunityRef.current) {
      pendingBookmarkRef.current = {
        communityId: bookmark.community_id,
        channelId: bookmark.channel_id,
        eventId: bookmark.event_id,
      };
      selectCommunity(bookmark.community_id);
      return;
    }
    setDmView(false);
    setMobileChatOpen(true);
    void selectChannel(bookmark.channel_id, 200).then(() => {
      window.setTimeout(() => jumpToMessage(bookmark.event_id), 300);
    });
  }

  async function onToggleBookmark(id: string, bookmark: boolean) {
    try {
      if (bookmark) await api.bookmarkMessage(id);
      else await api.unbookmarkMessage(id);
      setBookmarkedIds((prev) => {
        const next = new Set(prev);
        if (bookmark) next.add(id);
        else next.delete(id);
        return next;
      });
      showToast(bookmark ? tr('Message saved') : tr('Removed from saved messages'));
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to update saved messages'));
    }
  }

  function startReply(msg: MessageView) {
    setReplyToId(msg.id);
    window.requestAnimationFrame(() => draftInputRef.current?.focus());
  }

  async function sendMessage(e: React.FormEvent) {
    e.preventDefault();
    if (!selectedChannelId || (!draft.trim() && pendingAttachments.length === 0) || sending || uploading) return;
    const content = draft;
    const attachments = pendingAttachments;
    const replyTo = replyToId;
    const channelId = selectedChannelId;
    const mentions = detectMentions(content, members);
    const mentionRoleIds = (community?.roles ?? [])
      .filter((r) => r.role_id !== community?.everyone_role_id && (r.mentionable || canMentionRoles) && content.includes(`@${r.name}`))
      .map((r) => r.role_id);
    const canMentionEveryone = isOwner || (community?.permissions ?? []).includes('mention_everyone');
    const mentionEveryone = canMentionEveryone && /(^|\s)@everyone\b/i.test(content);
    const idempotencyKey =
      typeof crypto !== 'undefined' && 'randomUUID' in crypto
        ? crypto.randomUUID().replace(/-/g, '')
        : Array.from({ length: 32 }, () => Math.floor(Math.random() * 36).toString(36)).join('');
    setSending(true);
    try {
      const payload = buildMessagePayload({
        content,
        replyTo,
        attachments,
        mentions,
        mentionEveryone,
        mentionRoles: mentionRoleIds,
      });
      const actorSignature = await signActorEvent('message.created', channelId, payload);
      const res = await api.sendMessage(
        channelId,
        content,
        replyTo,
        attachments,
        mentions,
        mentionEveryone,
        mentionRoleIds,
        idempotencyKey,
        actorSignature,
      );
      addEvent(channelId, res.event);
      api.setRead(channelId, res.event.seq).catch(() => {});
      setDraft('');
      setCommandState(null);
      persistDraft(`channel:${channelId}`, '');
      setPendingAttachments([]);
      setReplyToId(null);
      setStickerPickerOpen(false);
      setMentionState(null);
      setTyping((prev) => {
        const next = { ...prev };
        delete next[channelId];
        return next;
      });
    } catch (err) {
      const networkError =
        (typeof navigator !== 'undefined' && !navigator.onLine) || (err instanceof ApiError && err.status === 0);
      if (networkError) {
        const item: OutboxItem = {
          id: idempotencyKey,
          channelId,
          content,
          replyTo,
          attachments,
          mentions,
          mentionEveryone,
          mentionRoles: mentionRoleIds,
          createdAt: new Date().toISOString(),
          idempotencyKey,
        };
        setOutbox((prev) => [...prev, item]);
        setDraft('');
        persistDraft(`channel:${channelId}`, '');
        setPendingAttachments([]);
        setReplyToId(null);
        setMentionState(null);
        showToast(tr('Offline — message queued and will be sent when connected'));
      } else {
        showToast(err instanceof ApiError ? err.message : tr('Failed to send message'));
      }
    } finally {
      setSending(false);
    }
  }

  async function scheduleFromComposer(scheduledFor: string) {
    if (!selectedChannelId || !community) return;
    const channelId = selectedChannelId;
    const content = draft;
    const attachments = pendingAttachments;
    const replyTo = replyToId;
    const mentions = detectMentions(content, members);
    const mentionRoleIds = (community.roles ?? [])
      .filter((r) => r.role_id !== community.everyone_role_id && (r.mentionable || canMentionRoles) && content.includes(`@${r.name}`))
      .map((r) => r.role_id);
    const canMentionEveryone = isOwner || (community.permissions ?? []).includes('mention_everyone');
    const mentionEveryone = canMentionEveryone && /(^|\s)@everyone\b/i.test(content);
    await api.scheduleMessage(channelId, {
      content,
      reply_to: replyTo,
      attachments,
      mentions,
      mention_roles: mentionRoleIds,
      mention_everyone: mentionEveryone,
      scheduled_for: scheduledFor,
    });
    setDraft('');
    setCommandState(null);
    persistDraft(`channel:${channelId}`, '');
    setPendingAttachments([]);
    setReplyToId(null);
    setStickerPickerOpen(false);
    setMentionState(null);
    setScheduleOpen(false);
    showToast(tr('Message scheduled'));
  }

  async function sendSticker(asset: CustomAsset) {
    if (!selectedChannelId || sending || uploading) return;
    const content = `:${asset.name}:`;
    const channelId = selectedChannelId;
    const replyTo = replyToId;
    const idempotencyKey =
      typeof crypto !== 'undefined' && 'randomUUID' in crypto
        ? crypto.randomUUID().replace(/-/g, '')
        : Array.from({ length: 32 }, () => Math.floor(Math.random() * 36).toString(36)).join('');
    setSending(true);
    try {
      const payload = buildMessagePayload({
        content,
        replyTo,
        attachments: [],
        mentions: [],
        mentionEveryone: false,
        mentionRoles: [],
      });
      const actorSignature = await signActorEvent('message.created', channelId, payload);
      const res = await api.sendMessage(channelId, content, replyTo, [], [], false, [], idempotencyKey, actorSignature);
      addEvent(channelId, res.event);
      api.setRead(channelId, res.event.seq).catch(() => {});
      setReplyToId(null);
      setStickerPickerOpen(false);
    } catch (err) {
      const networkError =
        (typeof navigator !== 'undefined' && !navigator.onLine) || (err instanceof ApiError && err.status === 0);
      if (networkError) {
        const item: OutboxItem = {
          id: idempotencyKey,
          channelId,
          content,
          replyTo,
          attachments: [],
          mentions: [],
          mentionEveryone: false,
          mentionRoles: [],
          createdAt: new Date().toISOString(),
          idempotencyKey,
        };
        setOutbox((prev) => [...prev, item]);
        setReplyToId(null);
        setStickerPickerOpen(false);
        showToast(tr('Offline — message queued and will be sent when connected'));
      } else {
        showToast(err instanceof ApiError ? err.message : tr('Failed to send sticker'));
      }
    } finally {
      setSending(false);
    }
  }

  function insertCustomEmoji(asset: CustomAsset) {
    const token = `:${asset.name}:`;
    const sep = draft && !/\s$/.test(draft) ? ' ' : '';
    onDraftChange(`${draft}${sep}${token} `);
    setStickerPickerOpen(false);
    window.requestAnimationFrame(() => draftInputRef.current?.focus());
  }

  async function onPickFiles(e: React.ChangeEvent<HTMLInputElement>) {
    const files = Array.from(e.target.files ?? []);
    e.target.value = '';
    if (files.length === 0) return;
    setUploading(true);
    try {
      const room = Math.max(0, 10 - pendingAttachments.length);
      for (const file of files.slice(0, room)) {
        const ref = await api.uploadAttachment(file);
        setPendingAttachments((prev) => (prev.length < 10 ? [...prev, ref] : prev));
      }
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to upload file'));
    } finally {
      setUploading(false);
    }
  }

  function removePendingAttachment(id: string) {
    setPendingAttachments((prev) => prev.filter((a) => a.attachment_id !== id));
  }

  async function downloadAttachment(id: string, filename: string) {
    try {
      const blob = await api.downloadAttachment(id);
      const url = URL.createObjectURL(blob);
      const a = document.createElement('a');
      a.href = url;
      a.download = filename;
      document.body.appendChild(a);
      a.click();
      a.remove();
      window.setTimeout(() => URL.revokeObjectURL(url), 1000);
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to download attachment'));
    }
  }

  async function forwardMessageTo(targetCommunityId: string, targetChannelId: string, msg: MessageView) {
    if (!targetCommunityId || !targetChannelId) return;
    const attachments: AttachmentRef[] = [];
    for (const att of msg.attachments) {
      const blob = await api.downloadAttachment(att.attachment_id);
      const file = new File([blob], att.filename, { type: att.content_type });
      attachments.push(await api.uploadAttachment(file));
    }
    const originChannel = communityRef.current?.channels.find((c) => c.channel_id === selectedChannelRef.current);
    const baseOrigin: ForwardedFrom = msg.forwardedFrom ?? {
      event_id: msg.id,
      author: msg.actor,
      display_name: (msg.displayName || msg.actor).trim(),
      channel_name: originChannel?.name,
      community_name: communityRef.current?.name,
      created_at: msg.createdAt,
    };
    const forwardedFrom: ForwardedFrom = {
      event_id: baseOrigin.event_id.trim(),
      author: baseOrigin.author.trim(),
      display_name: (baseOrigin.display_name || baseOrigin.author).trim(),
      ...(baseOrigin.channel_name?.trim() ? { channel_name: baseOrigin.channel_name.trim() } : {}),
      ...(baseOrigin.community_name?.trim() ? { community_name: baseOrigin.community_name.trim() } : {}),
      created_at: baseOrigin.created_at.trim(),
    };
    const idempotencyKey =
      typeof crypto !== 'undefined' && 'randomUUID' in crypto
        ? crypto.randomUUID().replace(/-/g, '')
        : Array.from({ length: 32 }, () => Math.floor(Math.random() * 36).toString(36)).join('');
    const payload = buildMessagePayload({
      content: msg.content,
      replyTo: null,
      attachments,
      mentions: [],
      mentionEveryone: false,
      mentionRoles: [],
      forwardedFrom,
    });
    const actorSignature = await signActorEvent('message.created', targetChannelId, payload);
    const res = await api.sendMessage(
      targetChannelId,
      msg.content,
      null,
      attachments,
      [],
      false,
      [],
      idempotencyKey,
      actorSignature,
      forwardedFrom,
    );
    addEvent(targetChannelId, res.event);
    api.setRead(targetChannelId, res.event.seq).catch(() => {});
    showToast(tr('Message forwarded'));
  }

  async function onEditMessage(id: string, content: string) {
    const ch = selectedChannelRef.current;
    try {
      const actorSignature = ch
        ? await signActorEvent('message.edited', ch, { target_event_id: id, content })
        : null;
      const res = await api.editMessage(id, content, actorSignature);
      if (ch) addEvent(ch, res.event);
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to edit message'));
    }
  }

  async function onPinMessage(id: string, pin: boolean) {
    const ch = selectedChannelRef.current;
    if (!ch) return;
    try {
      const res = pin ? await api.pinMessage(id) : await api.unpinMessage(id);
      if (res.event) addEvent(ch, res.event);
      showToast(pin && res.event ? tr('Message pinned') : !pin && res.event ? tr('Message unpinned') : tr('No change'));
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to update pin'));
    }
  }

  async function onDeleteMessage(id: string) {
    const ch = selectedChannelRef.current;
    try {
      const actorSignature = ch
        ? await signActorEvent('message.deleted', ch, { target_event_id: id })
        : null;
      const res = await api.deleteMessage(id, actorSignature);
      if (ch) addEvent(ch, res.event);
      setReplyToId((cur) => (cur === id ? null : cur));
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to delete message'));
    }
  }

  async function onReact(id: string, emoji: string) {
    const ch = selectedChannelRef.current;
    if (!ch) return;
    const evs = eventsRef.current[ch] ?? [];
    let mine = false;
    for (const ev of evs) {
      if ((ev.type === 'reaction.added' || ev.type === 'reaction.removed') && ev.payload?.target_event_id === id && ev.payload?.emoji === emoji && ev.actor === me.handle) {
        mine = ev.type === 'reaction.added';
      }
    }
    try {
      const type = mine ? 'reaction.removed' : 'reaction.added';
      const actorSignature = await signActorEvent(type, ch, { target_event_id: id, emoji });
      const res = mine
        ? await api.removeReaction(id, emoji, actorSignature)
        : await api.addReaction(id, emoji, actorSignature);
      if (res.event) addEvent(ch, res.event);
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to update reaction'));
    }
  }

  function onDraftChange(value: string) {
    setDraft(value);
    if (selectedChannelId) {
      persistDraft(`channel:${selectedChannelId}`, value);
      if (value.trim()) sendWs('typing', { channel_id: selectedChannelId });
    }
  }

  function onDmDraftChange(value: string) {
    setDmDraft(value);
    if (dmSelectedId) persistDraft(`dm:${dmSelectedId}`, value);
  }

  function onThreadDraftChange(value: string) {
    setThreadDraft(value);
    const channelId = selectedChannelRef.current;
    if (channelId && threadRootId) persistDraft(`thread:${channelId}:${threadRootId}`, value);
  }

  function updateMentionState(value: string, caret: number) {
    const before = value.slice(0, caret);
    const at = before.lastIndexOf('@');
    if (at < 0) {
      setMentionState(null);
      return;
    }
    const prevChar = at === 0 ? '' : before[at - 1];
    if (prevChar && !/\s/.test(prevChar)) {
      setMentionState(null);
      return;
    }
    const query = before.slice(at + 1);
    if (!/^[A-Za-z0-9_.@-]*$/.test(query) || query.length > 40) {
      setMentionState(null);
      return;
    }
    setMentionState({ at, end: caret, query });
    setMentionIndex(0);
  }

  function updateCommandState(value: string) {
    const match = /^\/([a-z0-9_-]*)$/.exec(value);
    if (!match || !selectedChannelId) {
      setCommandState(null);
      return;
    }
    setCommandState({ query: match[1] });
    setCommandIndex(0);
  }

  function selectCommandCandidate(cmd: BotCommand) {
    if (!commandState) return;
    const insert = `/${cmd.name} `;
    setCommandState(null);
    setCommandIndex(0);
    setMentionState(null);
    onDraftChange(insert);
    window.requestAnimationFrame(() => {
      const el = draftInputRef.current;
      if (el) {
        el.focus();
        el.setSelectionRange(insert.length, insert.length);
      }
    });
  }

  function onComposerChange(e: React.ChangeEvent<HTMLInputElement>) {
    const value = e.target.value;
    const caret = e.target.selectionStart ?? value.length;
    onDraftChange(value);
    updateMentionState(value, caret);
    updateCommandState(value);
  }

  function selectMentionCandidate(candidate: MentionCandidate) {
    if (!mentionState) return;
    const before = draft.slice(0, mentionState.at);
    const after = draft.slice(mentionState.end);
    const duplicateLocalpart =
      candidate.kind === 'user' && members.filter((m) => m.user.handle.split('@')[0] === candidate.localpart).length > 1;
    const token =
      candidate.kind === 'everyone'
        ? '@everyone'
        : candidate.kind === 'role'
          ? `@${candidate.name}`
          : duplicateLocalpart
            ? `@${candidate.handle}`
            : `@${candidate.localpart}`;
    const insert = `${token} `;
    const next = before + insert + after;
    setMentionState(null);
    setMentionIndex(0);
    onDraftChange(next);
    window.requestAnimationFrame(() => {
      const el = draftInputRef.current;
      if (el) {
        el.focus();
        const pos = (before + insert).length;
        el.setSelectionRange(pos, pos);
      }
    });
  }

  function onComposerKeyDown(e: React.KeyboardEvent<HTMLInputElement>) {
    if (commandState && !mentionState && commandCandidates.length > 0) {
      if (e.key === 'ArrowDown') {
        e.preventDefault();
        setCommandIndex((i) => (i + 1) % commandCandidates.length);
        return;
      }
      if (e.key === 'ArrowUp') {
        e.preventDefault();
        setCommandIndex((i) => (i - 1 + commandCandidates.length) % commandCandidates.length);
        return;
      }
      if (e.key === 'Enter' || e.key === 'Tab') {
        e.preventDefault();
        const chosen = commandCandidates[Math.min(commandIndex, commandCandidates.length - 1)];
        if (chosen) selectCommandCandidate(chosen);
        return;
      }
      if (e.key === 'Escape') {
        e.preventDefault();
        setCommandState(null);
        return;
      }
    }
    if (!mentionState) return;
    if (mentionCandidates.length === 0) {
      if (e.key === 'Escape') setMentionState(null);
      return;
    }
    if (e.key === 'ArrowDown') {
      e.preventDefault();
      setMentionIndex((i) => (i + 1) % mentionCandidates.length);
    } else if (e.key === 'ArrowUp') {
      e.preventDefault();
      setMentionIndex((i) => (i - 1 + mentionCandidates.length) % mentionCandidates.length);
    } else if (e.key === 'Enter' || e.key === 'Tab') {
      e.preventDefault();
      const chosen = mentionCandidates[Math.min(mentionIndex, mentionCandidates.length - 1)];
      if (chosen) selectMentionCandidate(chosen);
    } else if (e.key === 'Escape') {
      e.preventDefault();
      setMentionState(null);
    }
  }

  async function openDiscover() {
    setDiscoverOpen(true);
    setDiscoverLoading(true);
    try {
      const res = await api.discoverCommunities();
      setDiscoverList(res.communities);
    } catch (err) {
      setDiscoverList([]);
      showToast(err instanceof ApiError ? err.message : tr('Failed to load directory'));
    } finally {
      setDiscoverLoading(false);
    }
  }

  async function joinCommunity(id: string, inviteCodeValue?: string) {
    try {
      const res = await api.joinCommunity(id, inviteCodeValue);
      if (res.status === 'pending') {
        setDiscoverOpen(false);
        showToast(tr('Join request sent — waiting for approval'));
        return;
      }
      setDiscoverOpen(false);
      await refreshCommunities();
      selectCommunity(id);
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to join community'));
    }
  }

  async function joinByHandle() {
    const raw = handleInput.trim();
    if (!raw || handleBusy) return;
    setHandleBusy(true);
    try {
      const res = await api.resolveCommunity(raw);
      if (res.joined) {
        setDiscoverOpen(false);
        await refreshCommunities();
        selectCommunity(res.community.community_id);
        setHandleInput('');
        return;
      }
      await joinCommunity(res.community.community_id);
      setHandleInput('');
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to resolve community'));
    } finally {
      setHandleBusy(false);
    }
  }

  async function joinWithInvite() {
    const raw = inviteCode.trim();
    if (!raw || inviteBusy) return;
    setInviteBusy(true);
    try {
      let code = raw;
      let host = me.handle.split('@').slice(1).join('@');
      try {
        if (raw.startsWith('linoa://')) {
          const parsed = new URL(raw);
          const h = parsed.searchParams.get('host');
          const c = parsed.searchParams.get('code');
          if (h && c) {
            host = h;
            code = c;
          }
        } else {
          const parsed = new URL(raw);
          const m = parsed.pathname.match(/\/invite\/([^/]+)/);
          if (m) {
            code = decodeURIComponent(m[1]);
            if (parsed.host) host = parsed.host;
          }
        }
      } catch {
        // not a URL; treat as raw code on the home server
      }
      const resolved = await api.resolveInvite(host, code);
      await joinCommunity(resolved.community.community_id, code);
      setInviteCode('');
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to resolve invite'));
    } finally {
      setInviteBusy(false);
    }
  }

  async function createCommunity(e: React.FormEvent) {
    e.preventDefault();
    if (!newName.trim() || creating) return;
    setCreating(true);
    try {
      const res = await api.createCommunity({
        name: newName.trim(),
        description: newDesc.trim(),
        join_policy: newPolicy,
        visibility: 'public',
      });
      setCreateOpen(false);
      setNewName('');
      setNewDesc('');
      setNewPolicy('open');
      await refreshCommunities();
      selectCommunity(res.community.community_id);
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to create community'));
    } finally {
      setCreating(false);
    }
  }

  async function createChannel(e: React.FormEvent) {
    e.preventDefault();
    if (!community || !newChannelName.trim()) return;
    try {
      const res = await api.createChannel(community.community_id, { name: newChannelName.trim() });
      setNewChannelName('');
      setAddingChannel(false);
      const desc = await api.getCommunity(community.community_id);
      setCommunity(desc.community);
      await selectChannel(res.channel.channel_id);
      setMobileChatOpen(true);
      showToast(tr('Channel created'));
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to create channel'));
    }
  }

  async function deleteChannel(ch: Channel) {
    if (!community || deletingChannelId) return;
    if (community.channels.length <= 1) {
      showToast(tr('A community needs at least one channel'));
      return;
    }
    if (!window.confirm(tr('Delete channel #{name}? Messages in this channel will be removed.', { name: ch.name }))) return;
    setDeletingChannelId(ch.channel_id);
    try {
      await api.deleteChannel(ch.channel_id);
      if (voiceChannelRef.current === ch.channel_id) leaveVoice();
      if (selectedChannelRef.current === ch.channel_id) {
        sendWs('unsubscribe_channel', { channel_id: ch.channel_id });
        selectedChannelRef.current = null;
        setSelectedChannelId(null);
      }
      const desc = await api.getCommunity(community.community_id);
      setCommunity(desc.community);
      if (!selectedChannelRef.current) {
        const first = [...desc.community.channels].sort((a, b) => a.position - b.position)[0];
        if (first) await selectChannel(first.channel_id);
      }
      showToast(tr('Channel deleted'));
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to delete channel'));
    } finally {
      setDeletingChannelId(null);
    }
  }

  async function leaveCommunity() {
    if (!community) return;
    if (!window.confirm(tr('Leave {name}?', { name: community.name }))) return;
    try {
      await api.leaveCommunity(community.community_id);
      setCommunity(null);
      setMembers([]);
      setSelectedCommunityId(null);
      selectedCommunityRef.current = null;
      selectedChannelRef.current = null;
      setSelectedChannelId(null);
      const list = await refreshCommunities();
      if (list.length > 0) selectCommunity(list[0].community_id);
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to leave community'));
    }
  }

  async function logout() {
    if (voiceChannelRef.current) leaveVoice();
    try {
      await api.logout();
    } catch {
      // ignore
    }
    onLogout();
  }

  async function completeSetup(input: ServerSettingsInput): Promise<ServerSetupState> {
    const res = await api.completeServerSetup(input);
    setServerSetup(res);
    return res;
  }

  async function refreshDm() {
    const mgr = e2eeRef.current;
    if (!mgr) return;
    await mgr.refreshRequests();
    try {
      await mgr.poll();
    } catch {
      // ignore poll errors here
    }
    setDmSnapshot(mgr.snapshot());
  }

  async function createE2EEBackup(passphrase: string): Promise<void> {
    const mgr = e2eeRef.current;
    if (!mgr) throw new Error(tr('E2EE is not ready yet'));
    await mgr.createBackup(passphrase);
  }

  async function restoreE2EEBackup(passphrase: string): Promise<void> {
    const mgr = e2eeRef.current;
    if (!mgr) throw new Error(tr('E2EE is not ready yet'));
    await mgr.restoreBackup(passphrase);
    await mgr.refreshRequests();
    try {
      await mgr.poll();
    } catch {
      // ignore transient poll errors after restore
    }
    setDmSnapshot(mgr.snapshot());
  }

  async function startDm(e: React.FormEvent) {
    e.preventDefault();
    const raw = dmNewHandle.trim();
    const parts = raw.split(/[\s,]+/).filter(Boolean);
    const mgr = e2eeRef.current;
    if (parts.length === 0 || !mgr) return;
    setDmBusy(true);
    try {
      const convId = parts.length > 1 ? await mgr.startGroupConversation(parts) : await mgr.startConversation(parts[0]);
      setDmNewHandle('');
      setDmSelectedId(convId);
      setMobileChatOpen(true);
      setDmSnapshot(mgr.snapshot());
    } catch (err) {
      showToast(err instanceof Error ? err.message : tr('Failed to start DM'));
    } finally {
      setDmBusy(false);
    }
  }

  async function startDmWithHandle(handle: string) {
    const mgr = e2eeRef.current;
    if (!mgr) {
      showToast(tr('E2EE is not ready yet'));
      return;
    }
    if (handle === me.handle) return;
    setDmBusy(true);
    try {
      const convId = await mgr.startConversation(handle);
      setDmView(true);
      setDmNewHandle('');
      setDmSelectedId(convId);
      setMobileChatOpen(true);
      setDmSnapshot(mgr.snapshot());
    } catch (err) {
      showToast(err instanceof Error ? err.message : tr('Failed to start DM'));
    } finally {
      setDmBusy(false);
    }
  }

  async function sendDm(e: React.FormEvent) {
    e.preventDefault();
    const text = dmDraft.trim();
    const atts = pendingDmAttachments;
    const mgr = e2eeRef.current;
    if ((!text && atts.length === 0) || !dmSelectedId || !mgr) return;
    setDmSending(true);
    try {
      await mgr.sendText(dmSelectedId, text, atts.length > 0 ? atts : undefined);
      setDmDraft('');
      persistDraft(`dm:${dmSelectedId}`, '');
      setPendingDmAttachments([]);
      setDmSnapshot(mgr.snapshot());
    } catch (err) {
      if (err instanceof ApiError && err.status === 0) {
        mgr.queueText(dmSelectedId, text, atts.length > 0 ? atts : undefined);
        setDmDraft('');
        persistDraft(`dm:${dmSelectedId}`, '');
        setPendingDmAttachments([]);
        setDmSnapshot(mgr.snapshot());
        showToast(tr('Message queued — will send when online'));
      } else {
        showToast(err instanceof Error ? err.message : tr('Failed to send encrypted DM'));
      }
    } finally {
      setDmSending(false);
    }
  }

  async function onPickDmFiles(e: React.ChangeEvent<HTMLInputElement>) {
    const files = Array.from(e.target.files ?? []);
    e.target.value = '';
    const mgr = e2eeRef.current;
    if (!mgr || files.length === 0) return;
    setDmUploading(true);
    try {
      const room = Math.max(0, 10 - pendingDmAttachments.length);
      const added: DmAttachment[] = [];
      for (const file of files.slice(0, room)) {
        try {
          added.push(await mgr.encryptAttachment(file));
        } catch (err) {
          showToast(err instanceof Error ? err.message : tr('Failed to upload encrypted attachment'));
        }
      }
      if (added.length > 0) setPendingDmAttachments((prev) => [...prev, ...added].slice(0, 10));
    } finally {
      setDmUploading(false);
    }
  }

  function removePendingDmAttachment(id: string) {
    setPendingDmAttachments((prev) => prev.filter((a) => a.attachment_id !== id));
  }

  async function downloadDmAttachment(att: DmAttachment) {
    const mgr = e2eeRef.current;
    if (!mgr) return;
    try {
      const blob = await mgr.decryptAttachment(att);
      const url = URL.createObjectURL(blob);
      const a = document.createElement('a');
      a.href = url;
      a.download = att.filename;
      document.body.appendChild(a);
      a.click();
      a.remove();
      window.setTimeout(() => URL.revokeObjectURL(url), 1000);
    } catch (err) {
      showToast(err instanceof Error ? err.message : tr('Failed to download attachment'));
    }
  }

  async function acceptDmRequest(handle: string) {
    const mgr = e2eeRef.current;
    if (!mgr) return;
    try {
      await mgr.acceptRequest(handle);
      setDmSnapshot(mgr.snapshot());
      showToast(tr('Accepted message request from {handle}', { handle }));
    } catch (err) {
      showToast(err instanceof Error ? err.message : tr('Failed to accept request'));
    }
  }

  async function rejectDmRequest(handle: string) {
    const mgr = e2eeRef.current;
    if (!mgr) return;
    try {
      await mgr.rejectRequest(handle);
      setDmSnapshot(mgr.snapshot());
      showToast(tr('Rejected and blocked {handle}', { handle }));
    } catch (err) {
      showToast(err instanceof Error ? err.message : tr('Failed to reject request'));
    }
  }

  async function acceptInvitePrompt() {
    if (!invitePrompt || !invitePreview || inviteJoinBusy) return;
    setInviteJoinBusy(true);
    setInviteError(null);
    try {
      const res = await api.joinCommunity(invitePreview.community_id, invitePrompt.code);
      setInvitePrompt(null);
      setInvitePreview(null);
      window.history.replaceState({}, '', '/');
      if (res.status === 'pending') {
        showToast(tr('Join request sent — waiting for approval'));
        return;
      }
      await refreshCommunities();
      selectCommunity(invitePreview.community_id);
    } catch (err) {
      setInviteError(err instanceof ApiError ? err.message : tr('Failed to join community'));
    } finally {
      setInviteJoinBusy(false);
    }
  }

  function cancelInvitePrompt() {
    setInvitePrompt(null);
    setInvitePreview(null);
    setInviteError(null);
    window.history.replaceState({}, '', '/');
  }

  if (me.is_server_admin && serverSetup && serverSetup.setup_required) {
    return <SetupWizard initial={serverSetup} onComplete={completeSetup} />;
  }

  const roleColor = (handle: string): string | null => {
    if (!community) return null;
    const member = members.find((m) => m.user.handle === handle);
    if (!member) return null;
    const roles = community.roles.filter((r) => member.roles.includes(r.role_id) && r.color);
    roles.sort((a, b) => b.position - a.position);
    return roles.length ? roles[0].color : null;
  };

  const typingInChannel = selectedChannelId ? typing[selectedChannelId] : undefined;
  const typingName = typingInChannel
    ? members.find((m) => m.user.handle === typingInChannel.actor)?.user.profile.display_name || typingInChannel.actor
    : null;
  const dmConversation = dmSelectedId
    ? dmSnapshot.conversations.find((c) => c.conversationId === dmSelectedId) ?? null
    : null;
  const dmMessages = dmSelectedId && e2eeRef.current ? e2eeRef.current.getMessages(dmSelectedId) : [];
  const mobileChatVisible =
    mobileChatOpen && ((dmView && dmConversation !== null) || (!dmView && selectedChannel !== null));

  const channelGroups: { name: string; channels: Channel[] }[] = [];
  if (community) {
    const sorted = [...community.channels].sort((a, b) => a.position - b.position || a.name.localeCompare(b.name));
    for (const ch of sorted) {
      const name = (ch.category ?? '').trim();
      let group = channelGroups.find((g) => g.name === name);
      if (!group) {
        group = { name, channels: [] };
        channelGroups.push(group);
      }
      group.channels.push(ch);
    }
  }

  return (
    <div className={`app ${mobileChatVisible ? 'chat-open' : 'list-open'}${voiceChannelId ? ' voice-active' : ''}`}>
      <aside className="rail">
        <div className="rail-logo" title="Linoa">L.</div>
        <div className="rail-divider" />
        {communities.map((c) => (
          <button
            key={c.community_id}
            className={`rail-item ${!dmView && selectedCommunityId === c.community_id ? 'active' : ''}`}
            title={`${c.name} (${c.handle})`}
            onClick={() => selectCommunity(c.community_id)}
          >
            {initials(c.name)}
          </button>
        ))}
        <button className="rail-item rail-add" title={tr('Create community')} onClick={() => setCreateOpen(true)}>
          <UiIcon name="plus" size={17} />
        </button>
        <button className="rail-item rail-add" title={tr('Discover communities')} onClick={openDiscover}>
          <UiIcon name="search" size={17} />
        </button>
        <button
          className={`rail-item rail-add ${dmView ? 'active' : ''}`}
          title={tr('Direct messages (E2EE)')}
          onClick={() => {
            setDmView(true);
            setMobileChatOpen(false);
            refreshDm();
          }}
        >
          <UiIcon name="mail" size={17} />
        </button>
        <div className="rail-spacer" />
        <button className="rail-item rail-user" title={tr('{handle} — logout', { handle: me.handle })} onClick={logout}>
          {initials(me.display_name)}
        </button>
      </aside>

      <aside className="sidebar">
        {dmView ? (
          <>
            <header className="sidebar-header">
              <div>
                <div className="sidebar-title">{tr('Direct Messages')}</div>
                <div className="sidebar-handle">{tr('end-to-end encrypted (MLS)')}</div>
              </div>
              <button className="icon-btn" title={tr('Refresh')} onClick={() => refreshDm()}>
                <UiIcon name="refresh" size={15} />
              </button>
            </header>
            <div className="channels dm-sidebar">
              {dmSnapshot.error && <div className="dm-error">{tr('E2EE unavailable: {error}', { error: dmSnapshot.error })}</div>}
              {!dmSnapshot.ready && !dmSnapshot.error && <div className="dm-hint">{tr('Setting up E2EE keys…')}</div>}
              <form className="add-channel-form" onSubmit={startDm}>
                <input
                  value={dmNewHandle}
                  onChange={(e) => setDmNewHandle(e.target.value)}
                  placeholder={tr('alice@server-b, carol@server-c…')}
                  title={tr('Separate multiple handles with commas for a group DM')}
                />
                <button type="submit" disabled={dmBusy || !dmNewHandle.trim() || !dmSnapshot.ready}>
                  {dmBusy ? '…' : 'DM'}
                </button>
              </form>
              {dmSnapshot.requests.length > 0 && (
                <div className="dm-requests">
                  <div className="channels-section">
                    <span>{tr('Message requests')}</span>
                  </div>
                  {dmSnapshot.requests.map((req) => (
                    <div className="dm-request-row" key={req.handle}>
                      <div className="dm-request-meta">
                        <span className="dm-request-handle">{req.handle}</span>
                        <span className="dm-request-count">
                          {req.envelope_count === 1 ? tr('1 message') : tr('{count} messages', { count: req.envelope_count })}
                        </span>
                      </div>
                      <div className="inline-actions">
                        <button className="primary small" onClick={() => acceptDmRequest(req.handle)}>
                          {tr('Accept')}
                        </button>
                        <button className="secondary small" onClick={() => rejectDmRequest(req.handle)}>
                          {tr('Reject')}
                        </button>
                      </div>
                    </div>
                  ))}
                </div>
              )}
              <div className="channels-section">
                <span>{tr('Conversations')}</span>
              </div>
              {dmSnapshot.conversations.length === 0 && (
                <div className="dm-hint">{tr('No conversations yet. Enter a handle above to start an encrypted DM.')}</div>
              )}
              {dmSnapshot.conversations.map((c) => (
                <button
                  key={c.conversationId}
                  className={`channel-item dm-item ${dmSelectedId === c.conversationId ? 'active' : ''}`}
                  onClick={() => {
                    setDmSelectedId(c.conversationId);
                    setMobileChatOpen(true);
                    refreshDm();
                  }}
                >
                  <span className="hash">@</span> <span className="dm-title">{c.isGroup ? c.title : c.peerHandle.split('@')[0]}</span>
                  {c.lastMessage && <span className="dm-preview">{c.lastMessage.text.slice(0, 28)}</span>}
                </button>
              ))}
            </div>
            <footer className="sidebar-footer">
              <div className="user-card">
                <span className="member-avatar-wrap">
                  {myAvatarUrl ? (
                    <img className="avatar small" src={myAvatarUrl} alt="" />
                  ) : (
                    <div className="avatar small">{initials(me.display_name)}</div>
                  )}
                  <span
                    className={`presence-dot presence-${me.presence_status === 'invisible' ? 'offline' : me.presence_status || 'online'}`}
                    title={tr('Presence: {status}', { status: presenceLabel(me.presence_status, tr) })}
                  />
                </span>
                <div className="user-meta">
                  <div className="user-name">{me.display_name}</div>
                  <div className="user-handle">{me.handle}</div>
                  {(me.status_emoji || me.status_text) && (
                    <div className="user-status">{me.status_emoji} {me.status_text}</div>
                  )}
                </div>
              </div>
              <div className="footer-actions">
                <button className="text-btn" onClick={() => setAccountsOpen(true)}>
                  {tr('Accounts')}
                </button>
                <button className="text-btn" onClick={() => setAccountOpen(true)}>
                  {tr('Security')}
                </button>
                <button className="text-btn" onClick={() => setAppsOpen(true)}>
                  {tr('Apps')}
                </button>
                <button className="text-btn" onClick={() => setBookmarksOpen(true)}>
                  {tr('Saved messages')}{bookmarkedIds.size > 0 ? ` (${bookmarkedIds.size})` : ''}
                </button>
                <button className="text-btn" onClick={() => setLang(lang === 'en' ? 'ja' : 'en')}>
                  {lang === 'en' ? '日本語' : 'English'}
                </button>
                {me.is_server_admin && (
                  <a className="text-btn" href="/admin">
                    {tr('Admin')}
                  </a>
                )}
                <button className="text-btn" onClick={logout}>
                  {tr('Log out')}
                </button>
              </div>
            </footer>
          </>
        ) : community ? (
          <>
            <header className="sidebar-header">
              <div>
                <div className="sidebar-title">{community.name}</div>
                <div className="sidebar-handle">{community.handle}</div>
              </div>
              {canOpenCommunitySettings && (
                <button className="icon-btn" title={tr('Community settings')} onClick={() => setCommunitySettingsOpen(true)}>
                  <UiIcon name="settings" size={15} />
                </button>
              )}
            </header>
            <div className="channels">
              <div className="channels-section">
                <span>{tr('Text Channels')}</span>
                {canManageChannels && (
                  <button className="icon-btn" title={tr('Create channel')} onClick={() => setAddingChannel((v) => !v)}>
                    <UiIcon name="plus" size={15} />
                  </button>
                )}
              </div>
              {addingChannel && (
                <form className="add-channel-form" onSubmit={createChannel}>
                  <input value={newChannelName} onChange={(e) => setNewChannelName(e.target.value)} placeholder={tr('New channel name')} autoFocus />
                  <button type="submit">{tr('Add')}</button>
                </form>
              )}
              {channelGroups.map((group) => (
                <div key={group.name || '__default'}>
                  {group.name && (
                    <div className="channels-section category-section">
                      <span>{group.name}</span>
                    </div>
                  )}
                  {group.channels.map((ch) => (
                    <div className="channel-row" key={ch.channel_id}>
                      <button
                        className={`channel-item ${selectedChannelId === ch.channel_id ? 'active' : ''}`}
                        onClick={() => {
                          setMobileChatOpen(true);
                          selectChannel(ch.channel_id);
                        }}
                      >
                        <span className="hash">#</span> {ch.name}
                        <span className="channel-item-right">
                          {voiceChannelId === ch.channel_id && (
                            <span className="voice-live" title={tr('Voice call active')}>
                              <UiIcon name="wave" size={13} />
                            </span>
                          )}
                          {ch.visibility === 'restricted' && (
                            <span className="lock" title={tr('Restricted')}>
                              <UiIcon name="lock" size={12} />
                            </span>
                          )}
                          {(unreadByChannel[ch.channel_id] ?? 0) > 0 && (
                            <span className="unread-badge" title={tr('{count} unread', { count: unreadByChannel[ch.channel_id] })}>
                              {unreadByChannel[ch.channel_id] > 99 ? '99+' : unreadByChannel[ch.channel_id]}
                            </span>
                          )}
                        </span>
                      </button>
                      {canManageChannels && (
                        <button
                          type="button"
                          className="channel-edit-btn"
                          title={tr('Edit channel')}
                          aria-label={tr('Edit channel')}
                          onClick={() => setEditingChannel(ch)}
                        >
                          <UiIcon name="edit" size={13} />
                        </button>
                      )}
                      {canManageChannels && community.channels.length > 1 && (
                        <button
                          type="button"
                          className="channel-delete-btn"
                          title={tr('Delete channel')}
                          aria-label={tr('Delete channel')}
                          disabled={deletingChannelId === ch.channel_id}
                          onClick={() => deleteChannel(ch)}
                        >
                          {deletingChannelId === ch.channel_id ? '…' : <UiIcon name="trash" size={14} />}
                        </button>
                      )}
                    </div>
                  ))}
                </div>
              ))}
            </div>
            <footer className="sidebar-footer">
              <div className="user-card">
                <span className="member-avatar-wrap">
                  {myAvatarUrl ? (
                    <img className="avatar small" src={myAvatarUrl} alt="" />
                  ) : (
                    <div className="avatar small">{initials(me.display_name)}</div>
                  )}
                  <span
                    className={`presence-dot presence-${me.presence_status === 'invisible' ? 'offline' : me.presence_status || 'online'}`}
                    title={tr('Presence: {status}', { status: presenceLabel(me.presence_status, tr) })}
                  />
                </span>
                <div className="user-meta">
                  <div className="user-name">{me.display_name}</div>
                  <div className="user-handle">{me.handle}</div>
                  {(me.status_emoji || me.status_text) && (
                    <div className="user-status">{me.status_emoji} {me.status_text}</div>
                  )}
                </div>
              </div>
              <div className="footer-actions">
                <button className="text-btn" onClick={() => setAccountsOpen(true)}>
                  {tr('Accounts')}
                </button>
                <button className="text-btn" onClick={() => setAccountOpen(true)}>
                  {tr('Security')}
                </button>
                <button className="text-btn" onClick={() => setAppsOpen(true)}>
                  {tr('Apps')}
                </button>
                <button className="text-btn" onClick={() => setBookmarksOpen(true)}>
                  {tr('Saved messages')}{bookmarkedIds.size > 0 ? ` (${bookmarkedIds.size})` : ''}
                </button>
                <button className="text-btn" onClick={() => setLang(lang === 'en' ? 'ja' : 'en')}>
                  {lang === 'en' ? '日本語' : 'English'}
                </button>
                {me.is_server_admin && (
                  <a className="text-btn" href="/admin">
                    {tr('Admin')}
                  </a>
                )}
                {me.handle !== community.owner && (
                  <button className="text-btn" onClick={leaveCommunity}>
                    {tr('Leave')}
                  </button>
                )}
                <button className="text-btn" onClick={logout}>
                  {tr('Log out')}
                </button>
              </div>
            </footer>
          </>
        ) : (
          <div className="sidebar-empty">
            <p>{tr('No community selected.')}</p>
            <button className="primary small" onClick={() => setCreateOpen(true)}>
              {tr('Create a community')}
            </button>
            <button className="secondary small" onClick={openDiscover}>
              {tr('Discover')}
            </button>
            {me.is_server_admin && (
              <a className="text-btn admin-entry-link" href="/admin">
                {tr('Admin')}
              </a>
            )}
          </div>
        )}
      </aside>

      {voiceChannelId && (
        <section className="call-stage" aria-label={tr('Voice call')}>
          <VoicePanel
            channelName={community?.channels.find((c) => c.channel_id === voiceChannelId)?.name ?? 'voice'}
            localName={me.display_name || me.handle}
            localStream={localStream}
            screenStream={screenStream}
            muted={voiceMuted}
            deafened={voiceDeafened}
            peers={voicePeers}
            devices={voiceDevices}
            selectedMic={selectedMic}
            selectedCam={selectedCam}
            selectedSpeaker={selectedSpeaker}
            supportsSpeakerSelection={supportsSpeakerSelection}
            pushToTalk={pushToTalk}
            pttActive={pttActive}
            noiseMode={noiseMode}
            peerVolumes={peerVolumes}
            onToggleMute={toggleVoiceMute}
            onToggleDeafen={toggleVoiceDeafen}
            onToggleScreenShare={toggleScreenShare}
            onTogglePushToTalk={togglePushToTalk}
            onPttDown={() => setPttHeld(true)}
            onPttUp={() => setPttHeld(false)}
            onChangeNoiseMode={changeNoiseMode}
            onPeerVolume={setPeerVolume}
            onChangeMic={changeMic}
            onChangeCam={changeCam}
            onChangeSpeaker={changeSpeaker}
            onLeave={leaveVoice}
          />
        </section>
      )}

      <main className="main">
        {dmView ? (
          dmConversation ? (
            <>
              <header className="channel-header">
                <button
                  type="button"
                  className="mobile-back-btn"
                  aria-label={tr('Back')}
                  title={tr('Back')}
                  onClick={() => setMobileChatOpen(false)}
                >
                  <UiIcon name="arrow-left" size={20} />
                </button>
                <span className="channel-title">
                  <span className="hash">@</span> {dmConversation.title}
                </span>
                <span className="channel-topic">
                  {tr('End-to-end encrypted · MLS epoch {epoch} · {count} members', {
                    epoch: dmConversation.epoch,
                    count: dmConversation.members.length,
                  })}
                </span>
                <span className={`conn ${connection}`}>
                  {connection === 'online' ? tr('● live') : connection === 'connecting' ? tr('○ connecting') : tr('○ offline')}
                </span>
                <button type="button" className="secondary small dm-verify-btn" onClick={() => setGroupMembersOpen(true)}>
                  <UiIcon name="users" size={13} /> <span className="voice-join-label">{tr('Members')}</span>
                </button>
                {dmConversation.members.filter((m) => m !== me.handle).length > 0 && (
                  <>
                    <button
                      type="button"
                      className="secondary small dm-verify-btn"
                      disabled={!!dmCall}
                      title={tr('Start voice call')}
                      onClick={() => void startDmCall(dmConversation, 'audio')}
                    >
                      <UiIcon name="voice" size={13} /> <span className="voice-join-label">{tr('Call')}</span>
                    </button>
                    <button
                      type="button"
                      className="secondary small dm-verify-btn"
                      disabled={!!dmCall}
                      title={tr('Start video call')}
                      onClick={() => void startDmCall(dmConversation, 'video')}
                    >
                      <UiIcon name="video" size={13} /> <span className="voice-join-label">{tr('Video')}</span>
                    </button>
                  </>
                )}
                <button type="button" className="secondary small dm-verify-btn" onClick={() => setVerifyOpen(true)}>
                  <UiIcon name="shield" size={13} /> <span className="voice-join-label">{tr('Verify devices')}</span>
                </button>
              </header>
              <div className="messages dm-messages" ref={scrollRef}>
                {dmMessages.length === 0 && (
                  <div className="empty-channel">
                    <h2>{tr('Encrypted conversation with {handle}', { handle: dmConversation.title })}</h2>
                    <p>{tr('Messages are encrypted on your devices with MLS. Servers only relay ciphertext.')}</p>
                  </div>
                )}
                {dmMessages.map((msg) => (
                  <div key={msg.id} className={`dm-msg ${msg.mine ? 'mine' : ''}`}>
                    <div className="dm-msg-meta">
                      {msg.mine ? tr('You') : msg.sender} · {formatTime(new Date(msg.ts).toISOString())}
                    </div>
                    {msg.text && <div className="dm-bubble">{renderTextWithLinks(msg.text, msg.id)}</div>}
                    {msg.attachments && msg.attachments.length > 0 && (
                      <div className="msg-attachments dm-attachments">
                        {msg.attachments.map((att) => (
                          <AttachmentPreview
                            key={att.attachment_id}
                            filename={att.filename}
                            contentType={att.content_type}
                            loadBlob={async () => {
                              const mgr = e2eeRef.current;
                              if (!mgr) throw new Error('E2EE is not ready yet');
                              return mgr.decryptAttachment(att);
                            }}
                          />
                        ))}
                      </div>
                    )}
                  </div>
                ))}
                {(dmSnapshot.outbox ?? [])
                  .filter((item) => item.conversationId === dmSelectedId)
                  .map((item) => (
                    <div key={item.id} className="dm-msg mine msg-outbox">
                      <div className="dm-msg-meta">
                        {tr('Queued — will send when online')} · {formatTime(new Date(item.ts).toISOString())}
                      </div>
                      {item.text && <div className="dm-bubble">{renderTextWithLinks(item.text, item.id)}</div>}
                      {item.attachments && item.attachments.length > 0 && (
                        <div className="msg-attachments dm-attachments">
                          {item.attachments.map((att) => (
                            <AttachmentPreview
                              key={att.attachment_id}
                              filename={att.filename}
                              contentType={att.content_type}
                              loadBlob={async () => {
                                const mgr = e2eeRef.current;
                                if (!mgr) throw new Error('E2EE is not ready yet');
                                return mgr.decryptAttachment(att);
                              }}
                            />
                          ))}
                        </div>
                      )}
                    </div>
                  ))}
              </div>
              <div className="composer-wrap">
                {pendingDmAttachments.length > 0 && (
                  <div className="pending-attachments">
                    {pendingDmAttachments.map((att) => (
                      <span key={att.attachment_id} className="attachment-chip">
                        <UiIcon name="paperclip" size={13} /> {att.filename}
                        <button
                          type="button"
                          title={tr('Remove')}
                          onClick={() => removePendingDmAttachment(att.attachment_id)}
                        >
                          ×
                        </button>
                      </span>
                    ))}
                  </div>
                )}
                <form className="composer" onSubmit={sendDm}>
                  <input
                    ref={dmFileInputRef}
                    type="file"
                    multiple
                    style={{ display: 'none' }}
                    onChange={onPickDmFiles}
                  />
                  <button
                    type="button"
                    className="attach-btn"
                    title={tr('Attach encrypted file')}
                    disabled={dmUploading || dmSending}
                    onClick={() => dmFileInputRef.current?.click()}
                  >
                    {dmUploading ? '…' : <UiIcon name="paperclip" size={17} />}
                  </button>
                  <input
                    value={dmDraft}
                    onChange={(e) => onDmDraftChange(e.target.value)}
                    placeholder={tr('Encrypted message to {handle}', { handle: dmConversation.title })}
                    disabled={dmSending}
                  />
                  <button
                    className="primary"
                    type="submit"
                    disabled={dmSending || dmUploading || (!dmDraft.trim() && pendingDmAttachments.length === 0)}
                  >
                    {dmSending ? '…' : tr('Send')}
                  </button>
                </form>
              </div>
            </>
          ) : (
            <div className="empty-main">
              {dmSnapshot.error
                ? tr('E2EE setup failed: {error}', { error: dmSnapshot.error })
                : tr('Select a conversation or start a new encrypted DM from the sidebar.')}
            </div>
          )
        ) : selectedChannel ? (
          <>
            <header className="channel-header">
              <button
                type="button"
                className="mobile-back-btn"
                aria-label={tr('Back')}
                title={tr('Back')}
                onClick={() => setMobileChatOpen(false)}
              >
                <UiIcon name="arrow-left" size={20} />
              </button>
              <span className="channel-title">
                <span className="hash">#</span> {selectedChannel.name}
              </span>
              {selectedChannel.topic && <span className="channel-topic">{selectedChannel.topic}</span>}
              {selectedChannel.slowmode_seconds > 0 && (
                <span className="channel-slowmode" title={tr('Slow mode: {seconds}s between messages', { seconds: selectedChannel.slowmode_seconds })}>
                  {tr('Slow mode {seconds}s', { seconds: selectedChannel.slowmode_seconds })}
                </span>
              )}
              <span className={`conn ${connection}`}>{connection === 'online' ? tr('● live') : connection === 'connecting' ? tr('○ connecting') : tr('○ offline')}</span>
              <button
                type="button"
                className="secondary small header-search-btn"
                title={tr('Search messages')}
                aria-label={tr('Search messages')}
                onClick={() => setSearchOpen(true)}
              >
                <UiIcon name="search" size={14} /> <span className="voice-join-label">{tr('Search')}</span>
              </button>
              <button
                type="button"
                className="secondary small"
                title={tr('Pinned messages')}
                aria-label={tr('Pinned messages')}
                onClick={() => setPinnedOpen(true)}
              >
                <UiIcon name="pin" size={14} /> <span className="voice-join-label">{tr('Pinned')}</span>
              </button>
              <button
                type="button"
                className="secondary small"
                title={tr('Scheduled messages')}
                aria-label={tr('Scheduled messages')}
                onClick={() => setScheduleOpen(true)}
              >
                <UiIcon name="clock" size={14} /> <span className="voice-join-label">{tr('Scheduled')}</span>
              </button>
              {voiceChannelId !== selectedChannel.channel_id && (
                <span className="voice-join-buttons">
                  <button
                    className="secondary small"
                    disabled={voiceJoining || connection !== 'online'}
                    onClick={() => joinVoice(selectedChannel.channel_id, false)}
                    title={tr('Join voice call')}
                  >
                    <UiIcon name="voice" size={14} /> <span className="voice-join-label">{tr('Voice')}</span>
                  </button>
                  <button
                    className="secondary small"
                    disabled={voiceJoining || connection !== 'online'}
                    onClick={() => joinVoice(selectedChannel.channel_id, true)}
                    title={tr('Join video call')}
                  >
                    <UiIcon name="video" size={14} /> <span className="voice-join-label">{tr('Video')}</span>
                  </button>
                </span>
              )}
            </header>
            <div className="messages" ref={scrollRef}>
              {messages.length === 0 && (
                <div className="empty-channel">
                  <h2>{tr('Welcome to #{name}', { name: selectedChannel.name })}</h2>
                  <p>{tr('This is the start of the channel.')}</p>
                </div>
              )}
              {messages.map((m) => (
                <MessageRow
                  key={m.id}
                  msg={m}
                  api={api}
                  senderAvatar={members.find((mm) => mm.user.handle === m.actor)?.user.profile.avatar ?? null}
                  meHandle={me.handle}
                  members={members}
                  roles={community?.roles ?? []}
                  assetCtx={assetContext}
                  replyTarget={m.replyTo ? messageMap.get(m.replyTo) ?? null : null}
                  canManageMessages={canManageMessages}
                  bookmarked={bookmarkedIds.has(m.id)}
                  loadAttachmentBlob={(id) => api.downloadAttachment(id)}
                  onShowProfile={(handle) => setProfileHandle(handle)}
                  onEdit={onEditMessage}
                  onDelete={onDeleteMessage}
                  onReact={onReact}
                  onDownload={downloadAttachment}
                  onReply={startReply}
                  onJumpTo={jumpToMessage}
                  onPin={onPinMessage}
                  onThread={openThread}
                  onBookmark={onToggleBookmark}
                  onForward={(msg) => setForwardingMsg(msg)}
                  onReport={(msg) => setReportingMsg(msg)}
                  threadCount={threadCounts.get(m.id) ?? 0}
                />
              ))}
              {pendingForChannel.map((item) => (
                <div key={item.id} className="msg-row msg-outbox">
                  <UserAvatar api={api} handle={me.handle} displayName={me.display_name} avatar={me.avatar} />
                  <div className="msg-body">
                    <div className="msg-head">
                      <span className="msg-author">{me.display_name}</span>
                      <span className="msg-time">{tr('Queued — will send when online')}</span>
                    </div>
                    <div className="msg-content">
                      {renderMessageContent(item.content, members, me.handle, community?.roles ?? [], assetContext)}
                    </div>
                  </div>
                </div>
              ))}
              {typingName && <div className="typing">{tr('{name} is typing…', { name: typingName })}</div>}
            </div>
            <div className="composer-wrap">
              {commandState && !mentionState && commandCandidates.length > 0 && (
                <div className="mention-popup command-popup" role="listbox" aria-label={tr('Command suggestions')}>
                  {commandCandidates.map((cmd, idx) => {
                    const active = idx === Math.min(commandIndex, commandCandidates.length - 1);
                    return (
                      <button
                        type="button"
                        role="option"
                        aria-selected={active}
                        key={cmd.command_id}
                        className={`mention-item command-item ${active ? 'active' : ''}`}
                        onMouseDown={(e) => e.preventDefault()}
                        onPointerDown={(e) => e.preventDefault()}
                        onClick={() => selectCommandCandidate(cmd)}
                      >
                        <span className="mention-avatar command-avatar">/</span>
                        <span className="mention-info">
                          <span className="mention-name">
                            /{cmd.name}
                            {cmd.args_hint && <span className="command-args"> {cmd.args_hint}</span>}
                          </span>
                          <span className="mention-handle">{cmd.description}</span>
                        </span>
                        <span className="command-bot">@{cmd.bot.display_name || cmd.bot.handle.split('@')[0]}</span>
                      </button>
                    );
                  })}
                </div>
              )}
              {mentionState && mentionCandidates.length > 0 && (
                <div className="mention-popup" role="listbox" aria-label={tr('Mention suggestions')}>
                  {mentionCandidates.map((candidate, idx) => (
                    <button
                      type="button"
                      role="option"
                      aria-selected={idx === Math.min(mentionIndex, mentionCandidates.length - 1)}
                      key={candidate.key}
                      className={`mention-item ${idx === Math.min(mentionIndex, mentionCandidates.length - 1) ? 'active' : ''}`}
                      onMouseDown={(e) => e.preventDefault()}
                      onPointerDown={(e) => e.preventDefault()}
                      onClick={() => selectMentionCandidate(candidate)}
                    >
                      <span className="mention-avatar">
                        {candidate.kind === 'user' ? initials(candidate.displayName) : candidate.kind === 'role' ? '#' : '@'}
                      </span>
                      <span className="mention-info">
                        <span className="mention-name">
                          {candidate.kind === 'user'
                            ? candidate.displayName
                            : candidate.kind === 'role'
                              ? `@${candidate.name}`
                              : '@everyone'}
                        </span>
                        <span className="mention-handle">
                          {candidate.kind === 'user'
                            ? candidate.handle
                            : candidate.kind === 'role'
                              ? tr('Notify members with this role')
                              : tr('Notify everyone in this channel')}
                        </span>
                      </span>
                    </button>
                  ))}
                </div>
              )}
              {replyToId && (
                <div className="composer-reply">
                  <div className="composer-reply-text">
                    <span className="composer-reply-label">
                      {tr('Replying to {name}', { name: replyPreview?.displayName ?? tr('Original message') })}
                    </span>
                    <span className="composer-reply-snippet">
                      {replyPreview
                        ? replyPreview.redacted
                          ? tr('(deleted message)')
                          : replyPreview.content || (replyPreview.attachments.length > 0 ? tr('Attachment') : '')
                        : tr('Original message unavailable')}
                    </span>
                  </div>
                  <button
                    type="button"
                    className="composer-reply-cancel"
                    title={tr('Cancel reply')}
                    aria-label={tr('Cancel reply')}
                    onClick={() => setReplyToId(null)}
                  >
                    ×
                  </button>
                </div>
              )}
              {pendingAttachments.length > 0 && (
                <div className="pending-attachments">
                  {pendingAttachments.map((att) => (
                    <span key={att.attachment_id} className="attachment-chip">
                      📎 {att.filename}
                      <button type="button" title={tr('Remove')} onClick={() => removePendingAttachment(att.attachment_id)}>
                        ×
                      </button>
                    </span>
                  ))}
                </div>
              )}
              {stickerPickerOpen && (communityAssets.stickers.length > 0 || communityAssets.emojis.length > 0) && (
                <>
                  <div className="sticker-picker-backdrop" onClick={() => setStickerPickerOpen(false)} />
                  <div className="sticker-picker" role="dialog" aria-label={tr('Stickers and custom emoji')}>
                    <div className="sticker-picker-head">
                      <div className="asset-tabs">
                        <button
                          type="button"
                          className={stickerPickerTab === 'sticker' ? 'active' : ''}
                          onClick={() => setStickerPickerTab('sticker')}
                        >
                          {tr('Stickers')}
                        </button>
                        <button
                          type="button"
                          className={stickerPickerTab === 'emoji' ? 'active' : ''}
                          onClick={() => setStickerPickerTab('emoji')}
                        >
                          {tr('Custom emoji')}
                        </button>
                      </div>
                      <button
                        type="button"
                        className="sticker-picker-close"
                        aria-label={tr('Close')}
                        onClick={() => setStickerPickerOpen(false)}
                      >
                        ×
                      </button>
                    </div>
                    {stickerPickerTab === 'sticker' ? (
                      communityAssets.stickers.length > 0 ? (
                        <div className="sticker-grid">
                          {communityAssets.stickers.map((asset) => (
                            <button
                              key={asset.asset_id}
                              type="button"
                              className="sticker-choice"
                              title={`:${asset.name}:`}
                              disabled={sending}
                              onClick={() => void sendSticker(asset)}
                            >
                              <AssetImage
                                api={api}
                                communityId={community?.community_id ?? ''}
                                asset={asset}
                                variant="preview"
                              />
                            </button>
                          ))}
                        </div>
                      ) : (
                        <p className="field-hint">{tr('No stickers yet.')}</p>
                      )
                    ) : communityAssets.emojis.length > 0 ? (
                      <div className="emoji-grid">
                        {communityAssets.emojis.map((asset) => (
                          <button
                            key={asset.asset_id}
                            type="button"
                            className="emoji-choice"
                            title={`:${asset.name}:`}
                            onClick={() => insertCustomEmoji(asset)}
                          >
                            <AssetImage
                              api={api}
                              communityId={community?.community_id ?? ''}
                              asset={asset}
                              variant="preview"
                            />
                          </button>
                        ))}
                      </div>
                    ) : (
                      <p className="field-hint">{tr('No custom emoji yet.')}</p>
                    )}
                  </div>
                </>
              )}
              <form className="composer" onSubmit={sendMessage}>
                <input
                  ref={fileInputRef}
                  type="file"
                  multiple
                  style={{ display: 'none' }}
                  onChange={onPickFiles}
                />
                <button
                  type="button"
                  className="attach-btn"
                  title={tr('Attach file')}
                  disabled={uploading}
                  onClick={() => fileInputRef.current?.click()}
                >
                  {uploading ? '…' : <UiIcon name="paperclip" size={17} />}
                </button>
                {(communityAssets.stickers.length > 0 || communityAssets.emojis.length > 0) && (
                  <button
                    type="button"
                    className={`attach-btn sticker-btn ${stickerPickerOpen ? 'active' : ''}`}
                    title={tr('Stickers and custom emoji')}
                    aria-label={tr('Stickers and custom emoji')}
                    aria-expanded={stickerPickerOpen}
                    onClick={() => setStickerPickerOpen((v) => !v)}
                  >
                    <UiIcon name="sticker" size={17} />
                  </button>
                )}
                <input
                  ref={draftInputRef}
                  value={draft}
                  onChange={onComposerChange}
                  onKeyDown={onComposerKeyDown}
                  onBlur={() =>
                    window.setTimeout(() => {
                      setMentionState(null);
                      setCommandState(null);
                    }, 120)
                  }
                  placeholder={tr('Message #{name}', { name: selectedChannel.name })}
                  disabled={sending}
                />
                <button
                  type="button"
                  className="attach-btn"
                  title={tr('Schedule message')}
                  aria-label={tr('Schedule message')}
                  disabled={sending || uploading || (!draft.trim() && pendingAttachments.length === 0)}
                  onClick={() => setScheduleOpen(true)}
                >
                  <UiIcon name="clock" size={17} />
                </button>
                <button
                  className="primary"
                  type="submit"
                  disabled={sending || uploading || (!draft.trim() && pendingAttachments.length === 0)}
                >
                  {tr('Send')}
                </button>
              </form>
            </div>
          </>
        ) : (
          <div className="empty-main">
            {community ? tr('Select a channel to start chatting.') : tr('Select or create a community to get started.')}
          </div>
        )}
      </main>

      {community && !dmView && (
        <aside className="members">
          <div className="members-header">{tr('Members — {count}', { count: community.member_count })}</div>
          {members.map((m) => {
            const color = roleColor(m.user.handle);
            return (
              <button
                type="button"
                className="member-row"
                key={m.user.handle}
                title={tr('View profile')}
                onClick={() => setProfileHandle(m.user.handle)}
              >
                <span className="member-avatar-wrap">
                  <UserAvatar
                    api={api}
                    handle={m.user.handle}
                    displayName={m.user.profile.display_name || m.user.handle}
                    avatar={m.user.profile.avatar}
                    className="avatar tiny"
                  />
                  <span
                    className={`presence-dot presence-${m.user.profile.presence || 'offline'}`}
                    title={tr('Presence: {status}', { status: presenceLabel(m.user.profile.presence, tr) })}
                  />
                </span>
                <div className="member-meta">
                  <span className="member-name" style={color ? { color } : undefined}>
                    {m.user.profile.display_name || m.user.handle}
                  </span>
                  {m.user.handle === community.owner && <span className="badge">{tr('owner')}</span>}
                  {m.user.profile.is_bot && <span className="badge bot-badge">{tr('BOT')}</span>}
                  {m.timed_out_until && new Date(m.timed_out_until).getTime() > Date.now() && <span className="badge warn">{tr('timed out')}</span>}
                  {(m.user.profile.status_emoji || m.user.profile.status_text) && (
                    <span className="member-status" title={m.user.profile.status_text || ''}>
                      {m.user.profile.status_emoji} {m.user.profile.status_text}
                    </span>
                  )}
                </div>
              </button>
            );
          })}
        </aside>
      )}

      {discoverOpen && (
        <div className="modal-backdrop" onClick={() => setDiscoverOpen(false)}>
          <div className="modal" onClick={(e) => e.stopPropagation()}>
            <h2>{tr('Discover communities')}</h2>
            <p className="modal-sub">{tr('Public communities hosted on this server.')}</p>
            {discoverLoading && <p>{tr('Loading…')}</p>}
            {discoverList && discoverList.length === 0 && <p>{tr('No public communities found.')}</p>}
            <div className="discover-list">
              {discoverList?.map((c) => (
                <div className="discover-row" key={c.community_id}>
                  <div className="avatar">{initials(c.name)}</div>
                  <div className="discover-meta">
                    <div className="discover-name">{c.name}</div>
                    <div className="discover-handle">{c.handle} · {c.member_count} members · {c.join_policy}</div>
                    {c.description && <div className="discover-desc">{c.description}</div>}
                  </div>
                  <button
                    className="primary small"
                    onClick={() => joinCommunity(c.community_id)}
                    disabled={communities.some((x) => x.community_id === c.community_id)}
                  >
                    {communities.some((x) => x.community_id === c.community_id) ? tr('Joined') : tr('Join')}
                  </button>
                </div>
              ))}
            </div>
            <div className="invite-row">
              <input
                value={handleInput}
                onChange={(e) => setHandleInput(e.target.value)}
                placeholder={tr('Community handle — e.g. gaming@server-b.example')}
                onKeyDown={(e) => {
                  if (e.key === 'Enter') {
                    e.preventDefault();
                    joinByHandle();
                  }
                }}
              />
              <button type="button" className="primary small" disabled={handleBusy || !handleInput.trim()} onClick={joinByHandle}>
                {handleBusy ? tr('Resolving…') : tr('Join by handle')}
              </button>
            </div>
            <div className="invite-row">
              <input
                value={inviteCode}
                onChange={(e) => setInviteCode(e.target.value)}
                placeholder={tr('Invite code or https://…/invite/…')}
                onKeyDown={(e) => {
                  if (e.key === 'Enter') {
                    e.preventDefault();
                    joinWithInvite();
                  }
                }}
              />
              <button type="button" className="primary small" disabled={inviteBusy || !inviteCode.trim()} onClick={joinWithInvite}>
                {inviteBusy ? tr('Joining…') : tr('Join with invite')}
              </button>
            </div>
            <div className="modal-actions">
              <button className="secondary" onClick={() => setDiscoverOpen(false)}>
                {tr('Close')}
              </button>
            </div>
          </div>
        </div>
      )}

      {createOpen && (
        <div className="modal-backdrop" onClick={() => setCreateOpen(false)}>
          <form className="modal" onClick={(e) => e.stopPropagation()} onSubmit={createCommunity}>
            <h2>{tr('Create a community')}</h2>
            <label>
              {tr('Name')}
              <input value={newName} onChange={(e) => setNewName(e.target.value)} placeholder="Gaming" autoFocus />
            </label>
            <label>
              {tr('Description')}
              <input value={newDesc} onChange={(e) => setNewDesc(e.target.value)} placeholder={tr('A federated gaming community')} />
            </label>
            <label>
              {tr('Join policy')}
              <select value={newPolicy} onChange={(e) => setNewPolicy(e.target.value)}>
                <option value="open">{tr('Open — anyone on this server can join')}</option>
                <option value="invite">{tr('Invite only')}</option>
                <option value="approval">{tr('Approval required')}</option>
              </select>
            </label>
            <div className="modal-actions">
              <button type="button" className="secondary" onClick={() => setCreateOpen(false)}>
                {tr('Cancel')}
              </button>
              <button type="submit" className="primary" disabled={creating || !newName.trim()}>
                {creating ? tr('Creating…') : tr('Create')}
              </button>
            </div>
          </form>
        </div>
      )}

      {editingChannel && community && (
        <ChannelSettingsModal
          api={api}
          community={community}
          channel={editingChannel}
          onClose={() => setEditingChannel(null)}
          onSaved={async (updated) => {
            setEditingChannel(null);
            try {
              const desc = await api.getCommunity(community.community_id);
              setCommunity(desc.community);
            } catch {
              setCommunity((cur) => cur ? { ...cur, channels: cur.channels.map((c) => c.channel_id === updated.channel_id ? updated : c) } : cur);
            }
            showToast(tr('Channel updated'));
          }}
          showToast={showToast}
        />
      )}

      {scheduleOpen && (
        <ScheduledMessagesModal
          api={api}
          channelId={selectedChannel?.channel_id ?? null}
          channelName={selectedChannel?.name}
          canSchedule={!!selectedChannel && (draft.trim().length > 0 || pendingAttachments.length > 0)}
          draftPreview={draft.trim() || (pendingAttachments.length > 0 ? `${pendingAttachments.length} attachment(s)` : '')}
          onSchedule={scheduleFromComposer}
          onClose={() => setScheduleOpen(false)}
          showToast={showToast}
        />
      )}

      {searchOpen && community && (
        <SearchModal
          api={api}
          communityId={community.community_id}
          onClose={() => setSearchOpen(false)}
          onSelect={openSearchResult}
        />
      )}

      {pinnedOpen && community && (
        <PinnedMessagesModal
          api={api}
          communityId={community.community_id}
          onClose={() => setPinnedOpen(false)}
          onSelect={openPinnedMessage}
        />
      )}

      {threadRootId && selectedChannel && (
        <div
          className="modal-backdrop"
          onClick={() => {
            setThreadRootId(null);
            setThreadEvents([]);
          }}
        >
          <div
            className="modal settings-modal thread-modal"
            role="dialog"
            aria-modal="true"
            onClick={(e) => e.stopPropagation()}
          >
            <div className="thread-modal-head">
              <h2>
                <UiIcon name="mail" size={16} /> {tr('Thread')}
              </h2>
              <div className="inline-actions">
                <button type="button" className="secondary small" onClick={toggleThreadMute}>
                  {threadMuted ? tr('Unmute thread') : tr('Mute thread')}
                </button>
                <button
                  type="button"
                  className="secondary small"
                  onClick={() => {
                    setThreadRootId(null);
                    setThreadEvents([]);
                  }}
                >
                  {tr('Close')}
                </button>
              </div>
            </div>
            <p className="modal-sub">
              {tr('Thread in #{name}', { name: selectedChannel.name })}
            </p>
            {threadLoading && threadMessages.length === 0 && <p className="field-hint">{tr('Loading…')}</p>}
            {!threadLoading && threadMessages.length === 0 && (
              <p className="field-hint">{tr('Message not found in loaded history.')}</p>
            )}
            <div className="thread-messages">
              {threadMessages.map((msg, idx) => (
                <div key={msg.id} className={`thread-msg ${idx === 0 ? 'thread-root' : ''}`}>
                  {msg.forwardedFrom && !msg.redacted && (
                    <div className="msg-forwarded">
                      <UiIcon name="forward" size={12} />
                      <span>{tr('Forwarded from {name}', { name: msg.forwardedFrom.display_name })}</span>
                      {msg.forwardedFrom.channel_name && (
                        <span className="msg-forwarded-origin">#{msg.forwardedFrom.channel_name}</span>
                      )}
                      {msg.forwardedFrom.community_name && (
                        <span className="msg-forwarded-origin">{msg.forwardedFrom.community_name}</span>
                      )}
                    </div>
                  )}
                  <div className="msg-head">
                    <span className="msg-author">{msg.displayName}</span>
                    {msg.isBot && <span className="badge bot-badge">{tr('BOT')}</span>}
                    <span className="msg-time">{formatTime(msg.createdAt)}</span>
                    {msg.edited && <span className="msg-edited">{tr('(edited)')}</span>}
                    {msg.actorSigned && (
                      <span className="msg-signed-icon" title={tr("Signed with the author's identity key")}>
                        <UiIcon name="shield" size={11} />
                      </span>
                    )}
                    {msg.pinned && (
                      <span className="msg-pinned-badge">
                        <UiIcon name="pin" size={11} /> {tr('Pinned')}
                      </span>
                    )}
                  </div>
                  <div className="msg-content">
                    {msg.redacted ? (
                      <em>{tr('(deleted message)')}</em>
                    ) : (
                      renderMessageContent(msg.content, members, me.handle, community?.roles ?? [], assetContext)
                    )}
                  </div>
                  {!msg.redacted && msg.attachments.length > 0 && (
                    <div className="msg-attachments">
                      {msg.attachments.map((att) => (
                        <AttachmentPreview
                          key={att.attachment_id}
                          filename={att.filename}
                          contentType={att.content_type}
                          loadBlob={() => api.downloadAttachment(att.attachment_id)}
                        />
                      ))}
                    </div>
                  )}
                </div>
              ))}
            </div>
            <form className="composer thread-composer" onSubmit={sendThreadReply}>
              <input
                value={threadDraft}
                onChange={(e) => onThreadDraftChange(e.target.value)}
                placeholder={tr('Reply in thread…')}
                disabled={threadSending}
              />
              <button className="primary" type="submit" disabled={threadSending || !threadDraft.trim()}>
                {threadSending ? '…' : tr('Send')}
              </button>
            </form>
          </div>
        </div>
      )}

      {groupMembersOpen && dmConversation && e2eeRef.current && (
        <GroupMembersModal
          api={api}
          manager={e2eeRef.current}
          conversation={dmConversation}
          selfHandle={me.handle}
          currentDeviceId={session.device.device_id}
          onChanged={() => {
            const mgr = e2eeRef.current;
            if (mgr) setDmSnapshot(mgr.snapshot());
          }}
          showToast={showToast}
          onClose={() => setGroupMembersOpen(false)}
        />
      )}

      {verifyOpen && dmConversation && (
        <DeviceVerificationModal
          api={api}
          peerHandles={
            dmConversation.members.filter((m) => m !== me.handle).length > 0
              ? dmConversation.members.filter((m) => m !== me.handle)
              : [dmConversation.peerHandle]
          }
          onClose={() => setVerifyOpen(false)}
        />
      )}

      {bookmarksOpen && (
        <BookmarksModal api={api} onClose={() => setBookmarksOpen(false)} onSelect={openBookmark} />
      )}

      {profileHandle && (
        <ProfileModal
          api={api}
          handle={profileHandle}
          community={community}
          members={members}
          me={me}
          onClose={() => setProfileHandle(null)}
          onMessage={(handle) => void startDmWithHandle(handle)}
        />
      )}

      {accountOpen && (
        <AccountSecurityModal
          api={api}
          me={me}
          deviceId={session.device.device_id}
          onRefreshUser={refreshMe}
          onLogout={onLogout}
          onDeviceRevoked={(revokedId) => {
            const mgr = e2eeRef.current;
            if (!mgr) return;
            void mgr.removeOwnDeviceFromConversations(revokedId).then((removed) => {
              if (removed > 0) setDmSnapshot(mgr.snapshot());
            });
          }}
          onCreateE2EEBackup={createE2EEBackup}
          onRestoreE2EEBackup={restoreE2EEBackup}
          onClose={() => setAccountOpen(false)}
          showToast={showToast}
        />
      )}

      {forwardingMsg && (
        <ForwardModal
          api={api}
          message={forwardingMsg}
          communities={communities}
          currentCommunityId={community?.community_id}
          currentChannelId={selectedChannelId ?? undefined}
          onSend={forwardMessageTo}
          onClose={() => setForwardingMsg(null)}
          showToast={showToast}
        />
      )}

      {reportingMsg && (
        <ReportModal
          api={api}
          message={reportingMsg}
          onClose={() => setReportingMsg(null)}
          showToast={showToast}
        />
      )}

      {communitySettingsOpen && community && canOpenCommunitySettings && (
        <CommunitySettingsModal
          api={api}
          community={community}
          me={me}
          onUpdated={async (c) => {
            setCommunity(c);
            await refreshCommunities();
          }}
          onDeleted={async () => {
            setCommunitySettingsOpen(false);
            if (selectedChannelRef.current) {
              sendWs('unsubscribe_channel', { channel_id: selectedChannelRef.current });
            }
            selectedCommunityRef.current = null;
            selectedChannelRef.current = null;
            setCommunity(null);
            setMembers([]);
            setSelectedCommunityId(null);
            setSelectedChannelId(null);
            const list = await refreshCommunities();
            if (list.length > 0) selectCommunity(list[0].community_id);
            showToast(tr('Community deleted'));
          }}
          onAssetsChanged={() => {
            if (selectedCommunityRef.current) void refreshCommunityAssets(selectedCommunityRef.current);
          }}
          onOpenMessage={openReportedMessage}
          onClose={() => setCommunitySettingsOpen(false)}
          showToast={showToast}
        />
      )}

      {invitePrompt && invitePreview && (
        <div className="modal-backdrop" onClick={cancelInvitePrompt}>
          <div className="modal invite-modal" onClick={(e) => e.stopPropagation()}>
            <h2>{tr('You are invited to join')}</h2>
            <div className="invite-preview">
              <div className="avatar">{initials(invitePreview.name)}</div>
              <div className="invite-preview-meta">
                <div className="invite-preview-name">{invitePreview.name}</div>
                <div className="discover-handle">
                  {invitePreview.handle} · {tr('{count} members', { count: invitePreview.member_count })}
                </div>
                {invitePreview.description && <div className="discover-desc">{invitePreview.description}</div>}
              </div>
            </div>
            {invitePreview.join_policy === 'approval' && (
              <p className="field-hint">{tr('This community requires approval before you can join.')}</p>
            )}
            {inviteError && <div className="auth-error">{inviteError}</div>}
            <div className="modal-actions">
              <button type="button" className="secondary" onClick={cancelInvitePrompt}>
                {tr('Cancel')}
              </button>
              <button type="button" className="primary" disabled={inviteJoinBusy} onClick={acceptInvitePrompt}>
                {inviteJoinBusy ? tr('Joining…') : tr('Join community')}
              </button>
            </div>
          </div>
        </div>
      )}

      {dmCall && (
        <div className={`dm-call-overlay media-${dmCall.media} status-${dmCall.status}`}>
          <div className={`dm-call-videos ${Object.values(dmCall.peers).filter((p) => p.remoteStream).length > 1 ? 'multi' : ''}`}>
            {Object.values(dmCall.peers).map((peer) =>
              peer.remoteStream ? (
                <video
                  key={peer.handle}
                  className="dm-call-remote"
                  autoPlay
                  playsInline
                  title={peer.handle}
                  ref={(el) => {
                    if (el) el.srcObject = peer.remoteStream ?? null;
                  }}
                />
              ) : null,
            )}
            {dmCall.media === 'video' && dmCall.localStream && (
              <video
                className="dm-call-local"
                autoPlay
                playsInline
                muted
                ref={(el) => {
                  if (el) el.srcObject = dmCall.localStream ?? null;
                }}
              />
            )}
          </div>
          <div className="dm-call-info">
            <div className="dm-call-peer">
              {dmCall.direction === 'incoming' && dmCall.status === 'incoming'
                ? dmCall.caller ?? Object.keys(dmCall.peers)[0]
                : Object.keys(dmCall.peers).length > 1
                  ? tr('{count} participants', { count: Object.keys(dmCall.peers).length + 1 })
                  : Object.keys(dmCall.peers)[0] ??
                    (dmCall.invitees.length === 1
                      ? dmCall.invitees[0]
                      : tr('{count} participants', { count: dmCall.invitees.length + 1 }))}
            </div>
            <div className="dm-call-status">
              {dmCall.direction === 'incoming' && dmCall.status === 'incoming'
                ? tr('Incoming {media} call', { media: dmCall.media === 'video' ? tr('video') : tr('voice') })
                : dmCall.status === 'ringing'
                  ? tr('Calling…')
                  : dmCall.status === 'connecting'
                    ? tr('Connecting…')
                    : dmCall.status === 'active'
                      ? tr('In call')
                      : tr('Incoming call')}
            </div>
          </div>
          <div className="dm-call-actions">
            {dmCall.direction === 'incoming' && dmCall.status === 'incoming' ? (
              <>
                <button type="button" className="primary small" onClick={() => void acceptDmCall()}>
                  {tr('Accept call')}
                </button>
                <button type="button" className="danger small" onClick={declineDmCall}>
                  {tr('Decline')}
                </button>
              </>
            ) : (
              <>
                <button type="button" className="secondary small" onClick={toggleDmMute}>
                  {dmCall.muted ? tr('Unmute') : tr('Mute')}
                </button>
                {dmCall.media === 'video' && (
                  <button type="button" className="secondary small" onClick={toggleDmVideo}>
                    {dmCall.videoEnabled ? tr('Camera off') : tr('Camera on')}
                  </button>
                )}
                <select
                  className="dm-noise-select"
                  value={noiseMode}
                  onChange={(e) => changeNoiseMode(e.target.value as NoiseMode)}
                  aria-label={tr('Noise filter')}
                  title={tr('Noise filter')}
                >
                  <option value="off">{tr('Off')}</option>
                  <option value="standard">{tr('Standard')}</option>
                  <option value="strong">{tr('Strong (RNNoise)')}</option>
                </select>
                <button type="button" className="danger small" onClick={hangupDmCall}>
                  {tr('Hang up')}
                </button>
              </>
            )}
          </div>
        </div>
      )}

      {appsOpen && (
        <DeveloperAppsModal api={api} showToast={showToast} onClose={() => setAppsOpen(false)} />
      )}

      {accountsOpen && (
        <AccountsModal
          accounts={accounts}
          current={session}
          onSwitch={onSwitchAccount}
          onAdd={onAddAccount}
          onRemove={onRemoveAccount}
          onClose={() => setAccountsOpen(false)}
        />
      )}

      {toast && <div className="toast">{toast}</div>}
    </div>
  );
}

// ---------------- Account security ----------------

function AccountSecurityModal({
  api,
  me,
  deviceId,
  onRefreshUser,
  onLogout,
  onDeviceRevoked,
  onCreateE2EEBackup,
  onRestoreE2EEBackup,
  onClose,
  showToast,
}: {
  api: Api;
  me: User;
  deviceId: string;
  onRefreshUser: () => Promise<void>;
  onLogout: () => void;
  onDeviceRevoked?: (deviceId: string) => void;
  onCreateE2EEBackup: (passphrase: string) => Promise<void>;
  onRestoreE2EEBackup: (passphrase: string) => Promise<void>;
  onClose: () => void;
  showToast: (msg: string) => void;
}) {
  const { t: tr } = useI18n();
  const [currentPassword, setCurrentPassword] = useState('');
  const [newPassword, setNewPassword] = useState('');
  const [pwBusy, setPwBusy] = useState(false);
  const [mfaSecret, setMfaSecret] = useState<{ secret: string; otpauth_uri: string } | null>(null);
  const [mfaCode, setMfaCode] = useState('');
  const [mfaBusy, setMfaBusy] = useState(false);
  const [disablePassword, setDisablePassword] = useState('');
  const [recoveryCodes, setRecoveryCodes] = useState<string[] | null>(null);
  const [deletePassword, setDeletePassword] = useState('');
  const [displayNameDraft, setDisplayNameDraft] = useState(me.display_name);
  const [bioDraft, setBioDraft] = useState(me.bio ?? '');
  const [presenceDraft, setPresenceDraft] = useState(me.presence_status || 'online');
  const [statusTextDraft, setStatusTextDraft] = useState(me.status_text ?? '');
  const [statusEmojiDraft, setStatusEmojiDraft] = useState(me.status_emoji ?? '');
  const [profileBusy, setProfileBusy] = useState(false);
  const [avatarBusy, setAvatarBusy] = useState(false);
  const avatarInputRef = useRef<HTMLInputElement | null>(null);
  const [notifPermission, setNotifPermission] = useState<string>(() =>
    typeof Notification === 'undefined' ? 'unsupported' : Notification.permission,
  );
  const [devices, setDevices] = useState<UserDevice[] | null>(null);
  const [deviceBusy, setDeviceBusy] = useState<string | null>(null);
  const [notifySettingsOpen, setNotifySettingsOpen] = useState(false);
  const [notificationSound, setNotificationSound] = useState<NotificationSoundName>(() => loadNotificationSound());
  const [backupInfo, setBackupInfo] = useState<{
    exists: boolean;
    size_bytes?: number;
    sha256?: string;
    kdf?: string;
    iterations?: number;
    format_version?: number;
    updated_at?: string;
  } | null>(null);
  const [backupPassphrase, setBackupPassphrase] = useState('');
  const [backupBusy, setBackupBusy] = useState<string | null>(null);
  const [appearance, setAppearanceState] = useState<Appearance>(() => loadAppearance());

  function updateAppearance(patch: Partial<Appearance>) {
    const next = { ...appearance, ...patch };
    setAppearanceState(next);
    saveAppearance(next);
  }
  const [pushSubscriptions, setPushSubscriptions] = useState<
    { subscription_id: string; provider: string; device_id: string; endpoint: string; created_at: string }[] | null
  >(null);
  const [pushBusy, setPushBusy] = useState(false);
  const pushSupported =
    typeof window !== 'undefined' && 'serviceWorker' in navigator && 'PushManager' in window;

  useEffect(() => {
    api
      .listPushSubscriptions()
      .then((res) => setPushSubscriptions(res.subscriptions))
      .catch(() => setPushSubscriptions([]));
  }, [api]);

  async function enablePush() {
    if (!pushSupported) return;
    setPushBusy(true);
    try {
      if (typeof Notification !== 'undefined' && Notification.permission !== 'granted') {
        const permission = await Notification.requestPermission();
        setNotifPermission(permission);
        if (permission !== 'granted') {
          showToast(tr('Notifications not enabled'));
          return;
        }
      }
      const reg = await navigator.serviceWorker.getRegistration();
      if (!reg) {
        throw new Error(tr('Service worker is not ready (use HTTPS or localhost)'));
      }
      const { public_key } = await api.getPushKey();
      const padded = public_key.replace(/-/g, '+').replace(/_/g, '/') + '='.repeat((4 - (public_key.length % 4)) % 4);
      const bin = atob(padded);
      const keyBytes = new Uint8Array(bin.length);
      for (let i = 0; i < bin.length; i++) keyBytes[i] = bin.charCodeAt(i);
      let sub = await reg.pushManager.getSubscription();
      if (!sub) {
        sub = await reg.pushManager.subscribe({
          userVisibleOnly: true,
          applicationServerKey: keyBytes as unknown as BufferSource,
        });
      }
      const json = sub.toJSON();
      const keys = json.keys;
      if (!keys?.p256dh || !keys?.auth) throw new Error(tr('Push subscription keys are missing'));
      const res = await api.registerPushSubscription({
        device_id: deviceId,
        provider: 'webpush',
        endpoint: sub.endpoint,
        keys: { p256dh: keys.p256dh, auth: keys.auth },
      });
      setPushSubscriptions((prev) => [
        ...(prev ?? []).filter((s) => s.subscription_id !== res.subscription.subscription_id),
        { ...res.subscription, endpoint: sub!.endpoint },
      ]);
      showToast(tr('Background push notifications enabled'));
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : err instanceof Error ? err.message : tr('Failed to enable push notifications'));
    } finally {
      setPushBusy(false);
    }
  }

  async function disablePush() {
    if (!pushSupported) return;
    setPushBusy(true);
    try {
      const reg = await navigator.serviceWorker.getRegistration();
      const sub = reg ? await reg.pushManager.getSubscription() : null;
      const endpoint = sub?.endpoint;
      if (sub) await sub.unsubscribe().catch(() => {});
      for (const item of pushSubscriptions ?? []) {
        if (item.provider === 'webpush' && item.device_id === deviceId && (!endpoint || item.endpoint === endpoint)) {
          await api.deletePushSubscription(item.subscription_id).catch(() => {});
        }
      }
      setPushSubscriptions((prev) => (prev ?? []).filter((s) => !(s.provider === 'webpush' && s.device_id === deviceId)));
      showToast(tr('Background push notifications disabled'));
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to disable push notifications'));
    } finally {
      setPushBusy(false);
    }
  }

  const loadDevices = useCallback(async () => {
    try {
      const res = await api.listDevices();
      setDevices(res.devices);
    } catch {
      setDevices([]);
    }
  }, [api]);

  useEffect(() => {
    loadDevices();
  }, [loadDevices]);

  useEffect(() => {
    let cancelled = false;
    api
      .getE2EEBackupInfo()
      .then((info) => {
        if (!cancelled) setBackupInfo(info);
      })
      .catch(() => {
        if (!cancelled) setBackupInfo({ exists: false });
      });
    return () => {
      cancelled = true;
    };
  }, [api]);

  async function revokeDevice(deviceId: string, name: string) {
    if (!window.confirm(tr('Sign out and revoke device {name}?', { name }))) return;
    setDeviceBusy(deviceId);
    try {
      await api.revokeDevice(deviceId);
      onDeviceRevoked?.(deviceId);
      showToast(tr('Device revoked'));
      await loadDevices();
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to revoke device'));
    } finally {
      setDeviceBusy(null);
    }
  }

  async function createBackup() {
    if (backupPassphrase.length < 8) return;
    setBackupBusy('create');
    try {
      await onCreateE2EEBackup(backupPassphrase);
      setBackupPassphrase('');
      showToast(tr('Encrypted backup saved'));
      setBackupInfo(await api.getE2EEBackupInfo());
    } catch (err) {
      showToast(err instanceof Error ? err.message : tr('Failed to create encrypted backup'));
    } finally {
      setBackupBusy(null);
    }
  }

  async function restoreBackup() {
    if (backupPassphrase.length < 8) return;
    if (!window.confirm(tr('Replace local E2EE state with the server backup?'))) return;
    setBackupBusy('restore');
    try {
      await onRestoreE2EEBackup(backupPassphrase);
      setBackupPassphrase('');
      showToast(tr('E2EE backup restored'));
      setBackupInfo(await api.getE2EEBackupInfo());
    } catch (err) {
      showToast(err instanceof Error ? err.message : tr('Failed to restore encrypted backup'));
    } finally {
      setBackupBusy(null);
    }
  }

  async function deleteBackup() {
    if (!window.confirm(tr('Delete the encrypted E2EE backup from the server?'))) return;
    setBackupBusy('delete');
    try {
      await api.deleteE2EEBackup();
      setBackupInfo({ exists: false });
      showToast(tr('Encrypted backup deleted'));
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to delete encrypted backup'));
    } finally {
      setBackupBusy(null);
    }
  }

  async function requestNotificationPermission() {
    if (typeof Notification === 'undefined') return;
    try {
      const result = await Notification.requestPermission();
      setNotifPermission(result);
      showToast(result === 'granted' ? tr('Notifications enabled') : tr('Notifications not enabled'));
    } catch {
      showToast(tr('Failed to request notification permission'));
    }
  }

  function sendTestNotification() {
    if (typeof Notification === 'undefined' || Notification.permission !== 'granted') return;
    try {
      new Notification('Linoa', {
        body: tr('Notifications are working.'),
        icon: '/icons/icon-192.png',
        badge: '/icons/icon-192.png',
      });
    } catch {
      showToast(tr('Failed to send test notification'));
    }
  }

  async function changePassword() {
    if (!currentPassword || !newPassword) return;
    setPwBusy(true);
    try {
      await api.changePassword(currentPassword, newPassword);
      setCurrentPassword('');
      setNewPassword('');
      showToast(tr('Password changed — other sessions were signed out'));
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to change password'));
    } finally {
      setPwBusy(false);
    }
  }

  async function startMfaSetup() {
    setMfaBusy(true);
    try {
      const res = await api.totpSetup();
      setMfaSecret(res);
      setMfaCode('');
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to start MFA setup'));
    } finally {
      setMfaBusy(false);
    }
  }

  async function enableMfa() {
    if (!mfaCode.trim()) return;
    setMfaBusy(true);
    try {
      const res = await api.totpEnable(mfaCode.trim());
      setRecoveryCodes(res.recovery_codes);
      setMfaSecret(null);
      setMfaCode('');
      await onRefreshUser();
      showToast(tr('MFA enabled — save your recovery codes'));
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to enable MFA'));
    } finally {
      setMfaBusy(false);
    }
  }

  async function disableMfa() {
    if (!disablePassword) return;
    setMfaBusy(true);
    try {
      await api.totpDisable(disablePassword);
      setDisablePassword('');
      setRecoveryCodes(null);
      await onRefreshUser();
      showToast(tr('MFA disabled'));
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to disable MFA'));
    } finally {
      setMfaBusy(false);
    }
  }

  async function rotateCodes() {
    try {
      const res = await api.rotateRecoveryCodes();
      setRecoveryCodes(res.recovery_codes);
      showToast(tr('New recovery codes generated'));
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to generate recovery codes'));
    }
  }

  async function onAvatarFile(e: React.ChangeEvent<HTMLInputElement>) {
    const file = e.target.files?.[0];
    e.target.value = '';
    if (!file) return;
    setAvatarBusy(true);
    try {
      const ref = await api.uploadAttachment(file);
      await api.setAvatar(ref.attachment_id);
      await onRefreshUser();
      showToast(tr('Avatar updated'));
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to update avatar'));
    } finally {
      setAvatarBusy(false);
    }
  }

  async function removeAvatar() {
    setAvatarBusy(true);
    try {
      await api.setAvatar(null);
      await onRefreshUser();
      showToast(tr('Avatar removed'));
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to remove avatar'));
    } finally {
      setAvatarBusy(false);
    }
  }

  async function saveProfile() {
    const name = displayNameDraft.trim();
    if (Array.from(name).length < 1 || Array.from(name).length > 64) {
      showToast(tr('Display name must be 1-64 characters'));
      return;
    }
    if (Array.from(bioDraft).length > 500) {
      showToast(tr('Bio must be at most 500 characters'));
      return;
    }
    setProfileBusy(true);
    try {
      await api.updateProfile({
        display_name: name,
        bio: bioDraft,
        presence_status: presenceDraft,
        status_text: statusTextDraft,
        status_emoji: statusEmojiDraft,
      });
      setDisplayNameDraft(name);
      await onRefreshUser();
      showToast(tr('Profile updated'));
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to update profile'));
    } finally {
      setProfileBusy(false);
    }
  }

  async function changeDmPolicy(policy: string) {
    try {
      await api.updateDMPolicy(policy as 'open' | 'requests' | 'closed');
      await onRefreshUser();
      showToast(tr('DM policy updated'));
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to update DM policy'));
    }
  }

  async function deleteAccount() {
    if (!deletePassword) return;
    if (!window.confirm(tr('Delete your account permanently? This cannot be undone.'))) return;
    try {
      await api.deleteAccount(deletePassword);
      onLogout();
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to delete account'));
    }
  }

  return (
    <div className="modal-backdrop" onClick={onClose}>
      <div className="modal settings-modal" onClick={(e) => e.stopPropagation()}>
        <h2>{tr('Account security')}</h2>
        <p className="modal-sub">{me.handle}</p>

        <section className="settings-section">
          <h3>{tr('Profile')}</h3>
          <label>
            {tr('Display name')}
            <input
              value={displayNameDraft}
              onChange={(e) => setDisplayNameDraft(e.target.value)}
              maxLength={64}
              placeholder={tr('Display name')}
            />
          </label>
          <label>
            {tr('Bio')}
            <textarea
              value={bioDraft}
              onChange={(e) => setBioDraft(e.target.value)}
              maxLength={500}
              rows={3}
              placeholder={tr('Tell people a little about yourself')}
            />
          </label>
          <label>
            {tr('Presence')}
            <select value={presenceDraft} onChange={(e) => setPresenceDraft(e.target.value)}>
              <option value="online">{tr('Online')}</option>
              <option value="idle">{tr('Idle')}</option>
              <option value="dnd">{tr('Do not disturb')}</option>
              <option value="invisible">{tr('Invisible')}</option>
            </select>
          </label>
          <div className="status-fields">
            <label>
              {tr('Status emoji')}
              <input
                value={statusEmojiDraft}
                onChange={(e) => setStatusEmojiDraft(e.target.value)}
                maxLength={8}
                placeholder="🎧"
              />
            </label>
            <label>
              {tr('Custom status')}
              <input
                value={statusTextDraft}
                onChange={(e) => setStatusTextDraft(e.target.value)}
                maxLength={128}
                placeholder={tr('What are you doing?')}
              />
            </label>
          </div>
          <div className="inline-actions">
            <button type="button" className="primary small" disabled={profileBusy} onClick={saveProfile}>
              {profileBusy ? tr('Saving…') : tr('Save profile')}
            </button>
            <span className="field-hint">{Array.from(bioDraft).length}/500</span>
          </div>
        </section>

        <section className="settings-section">
          <h3>{tr('Avatar')}</h3>
          <div className="inline-actions">
            <UserAvatar api={api} handle={me.handle} displayName={me.display_name} avatar={me.avatar} className="avatar small" />
            <input
              ref={avatarInputRef}
              type="file"
              accept="image/png,image/jpeg,image/webp"
              style={{ display: 'none' }}
              onChange={onAvatarFile}
            />
            <button
              type="button"
              className="secondary small"
              disabled={avatarBusy}
              onClick={() => avatarInputRef.current?.click()}
            >
              {avatarBusy ? tr('Uploading…') : me.avatar ? tr('Change avatar') : tr('Upload avatar')}
            </button>
            {me.avatar && (
              <button type="button" className="secondary small" disabled={avatarBusy} onClick={removeAvatar}>
                {tr('Remove avatar')}
              </button>
            )}
          </div>
        </section>

        <section className="settings-section">
          <h3>{tr('Direct messages')}</h3>
          <p className="field-hint">
            {tr('End-to-end encrypted DMs use MLS. Unknown senders can be quarantined as message requests.')}
          </p>
          <label>
            {tr('Who can send you DMs')}
            <select value={me.dm_policy ?? 'open'} onChange={(e) => changeDmPolicy(e.target.value)}>
              <option value="open">{tr('Open — anyone')}</option>
              <option value="requests">{tr('Requests — quarantine unknown senders')}</option>
              <option value="closed">{tr('Closed — only people you have written to')}</option>
            </select>
          </label>
        </section>

        <section className="settings-section">
          <h3>{tr('Language')}</h3>
          <div className="inline-actions">
            <LangSwitch />
          </div>
        </section>

        <section className="settings-section">
          <h3>{tr('Notifications')}</h3>
          <p className="field-hint">
            {tr('Show browser notifications for new channel messages while this app is in the background or another channel is open.')}
          </p>
          {notifPermission === 'unsupported' && (
            <p className="field-hint">{tr('Notifications are not supported in this browser.')}</p>
          )}
          {notifPermission === 'denied' && (
            <p className="field-hint">{tr('Notifications are blocked in your browser settings.')}</p>
          )}
          {notifPermission === 'default' && (
            <div className="inline-actions">
              <button type="button" className="primary small" onClick={requestNotificationPermission}>
                {tr('Enable notifications')}
              </button>
            </div>
          )}
          {notifPermission === 'granted' && (
            <>
              <p className="field-hint">{tr('Notifications are enabled.')}</p>
              <div className="inline-actions">
                <button type="button" className="secondary small" onClick={sendTestNotification}>
                  {tr('Send test notification')}
                </button>
              </div>
            </>
          )}
          <label>
            {tr('Notification sound')}
            <select
              value={notificationSound}
              onChange={(e) => {
                const next = e.target.value as NotificationSoundName;
                setNotificationSound(next);
                saveNotificationSound(next);
                if (next !== 'none') playNotificationSound(next);
              }}
            >
              <option value="none">{tr('None')}</option>
              <option value="soft">{tr('Soft')}</option>
              <option value="chime">{tr('Chime')}</option>
              <option value="ping">{tr('Ping')}</option>
            </select>
          </label>
          <div className="inline-actions">
            <button type="button" className="secondary small" onClick={() => playNotificationSound(notificationSound)} disabled={notificationSound === 'none'}>
              {tr('Test sound')}
            </button>
            <button type="button" className="secondary small" onClick={() => setNotifySettingsOpen(true)}>
              {tr('Notification settings')}
            </button>
          </div>
          {pushSupported && (
            <>
              <p className="field-hint">
                {tr('Background push (Web Push) can wake this device even while the app is closed. Notifications must be allowed.')}
              </p>
              {(pushSubscriptions ?? []).some((s) => s.provider === 'webpush' && s.device_id === deviceId) ? (
                <div className="inline-actions">
                  <span className="field-hint">{tr('Background push is enabled on this device.')}</span>
                  <button type="button" className="secondary small" disabled={pushBusy} onClick={disablePush}>
                    {tr('Disable background push')}
                  </button>
                </div>
              ) : (
                <div className="inline-actions">
                  <button type="button" className="secondary small" disabled={pushBusy} onClick={enablePush}>
                    {pushBusy ? tr('Setting up…') : tr('Enable background push')}
                  </button>
                </div>
              )}
            </>
          )}
        </section>

        <section className="settings-section">
          <h3>{tr('Devices & sessions')}</h3>
          <p className="field-hint">
            {tr('Devices signed in to your account. Revoking a device signs it out and removes its E2EE keys.')}
          </p>
          {devices === null && <p className="field-hint">{tr('Loading…')}</p>}
          {devices !== null && devices.length === 0 && <p className="field-hint">{tr('No active devices.')}</p>}
          {devices !== null && devices.length > 0 && (
            <div className="device-list">
              {devices.map((entry) => {
                const d = entry.device;
                const activeSessions = entry.sessions.length;
                return (
                  <div className={`device-row ${entry.current ? 'current' : ''}`} key={d.device_id}>
                    <div className="device-meta">
                      <div className="device-name">
                        {d.name || tr('Unnamed device')}
                        {entry.current && <span className="badge">{tr('this device')}</span>}
                        {d.revoked && <span className="badge warn">{tr('revoked')}</span>}
                      </div>
                      <div className="device-sub">
                        {d.device_id} · {tr('Signed in {time}', { time: new Date(d.created_at).toLocaleString() })} ·{' '}
                        {tr('{count} sessions', { count: activeSessions })}
                      </div>
                    </div>
                    {!entry.current && !d.revoked && (
                      <button
                        type="button"
                        className="danger small"
                        disabled={deviceBusy === d.device_id}
                        onClick={() => revokeDevice(d.device_id, d.name || d.device_id)}
                      >
                        {tr('Revoke')}
                      </button>
                    )}
                  </div>
                );
              })}
            </div>
          )}
        </section>

        <section className="settings-section">
          <h3>{tr('Appearance')}</h3>
          <p className="field-hint">{tr('Customize the theme, accent color, and message density on this device.')}</p>
          <label>
            {tr('Theme')}
            <select value={appearance.theme} onChange={(e) => updateAppearance({ theme: e.target.value as ThemeName })}>
              <option value="dark">{tr('Dark')}</option>
              <option value="amoled">{tr('AMOLED Black')}</option>
              <option value="light">{tr('Light')}</option>
            </select>
          </label>
          <label>
            {tr('Accent color')}
            <select value={appearance.accent} onChange={(e) => updateAppearance({ accent: e.target.value as AccentName })}>
              <option value="mint">{tr('Mint')}</option>
              <option value="violet">{tr('Violet')}</option>
              <option value="amber">{tr('Amber')}</option>
              <option value="rose">{tr('Rose')}</option>
              <option value="blue">{tr('Blue')}</option>
            </select>
          </label>
          <label>
            {tr('Density')}
            <select value={appearance.density} onChange={(e) => updateAppearance({ density: e.target.value as DensityName })}>
              <option value="comfortable">{tr('Comfortable')}</option>
              <option value="compact">{tr('Compact')}</option>
            </select>
          </label>
        </section>

        <section className="settings-section">
          <h3>{tr('Encrypted E2EE backup')}</h3>
          <p className="field-hint">
            {tr('Back up your E2EE identity keys, MLS group state, and DM history to the server as a passphrase-encrypted blob. The server cannot decrypt it. Anyone with the passphrase can restore your E2EE data.')}
          </p>
          {backupInfo === null && <p className="field-hint">{tr('Loading…')}</p>}
          {backupInfo !== null && backupInfo.exists && (
            <p className="field-hint">
              {tr('Backup available · {time} · {size}', {
                time: backupInfo.updated_at ? new Date(backupInfo.updated_at).toLocaleString() : '',
                size: `${Math.max(1, Math.round((backupInfo.size_bytes ?? 0) / 1024))} KB`,
              })}
            </p>
          )}
          {backupInfo !== null && !backupInfo.exists && (
            <p className="field-hint">{tr('No encrypted backup stored.')}</p>
          )}
          <label>
            {tr('Backup passphrase')}
            <input
              type="password"
              value={backupPassphrase}
              onChange={(e) => setBackupPassphrase(e.target.value)}
              placeholder={tr('at least 8 characters')}
              minLength={8}
              autoComplete="new-password"
            />
          </label>
          <div className="inline-actions">
            <button
              type="button"
              className="primary small"
              disabled={backupBusy !== null || backupPassphrase.length < 8}
              onClick={createBackup}
            >
              {backupBusy === 'create'
                ? tr('Saving…')
                : backupInfo?.exists
                  ? tr('Update backup')
                  : tr('Create backup')}
            </button>
            {backupInfo?.exists && (
              <button
                type="button"
                className="secondary small"
                disabled={backupBusy !== null || backupPassphrase.length < 8}
                onClick={restoreBackup}
              >
                {backupBusy === 'restore' ? tr('Restoring…') : tr('Restore from backup')}
              </button>
            )}
            {backupInfo?.exists && (
              <button
                type="button"
                className="danger small"
                disabled={backupBusy !== null}
                onClick={deleteBackup}
              >
                {tr('Delete backup')}
              </button>
            )}
          </div>
          <p className="field-hint">
            {tr('Restoring replaces E2EE state on this device with the backup. Keep your passphrase safe — it cannot be recovered.')}
          </p>
        </section>

        <section className="settings-section">
          <h3>{tr('Password')}</h3>
          <label>
            {tr('Current password')}
            <input type="password" value={currentPassword} onChange={(e) => setCurrentPassword(e.target.value)} />
          </label>
          <label>
            {tr('New password')}
            <input
              type="password"
              value={newPassword}
              onChange={(e) => setNewPassword(e.target.value)}
              placeholder={tr('at least 6 characters')}
              minLength={6}
            />
          </label>
          <div className="inline-actions">
            <button
              type="button"
              className="primary small"
              disabled={pwBusy || !currentPassword || !newPassword}
              onClick={changePassword}
            >
              {pwBusy ? tr('Saving…') : tr('Change password')}
            </button>
          </div>
        </section>

        <section className="settings-section">
          <h3>{tr('Two-factor authentication')}</h3>
          {me.mfa_enabled ? (
            <>
              <p className="field-hint">{tr('TOTP MFA is enabled. Enter your password to disable it.')}</p>
              <label>
                {tr('Password')}
                <input type="password" value={disablePassword} onChange={(e) => setDisablePassword(e.target.value)} />
              </label>
              <div className="inline-actions">
                <button type="button" className="secondary small" disabled={mfaBusy || !disablePassword} onClick={disableMfa}>
                  {tr('Disable MFA')}
                </button>
              </div>
            </>
          ) : mfaSecret ? (
            <>
              <p className="field-hint">{tr('Add this secret to your authenticator app, then enter the current 6-digit code.')}</p>
              <code className="secret-box">{mfaSecret.secret}</code>
              <p className="field-hint break-all">{mfaSecret.otpauth_uri}</p>
              <label>
                {tr('Code')}
                <input value={mfaCode} onChange={(e) => setMfaCode(e.target.value)} placeholder="123456" />
              </label>
              <div className="inline-actions">
                <button type="button" className="primary small" disabled={mfaBusy || !mfaCode.trim()} onClick={enableMfa}>
                  {tr('Enable MFA')}
                </button>
                <button type="button" className="secondary small" onClick={() => setMfaSecret(null)}>
                  {tr('Cancel')}
                </button>
              </div>
            </>
          ) : (
            <div className="inline-actions">
              <button type="button" className="primary small" disabled={mfaBusy} onClick={startMfaSetup}>
                {tr('Set up TOTP MFA')}
              </button>
            </div>
          )}
          <div className="inline-actions" style={{ marginTop: 8 }}>
            <button type="button" className="secondary small" onClick={rotateCodes}>
              {tr('Generate new recovery codes')}
            </button>
          </div>
          {recoveryCodes && (
            <div className="recovery-codes">
              <p className="field-hint">{tr('Save these one-time recovery codes now. They will not be shown again.')}</p>
              <div className="recovery-grid">
                {recoveryCodes.map((c) => (
                  <code key={c}>{c}</code>
                ))}
              </div>
            </div>
          )}
        </section>

        <section className="settings-section danger-zone">
          <h3>{tr('Delete account')}</h3>
          <p className="field-hint">
            {tr('You must transfer or delete owned communities first. The handle is retired and cannot be reused.')}
          </p>
          <label>
            {tr('Password')}
            <input type="password" value={deletePassword} onChange={(e) => setDeletePassword(e.target.value)} />
          </label>
          <div className="inline-actions">
            <button type="button" className="danger small" disabled={!deletePassword} onClick={deleteAccount}>
              {tr('Delete my account')}
            </button>
          </div>
        </section>

        <div className="modal-actions">
          <button type="button" className="secondary" onClick={onClose}>
            {tr('Close')}
          </button>
        </div>
      </div>
      {notifySettingsOpen && (
        <NotificationSettingsModal
          api={api}
          serverUrl={api.baseUrl}
          handle={me.handle}
          onClose={() => setNotifySettingsOpen(false)}
          showToast={showToast}
        />
      )}
    </div>
  );
}

// ---------------- Channel settings ----------------

const CHANNEL_SCOPED_PERMISSIONS: { id: string; label: string }[] = [
  { id: 'send_messages', label: 'Send messages' },
  { id: 'attach_files', label: 'Attach files' },
  { id: 'add_reactions', label: 'Add reactions' },
  { id: 'manage_messages', label: 'Manage messages' },
];

function ChannelSettingsModal({
  api,
  community,
  channel,
  onClose,
  onSaved,
  showToast,
}: {
  api: Api;
  community: Community;
  channel: Channel;
  onClose: () => void;
  onSaved: (updated: Channel) => Promise<void> | void;
  showToast: (msg: string) => void;
}) {
  const { t: tr } = useI18n();
  const [name, setName] = useState(channel.name);
  const [topic, setTopic] = useState(channel.topic ?? '');
  const [category, setCategory] = useState(channel.category ?? '');
  const [visibility, setVisibility] = useState(channel.visibility);
  const [allowedRoles, setAllowedRoles] = useState<string[]>(channel.allowed_roles ?? []);
  const [position, setPosition] = useState(String(channel.position));
  const [slowmodeSeconds, setSlowmodeSeconds] = useState(String(channel.slowmode_seconds ?? 0));
  const [overrides, setOverrides] = useState<ChannelOverride[]>(channel.overrides ?? []);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const roles = community.roles.filter((r) => r.role_id !== community.everyone_role_id);

  function toggleRole(roleId: string) {
    setAllowedRoles((prev) => (prev.includes(roleId) ? prev.filter((id) => id !== roleId) : [...prev, roleId]));
  }

  function overrideMode(roleId: string, permission: string): 'inherit' | 'allow' | 'deny' {
    const ov = overrides.find((o) => o.role_id === roleId);
    if (!ov) return 'inherit';
    if (ov.allow.includes(permission)) return 'allow';
    if (ov.deny.includes(permission)) return 'deny';
    return 'inherit';
  }

  function setOverrideMode(roleId: string, permission: string, mode: 'inherit' | 'allow' | 'deny') {
    setOverrides((prev) => {
      const existing = prev.find((o) => o.role_id === roleId) ?? { role_id: roleId, allow: [], deny: [] };
      let allow = existing.allow.filter((p) => p !== permission);
      let deny = existing.deny.filter((p) => p !== permission);
      if (mode === 'allow') allow = [...allow, permission];
      if (mode === 'deny') deny = [...deny, permission];
      const rest = prev.filter((o) => o.role_id !== roleId);
      if (allow.length === 0 && deny.length === 0) return rest;
      return [...rest, { role_id: roleId, allow, deny }];
    });
  }

  async function submit(e: React.FormEvent) {
    e.preventDefault();
    if (!name.trim() || busy) return;
    setBusy(true);
    setError(null);
    try {
      const pos = Number(position);
      if (!Number.isInteger(pos) || pos < 0) {
        setError(tr('Position must be a non-negative integer'));
        return;
      }
      const slow = Number(slowmodeSeconds);
      if (!Number.isInteger(slow) || slow < 0 || slow > 21600) {
        setError(tr('Slow mode must be between 0 and 21600 seconds'));
        return;
      }
      const res = await api.updateChannel(channel.channel_id, {
        name: name.trim(),
        topic,
        category: category.trim(),
        visibility,
        allowed_roles: visibility === 'restricted' ? allowedRoles : [],
        overrides,
        position: pos,
        slowmode_seconds: slow,
      });
      await onSaved(res.channel);
    } catch (err) {
      const message = err instanceof ApiError ? err.message : tr('Failed to update channel');
      setError(message);
      showToast(message);
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="modal-backdrop" onClick={onClose}>
      <form className="modal" onClick={(e) => e.stopPropagation()} onSubmit={submit}>
        <h2>{tr('Edit channel')}</h2>
        <p className="modal-sub">#{channel.name}</p>
        <label>
          {tr('Channel name')}
          <input value={name} onChange={(e) => setName(e.target.value)} maxLength={64} autoFocus />
        </label>
        <label>
          {tr('Topic (optional)')}
          <input value={topic} onChange={(e) => setTopic(e.target.value)} maxLength={500} placeholder={tr('What is this channel about?')} />
        </label>
        <label>
          {tr('Category')}
          <input value={category} onChange={(e) => setCategory(e.target.value)} maxLength={64} placeholder={tr('e.g. Information')} />
        </label>
        <label>
          {tr('Position (lower appears first)')}
          <input type="number" min={0} value={position} onChange={(e) => setPosition(e.target.value)} />
        </label>
        <label>
          {tr('Slow mode (seconds between messages; 0 = off)')}
          <input type="number" min={0} max={21600} value={slowmodeSeconds} onChange={(e) => setSlowmodeSeconds(e.target.value)} />
        </label>
        <label>
          {tr('Channel visibility')}
          <select value={visibility} onChange={(e) => setVisibility(e.target.value as Channel['visibility'])}>
            <option value="public">{tr('Public — everyone in the community')}</option>
            <option value="restricted">{tr('Restricted — selected roles only')}</option>
          </select>
        </label>
        {visibility === 'restricted' && (
          <div className="role-checks">
            <p className="field-hint">{tr('Roles that can view this channel (owners and channel managers always can).')}</p>
            {roles.length === 0 && <p className="field-hint">{tr('Create roles first to restrict a channel to specific roles.')}</p>}
            {roles.map((r) => (
              <label className="checkbox-row" key={r.role_id}>
                <input type="checkbox" checked={allowedRoles.includes(r.role_id)} onChange={() => toggleRole(r.role_id)} />
                <span>{r.name}</span>
              </label>
            ))}
          </div>
        )}
        <div className="override-block">
          <h4>{tr('Role permissions')}</h4>
          <p className="field-hint">
            {tr("Override channel permissions per role. Inherit uses the role's community-wide permission.")}
          </p>
          {community.roles.map((role) => {
            const ov = overrides.find((o) => o.role_id === role.role_id);
            const count = (ov?.allow.length ?? 0) + (ov?.deny.length ?? 0);
            return (
              <details className="override-row" key={role.role_id}>
                <summary>
                  {role.name}
                  {count > 0 ? ` · ${tr('{count} overrides', { count })}` : ''}
                </summary>
                <div className="override-grid">
                  {CHANNEL_SCOPED_PERMISSIONS.map((perm) => (
                    <label key={perm.id}>
                      {tr(perm.label)}
                      <select
                        value={overrideMode(role.role_id, perm.id)}
                        onChange={(e) => setOverrideMode(role.role_id, perm.id, e.target.value as 'inherit' | 'allow' | 'deny')}
                      >
                        <option value="inherit">{tr('Inherit')}</option>
                        <option value="allow">{tr('Allow')}</option>
                        <option value="deny">{tr('Deny')}</option>
                      </select>
                    </label>
                  ))}
                </div>
              </details>
            );
          })}
        </div>
        {error && <div className="auth-error">{error}</div>}
        <div className="modal-actions">
          <button type="button" className="secondary" onClick={onClose}>
            {tr('Cancel')}
          </button>
          <button type="submit" className="primary" disabled={busy || !name.trim()}>
            {busy ? tr('Saving…') : tr('Save')}
          </button>
        </div>
      </form>
    </div>
  );
}

// ---------------- Community settings ----------------

const ROLE_PERMISSION_OPTIONS: { id: string; label: string }[] = [
  { id: 'manage_community', label: 'Manage community' },
  { id: 'manage_channels', label: 'Manage channels' },
  { id: 'manage_roles', label: 'Manage roles' },
  { id: 'moderate_members', label: 'Moderate members' },
  { id: 'manage_join_requests', label: 'Manage join requests' },
  { id: 'manage_messages', label: 'Manage messages' },
  { id: 'create_invites', label: 'Create invites' },
  { id: 'send_messages', label: 'Send messages' },
  { id: 'attach_files', label: 'Attach files' },
  { id: 'add_reactions', label: 'Add reactions' },
  { id: 'mention_everyone', label: 'Mention everyone' },
];

function RolePermissionChecks({ value, onChange }: { value: string[]; onChange: (next: string[]) => void }) {
  const { t: tr } = useI18n();
  function toggle(id: string) {
    onChange(value.includes(id) ? value.filter((v) => v !== id) : [...value, id]);
  }
  return (
    <div className="role-perm-grid">
      {ROLE_PERMISSION_OPTIONS.map((perm) => (
        <label className="checkbox-row" key={perm.id}>
          <input type="checkbox" checked={value.includes(perm.id)} onChange={() => toggle(perm.id)} />
          <span>{tr(perm.label)}</span>
        </label>
      ))}
    </div>
  );
}

function CommunitySettingsModal({
  api,
  community,
  me,
  onUpdated,
  onDeleted,
  onAssetsChanged,
  onOpenMessage,
  onClose,
  showToast,
}: {
  api: Api;
  community: Community;
  me: User;
  onUpdated: (c: Community) => Promise<void> | void;
  onDeleted: () => Promise<void> | void;
  onAssetsChanged?: () => void;
  onOpenMessage?: (channelId: string, eventId: string) => void;
  onClose: () => void;
  showToast: (msg: string) => void;
}) {
  const { t: tr } = useI18n();
  const myPerms = new Set(community.permissions ?? []);
  const isOwner = community.owner === me.handle;
  const canManageCommunity = isOwner || myPerms.has('manage_community');
  const canManageRoles = isOwner || myPerms.has('manage_roles');
  const canManageMessages = isOwner || myPerms.has('manage_messages');
  const canModerate = isOwner || myPerms.has('moderate_members');
  const canManageInvites = isOwner || myPerms.has('create_invites') || myPerms.has('manage_community');
  const canManageJoinRequests = isOwner || myPerms.has('manage_join_requests') || myPerms.has('moderate_members');
  const assignableRoles = community.roles.filter((r) => r.role_id !== community.everyone_role_id);

  const [roles, setRoles] = useState<Role[]>(community.roles);
  const [roleBusy, setRoleBusy] = useState(false);
  const [newRoleName, setNewRoleName] = useState('');
  const [newRoleColor, setNewRoleColor] = useState('#8bf3e6');
  const [newRolePosition, setNewRolePosition] = useState('');
  const [newRoleMentionable, setNewRoleMentionable] = useState(true);
  const [newRolePerms, setNewRolePerms] = useState<string[]>(['send_messages']);
  const [editingRoleId, setEditingRoleId] = useState<string | null>(null);
  const [editRoleName, setEditRoleName] = useState('');
  const [editRoleColor, setEditRoleColor] = useState('#8bf3e6');
  const [editRolePosition, setEditRolePosition] = useState('0');
  const [editRoleMentionable, setEditRoleMentionable] = useState(true);
  const [editRolePerms, setEditRolePerms] = useState<string[]>([]);
  const [roleDrafts, setRoleDrafts] = useState<Record<string, string[]>>({});
  const [timeoutChoice, setTimeoutChoice] = useState<Record<string, string>>({});
  const [memberBusy, setMemberBusy] = useState<string | null>(null);
  const [name, setName] = useState(community.name);
  const [description, setDescription] = useState(community.description);
  const [visibility, setVisibility] = useState(community.visibility);
  const [joinPolicy, setJoinPolicy] = useState(community.join_policy);
  const [busy, setBusy] = useState(false);
  const [iconBusy, setIconBusy] = useState(false);
  const iconInputRef = useRef<HTMLInputElement | null>(null);
  const [joinRequests, setJoinRequests] = useState<any[] | null>(null);
  const [members, setMembers] = useState<any[] | null>(null);
  const [newOwner, setNewOwner] = useState('');
  const [transferBusy, setTransferBusy] = useState(false);
  const [deleteBusy, setDeleteBusy] = useState(false);
  const [invites, setInvites] = useState<Invite[] | null>(null);
  const [inviteMaxUses, setInviteMaxUses] = useState('');
  const [inviteExpiry, setInviteExpiry] = useState('never');
  const [inviteBusy, setInviteBusy] = useState(false);
  const [inviteCopiedId, setInviteCopiedId] = useState<string | null>(null);

  const loadInvites = useCallback(async () => {
    try {
      const res = await api.listInvites(community.community_id);
      setInvites(res.invites);
    } catch {
      setInvites([]);
    }
  }, [api, community.community_id]);

  const loadJoinRequests = useCallback(async () => {
    try {
      const res = await api.listJoinRequests(community.community_id);
      setJoinRequests(res.join_requests);
    } catch {
      setJoinRequests(null);
    }
  }, [api, community.community_id]);

  const loadMembers = useCallback(async () => {
    try {
      const res = await api.listMembers(community.community_id);
      setMembers(res.members);
    } catch {
      setMembers(null);
    }
  }, [api, community.community_id]);

  const loadRoles = useCallback(async () => {
    try {
      const res = await api.listRoles(community.community_id);
      setRoles(res.roles);
    } catch {
      setRoles(community.roles);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [api, community.community_id]);

  useEffect(() => {
    if (canManageJoinRequests) loadJoinRequests();
    if (canManageInvites) loadInvites();
    loadMembers();
    if (canManageRoles) loadRoles();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [loadJoinRequests, loadInvites, loadMembers, loadRoles]);

  async function save(e: React.FormEvent) {
    e.preventDefault();
    if (!name.trim() || busy) return;
    setBusy(true);
    try {
      const res = await api.updateCommunity(community.community_id, {
        name: name.trim(),
        description,
        visibility,
        join_policy: joinPolicy,
      });
      await onUpdated(res.community);
      showToast(tr('Community settings saved'));
      onClose();
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to save community settings'));
    } finally {
      setBusy(false);
    }
  }

  async function onIconFile(e: React.ChangeEvent<HTMLInputElement>) {
    const file = e.target.files?.[0];
    e.target.value = '';
    if (!file) return;
    setIconBusy(true);
    try {
      const ref = await api.uploadAttachment(file);
      const res = await api.updateCommunity(community.community_id, { icon_attachment_id: ref.attachment_id });
      await onUpdated(res.community);
      showToast(tr('Community icon updated'));
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to update icon'));
    } finally {
      setIconBusy(false);
    }
  }

  async function removeIcon() {
    setIconBusy(true);
    try {
      const res = await api.updateCommunity(community.community_id, { icon_attachment_id: '' });
      await onUpdated(res.community);
      showToast(tr('Community icon removed'));
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to remove icon'));
    } finally {
      setIconBusy(false);
    }
  }

  async function resolveRequest(requestId: string, approve: boolean) {
    try {
      if (approve) await api.approveJoinRequest(community.community_id, requestId);
      else await api.denyJoinRequest(community.community_id, requestId);
      showToast(approve ? tr('Join request approved') : tr('Join request denied'));
      await loadJoinRequests();
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to update join request'));
    }
  }

  async function createRole(e: React.FormEvent) {
    e.preventDefault();
    if (!newRoleName.trim() || roleBusy) return;
    let position: number | undefined;
    if (newRolePosition.trim() !== '') {
      const n = Number(newRolePosition);
      if (!Number.isInteger(n) || n < 0) {
        showToast(tr('Role position must be a non-negative integer'));
        return;
      }
      position = n;
    }
    setRoleBusy(true);
    try {
      const res = await api.createRole(community.community_id, {
        name: newRoleName.trim(),
        color: newRoleColor,
        mentionable: newRoleMentionable,
        permissions: newRolePerms,
        ...(position !== undefined ? { position } : {}),
      });
      setRoles((prev) => [...prev, res.role]);
      setNewRoleName('');
      setNewRolePosition('');
      setNewRolePerms(['send_messages']);
      showToast(tr('Role created'));
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to create role'));
    } finally {
      setRoleBusy(false);
    }
  }

  function startEditRole(role: Role) {
    setEditingRoleId(role.role_id);
    setEditRoleName(role.name);
    setEditRoleColor(role.color ?? '#8bf3e6');
    setEditRolePosition(String(role.position));
    setEditRoleMentionable(role.mentionable);
    setEditRolePerms([...role.permissions]);
  }

  async function saveEditRole(roleId: string) {
    if (!editRoleName.trim() || roleBusy) return;
    const n = Number(editRolePosition);
    if (!Number.isInteger(n) || n < 0) {
      showToast(tr('Role position must be a non-negative integer'));
      return;
    }
    setRoleBusy(true);
    try {
      const res = await api.updateRole(community.community_id, roleId, {
        name: editRoleName.trim(),
        color: editRoleColor,
        position: n,
        mentionable: editRoleMentionable,
        permissions: editRolePerms,
      });
      setRoles((prev) => prev.map((r) => (r.role_id === roleId ? res.role : r)));
      setEditingRoleId(null);
      showToast(tr('Role updated'));
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to update role'));
    } finally {
      setRoleBusy(false);
    }
  }

  async function deleteRole(role: Role) {
    if (!window.confirm(tr('Delete role {name}?', { name: role.name }))) return;
    setRoleBusy(true);
    try {
      await api.deleteRole(community.community_id, role.role_id);
      setRoles((prev) => prev.filter((r) => r.role_id !== role.role_id));
      showToast(tr('Role deleted'));
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to delete role'));
    } finally {
      setRoleBusy(false);
    }
  }

  function memberRoleDraft(member: any): string[] {
    if (roleDrafts[member.user.handle]) return roleDrafts[member.user.handle];
    return (member.roles as string[]).filter((id) => id !== community.everyone_role_id);
  }

  function toggleMemberRole(member: any, roleId: string) {
    const handle = member.user.handle as string;
    const cur = memberRoleDraft(member);
    const next = cur.includes(roleId) ? cur.filter((id) => id !== roleId) : [...cur, roleId];
    setRoleDrafts((prev) => ({ ...prev, [handle]: next }));
  }

  async function saveMemberRoles(member: any) {
    const handle = member.user.handle as string;
    setMemberBusy(handle);
    try {
      await api.updateMemberRoles(community.community_id, handle, memberRoleDraft(member));
      setRoleDrafts((prev) => {
        const next = { ...prev };
        delete next[handle];
        return next;
      });
      await loadMembers();
      showToast(tr('Member roles updated'));
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to update member roles'));
    } finally {
      setMemberBusy(null);
    }
  }

  async function timeoutMemberAction(member: any, minutes: number | null) {
    const handle = member.user.handle as string;
    setMemberBusy(handle);
    try {
      const until = minutes && minutes > 0 ? new Date(Date.now() + minutes * 60000).toISOString() : null;
      await api.timeoutMember(community.community_id, handle, until);
      await loadMembers();
      showToast(minutes ? tr('Member timed out') : tr('Timeout cleared'));
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to update timeout'));
    } finally {
      setMemberBusy(null);
    }
  }

  async function kickMemberAction(member: any) {
    const handle = member.user.handle as string;
    if (!window.confirm(tr('Kick {name} from this community?', { name: member.user.profile?.display_name || handle }))) return;
    setMemberBusy(handle);
    try {
      await api.kickMember(community.community_id, handle);
      await loadMembers();
      showToast(tr('Member kicked'));
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to kick member'));
    } finally {
      setMemberBusy(null);
    }
  }

  async function banMemberAction(member: any) {
    const handle = member.user.handle as string;
    if (!window.confirm(tr('Ban {name} from this community?', { name: member.user.profile?.display_name || handle }))) return;
    setMemberBusy(handle);
    try {
      await api.banMember(community.community_id, handle);
      await loadMembers();
      showToast(tr('Member banned'));
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to ban member'));
    } finally {
      setMemberBusy(null);
    }
  }

  async function transferOwnership() {
    if (!newOwner || transferBusy) return;
    if (!window.confirm(tr('Transfer ownership to {name}? You will lose owner permissions.', { name: newOwner }))) return;
    setTransferBusy(true);
    try {
      await api.transferOwnership(community.community_id, newOwner);
      const res = await api.getCommunity(community.community_id);
      await onUpdated(res.community);
      showToast(tr('Ownership transferred'));
      onClose();
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to transfer ownership'));
    } finally {
      setTransferBusy(false);
    }
  }

  async function deleteCommunity() {
    if (deleteBusy) return;
    if (!window.confirm(tr('Delete {name} permanently? All channels, messages, and memberships will be removed.', { name: community.name }))) return;
    setDeleteBusy(true);
    try {
      await api.deleteCommunity(community.community_id);
      await onDeleted();
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to delete community'));
    } finally {
      setDeleteBusy(false);
    }
  }

  async function createInvite() {
    if (inviteBusy) return;
    let maxUses: number | null = null;
    if (inviteMaxUses.trim()) {
      const n = Number(inviteMaxUses);
      if (!Number.isInteger(n) || n < 1) {
        showToast(tr('Max uses must be a positive integer'));
        return;
      }
      maxUses = n;
    }
    const hoursByKey: Record<string, number> = { '1h': 1, '24h': 24, '7d': 24 * 7, '30d': 24 * 30 };
    const hours = hoursByKey[inviteExpiry];
    const expires_at = hours ? new Date(Date.now() + hours * 3600 * 1000).toISOString() : null;
    setInviteBusy(true);
    try {
      const res = await api.createInvite(community.community_id, { max_uses: maxUses, expires_at });
      setInvites((prev) => [res.invite, ...(prev ?? [])]);
      setInviteMaxUses('');
      setInviteExpiry('never');
      showToast(tr('Invite created'));
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to create invite'));
    } finally {
      setInviteBusy(false);
    }
  }

  async function copyInvite(url: string, inviteId: string) {
    try {
      await navigator.clipboard.writeText(url);
      setInviteCopiedId(inviteId);
      window.setTimeout(() => setInviteCopiedId((cur) => (cur === inviteId ? null : cur)), 2000);
      showToast(tr('Invite link copied'));
    } catch {
      window.prompt(tr('Copy invite link'), url);
    }
  }

  async function revokeInvite(inv: Invite) {
    if (!window.confirm(tr('Revoke this invite? The link will stop working immediately.'))) return;
    try {
      await api.revokeInvite(community.community_id, inv.invite_id);
      setInvites((prev) => (prev ?? []).map((i) => (i.invite_id === inv.invite_id ? { ...i, revoked: true } : i)));
      showToast(tr('Invite revoked'));
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to revoke invite'));
    }
  }

  function inviteStatus(inv: Invite): { label: string; cls: string } {
    if (inv.revoked) return { label: tr('Revoked'), cls: 'bad' };
    if (inv.max_uses != null && inv.uses >= inv.max_uses) return { label: tr('Exhausted'), cls: 'bad' };
    if (inv.expires_at && new Date(inv.expires_at).getTime() <= Date.now()) {
      return { label: tr('Expired'), cls: 'bad' };
    }
    return { label: tr('Active'), cls: 'ok' };
  }

  return (
    <div className="modal-backdrop" onClick={onClose}>
      <form className="modal settings-modal" onClick={(e) => e.stopPropagation()} onSubmit={save}>
        <h2>{tr('Community settings')}</h2>
        <p className="modal-sub">{community.handle}</p>

        {canManageCommunity && (
          <>
            <label>
              {tr('Name')}
              <input value={name} onChange={(e) => setName(e.target.value)} maxLength={100} />
            </label>
            <label>
              {tr('Description')}
              <input value={description} onChange={(e) => setDescription(e.target.value)} maxLength={1000} />
            </label>
            <label>
              {tr('Visibility')}
              <select value={visibility} onChange={(e) => setVisibility(e.target.value)}>
                <option value="public">{tr('Public — listed in the directory')}</option>
                <option value="unlisted">{tr('Unlisted — joinable only by handle/invite')}</option>
              </select>
            </label>
            <label>
              {tr('Join policy')}
              <select value={joinPolicy} onChange={(e) => setJoinPolicy(e.target.value)}>
                <option value="open">{tr('Open')}</option>
                <option value="invite">{tr('Invite only')}</option>
                <option value="approval">{tr('Approval required')}</option>
              </select>
            </label>
          </>
        )}

        {canManageCommunity && (
        <section className="settings-section">
          <h3>{tr('Icon')}</h3>
          <div className="inline-actions">
            <input
              ref={iconInputRef}
              type="file"
              accept="image/png,image/jpeg,image/webp"
              style={{ display: 'none' }}
              onChange={onIconFile}
            />
            <button type="button" className="secondary small" disabled={iconBusy} onClick={() => iconInputRef.current?.click()}>
              {iconBusy ? tr('Uploading…') : community.icon ? tr('Change icon') : tr('Upload icon')}
            </button>
            {community.icon && (
              <button type="button" className="secondary small" disabled={iconBusy} onClick={removeIcon}>
                {tr('Remove icon')}
              </button>
            )}
          </div>
        </section>
        )}

        {canManageInvites && (
        <section className="settings-section">
          <h3>{tr('Invites')}</h3>
          <p className="field-hint">
            {tr('Invite links let people join this community directly. Anyone with the link or code can use it while it is active.')}
          </p>
          <div className="invite-create-row">
            <label>
              {tr('Max uses')}
              <input
                type="number"
                min={1}
                value={inviteMaxUses}
                onChange={(e) => setInviteMaxUses(e.target.value)}
                placeholder={tr('Unlimited')}
              />
            </label>
            <label>
              {tr('Expires')}
              <select value={inviteExpiry} onChange={(e) => setInviteExpiry(e.target.value)}>
                <option value="never">{tr('Never')}</option>
                <option value="1h">{tr('1 hour')}</option>
                <option value="24h">{tr('24 hours')}</option>
                <option value="7d">{tr('7 days')}</option>
                <option value="30d">{tr('30 days')}</option>
              </select>
            </label>
            <button type="button" className="primary small" disabled={inviteBusy} onClick={createInvite}>
              {inviteBusy ? tr('Creating…') : tr('Create invite')}
            </button>
          </div>
          {invites === null && <p className="field-hint">{tr('Loading…')}</p>}
          {invites !== null && invites.length === 0 && <p className="field-hint">{tr('No invites yet.')}</p>}
          {invites !== null && invites.length > 0 && (
            <div className="invite-list">
              {invites.map((inv) => {
                const st = inviteStatus(inv);
                return (
                  <div className={`invite-card ${st.cls}`} key={inv.invite_id}>
                    <div className="invite-info">
                      <div className="invite-code-row">
                        <span className={`invite-status ${st.cls}`}>{st.label}</span>
                        <code className="invite-code">{inv.code}</code>
                      </div>
                      <div className="invite-url">{inv.url}</div>
                      <div className="invite-meta">
                        {inv.max_uses == null
                          ? tr('{uses} uses · unlimited', { uses: inv.uses })
                          : tr('{uses} / {max} uses', { uses: inv.uses, max: inv.max_uses })}
                        {' · '}
                        {inv.expires_at
                          ? tr('Expires {time}', { time: new Date(inv.expires_at).toLocaleString() })
                          : tr('Never expires')}
                        {' · '}
                        {tr('Created by {handle}', { handle: inv.creator_handle })}
                      </div>
                    </div>
                    <div className="inline-actions">
                      <button type="button" className="secondary small" onClick={() => copyInvite(inv.url, inv.invite_id)}>
                        {inviteCopiedId === inv.invite_id ? tr('Copied!') : tr('Copy link')}
                      </button>
                      {!inv.revoked && (
                        <button type="button" className="danger small" onClick={() => revokeInvite(inv)}>
                          {tr('Revoke')}
                        </button>
                      )}
                    </div>
                  </div>
                );
              })}
            </div>
          )}
        </section>
        )}

        {joinRequests !== null && (
          <section className="settings-section">
            <h3>{tr('Pending join requests ({count})', { count: joinRequests.length })}</h3>
            {joinRequests.length === 0 && <p className="field-hint">{tr('No pending join requests.')}</p>}
            {joinRequests.map((jr: any) => (
              <div className="join-request-row" key={jr.request_id}>
                <div>
                  <div className="join-request-user">{jr.user?.profile?.display_name || jr.user?.handle}</div>
                  <div className="join-request-handle">{jr.user?.handle}</div>
                  {jr.message && <div className="field-hint">{jr.message}</div>}
                </div>
                <div className="inline-actions">
                  <button type="button" className="primary small" onClick={() => resolveRequest(jr.request_id, true)}>
                    {tr('Approve')}
                  </button>
                  <button type="button" className="secondary small" onClick={() => resolveRequest(jr.request_id, false)}>
                    {tr('Deny')}
                  </button>
                </div>
              </div>
            ))}
          </section>
        )}

        <CommunityAssetsSection
          api={api}
          community={community}
          canManage={canManageCommunity}
          showToast={showToast}
          onChanged={onAssetsChanged}
        />

        {canManageCommunity && (
          <CommunityWebhooksSection api={api} community={community} showToast={showToast} />
        )}

        {canManageCommunity && (
          <CommunityOutgoingWebhooksSection api={api} community={community} showToast={showToast} />
        )}

        {canManageMessages && (
          <CommunityReportsSection
            api={api}
            community={community}
            onOpenMessage={onOpenMessage}
            showToast={showToast}
          />
        )}

        {canManageRoles && (
          <RolesSection api={api} community={community} me={me} showToast={showToast} />
        )}

        {(canManageRoles || canModerate) && (
          <MembersSection
            api={api}
            community={community}
            me={me}
            showToast={showToast}
            canManageRoles={canManageRoles}
            canModerate={canModerate}
          />
        )}

        {isOwner && members && members.some((m: any) => m.user.handle !== community.owner) && (
          <section className="settings-section">
            <h3>{tr('Transfer ownership')}</h3>
            <p className="field-hint">{tr('Transfer this community to another member. You will lose owner permissions.')}</p>
            <div className="inline-actions">
              <select value={newOwner} onChange={(e) => setNewOwner(e.target.value)}>
                <option value="">{tr('Select a member…')}</option>
                {members
                  .filter((m: any) => m.user.handle !== community.owner)
                  .map((m: any) => (
                    <option key={m.user.handle} value={m.user.handle}>
                      {m.user.profile?.display_name || m.user.handle} ({m.user.handle})
                    </option>
                  ))}
              </select>
              <button type="button" className="secondary small" disabled={!newOwner || transferBusy} onClick={transferOwnership}>
                {transferBusy ? tr('Transferring…') : tr('Transfer')}
              </button>
            </div>
          </section>
        )}

        {isOwner && (
        <section className="settings-section danger-zone">
          <h3>{tr('Delete community')}</h3>
          <p className="field-hint">{tr('Deleting a community is permanent. All channels, messages, and memberships are removed.')}</p>
          <div className="inline-actions">
            <button type="button" className="danger small" disabled={deleteBusy} onClick={deleteCommunity}>
              {deleteBusy ? tr('Deleting…') : tr('Delete community')}
            </button>
          </div>
        </section>
        )}

        <div className="modal-actions">
          {canManageCommunity ? (
            <>
              <button type="button" className="secondary" onClick={onClose}>
                {tr('Cancel')}
              </button>
              <button type="submit" className="primary" disabled={busy || !name.trim()}>
                {busy ? tr('Saving…') : tr('Save')}
              </button>
            </>
          ) : (
            <button type="button" className="secondary" onClick={onClose}>
              {tr('Close')}
            </button>
          )}
        </div>
      </form>
    </div>
  );
}

// ---------------- Server setup / admin settings ----------------

function SetupWizard({
  initial,
  onComplete,
}: {
  initial: ServerSetupState;
  onComplete: (input: ServerSettingsInput) => Promise<ServerSetupState>;
}) {
  const { t: tr } = useI18n();
  const [displayName, setDisplayName] = useState(initial.display_name);
  const [description, setDescription] = useState(initial.description);
  const [mode, setMode] = useState(initial.registration_mode);
  const [directoryEnabled, setDirectoryEnabled] = useState(initial.directory_enabled);
  const [powEnabled, setPowEnabled] = useState(initial.pow_enabled ?? false);
  const [emailVerificationRequired, setEmailVerificationRequired] = useState(
    initial.email_verification_required ?? false,
  );
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  async function submit(e: React.FormEvent) {
    e.preventDefault();
    if (!displayName.trim()) {
      setError(tr('Server name is required'));
      return;
    }
    setBusy(true);
    setError(null);
    try {
      await onComplete({
        display_name: displayName.trim(),
        description,
        registration_mode: mode,
        directory_enabled: directoryEnabled,
        pow_enabled: powEnabled,
        email_verification_required: emailVerificationRequired,
      });
    } catch (err) {
      setError(err instanceof ApiError ? err.message : tr('Failed to save server settings'));
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="auth-page">
      <div className="auth-lang"><LangSwitch /></div>
      <form className="auth-card setup-card" onSubmit={submit}>
        <div className="auth-logo">L.</div>
        <h1>{tr('Welcome to Linoa')}</h1>
        <p className="setup-lead">
          {tr("You are the first account on this server, so you are its administrator. Let's configure your server before getting started.")}
        </p>
        <ServerIdentityNote serverName={initial.server_name} />
        <ServerSettingsFields
          displayName={displayName}
          setDisplayName={setDisplayName}
          description={description}
          setDescription={setDescription}
          mode={mode}
          setMode={setMode}
          directoryEnabled={directoryEnabled}
          setDirectoryEnabled={setDirectoryEnabled}
          powEnabled={powEnabled}
          setPowEnabled={setPowEnabled}
          emailVerificationRequired={emailVerificationRequired}
          setEmailVerificationRequired={setEmailVerificationRequired}
          emailVerificationAvailable={initial.email_verification_available ?? false}
          autoFocus
        />
        {error && <div className="auth-error">{error}</div>}
        <button className="primary" type="submit" disabled={busy || !displayName.trim()}>
          {busy ? tr('Saving…') : tr('Finish setup')}
        </button>
      </form>
    </div>
  );
}

// ---------------- Root ----------------

export default function App() {
  const [session, setSession] = useState<StoredSession | null>(() => loadSession());
  const [accounts, setAccounts] = useState<StoredSession[]>(() => {
    const list = loadAccounts();
    const cur = loadSession();
    return cur ? upsertAccount(list, cur) : list;
  });

  useEffect(() => {
    saveAccounts(accounts);
  }, [accounts]);

  // Keep open tabs in sync when another tab refreshes tokens, switches account, or logs out.
  useEffect(() => {
    const onStorage = (e: StorageEvent) => {
      if (e.key === SESSION_KEY) {
        setSession(loadSession());
      } else if (e.key === ACCOUNTS_KEY) {
        setAccounts(loadAccounts());
      }
    };
    window.addEventListener('storage', onStorage);
    return () => window.removeEventListener('storage', onStorage);
  }, []);

  const handleAuthed = useCallback((serverUrl: string, t: TokenResponse) => {
    const next: StoredSession = {
      serverUrl: serverUrl.replace(/\/+$/, ''),
      access_token: t.access_token,
      refresh_token: t.refresh_token,
      user: t.user,
      device: t.device,
    };
    saveSession(next);
    setAccounts((prev) => upsertAccount(prev, next));
    setSession(next);
  }, []);

  const handleSessionUpdate = useCallback((patch: Partial<StoredSession>) => {
    setSession((cur) => {
      if (!cur) return cur;
      const next = { ...cur, ...patch };
      saveSession(next);
      setAccounts((prev) => upsertAccount(prev, next));
      return next;
    });
  }, []);

  const handleSwitchAccount = useCallback((target: StoredSession) => {
    saveSession(target);
    setAccounts((prev) => upsertAccount(prev, target));
    setSession(target);
  }, []);

  const handleAddAccount = useCallback(() => {
    localStorage.removeItem(SESSION_KEY);
    if (window.location.pathname.startsWith('/admin')) {
      window.history.replaceState({}, '', '/');
    }
    setSession(null);
  }, []);

  const handleRemoveAccount = useCallback(
    (target: StoredSession) => {
      const key = accountKey(target);
      setAccounts((prev) => prev.filter((a) => accountKey(a) !== key));
      if (session && accountKey(session) === key) {
        localStorage.removeItem(SESSION_KEY);
        setSession(null);
      }
    },
    [session],
  );

  const handleLogout = useCallback(() => {
    localStorage.removeItem(SESSION_KEY);
    if (session) {
      const key = accountKey(session);
      setAccounts((prev) => prev.filter((a) => accountKey(a) !== key));
    }
    setSession(null);
  }, [session]);

  if (!session) {
    return (
      <AuthScreen
        onAuthed={handleAuthed}
        accounts={accounts}
        onSwitchAccount={handleSwitchAccount}
        onRemoveAccount={handleRemoveAccount}
      />
    );
  }
  const onOAuthAuthorizeRoute = typeof window !== 'undefined' && window.location.pathname === '/oauth/authorize';
  if (onOAuthAuthorizeRoute) {
    return (
      <OAuthConsentScreen
        key={`oauth:${session.serverUrl}:${session.user.user_id}`}
        session={session}
        onSessionUpdate={handleSessionUpdate}
        onLogout={handleLogout}
      />
    );
  }
  const onAdminRoute =
    typeof window !== 'undefined' && (window.location.pathname === '/admin' || window.location.pathname.startsWith('/admin/'));
  if (onAdminRoute) {
    return (
      <AdminPage
        key={`admin:${session.serverUrl}:${session.user.user_id}`}
        session={session}
        onSessionUpdate={handleSessionUpdate}
        onLogout={handleLogout}
      />
    );
  }
  return (
    <MainApp
      key={`${session.serverUrl}:${session.user.user_id}`}
      session={session}
      accounts={accounts}
      onSessionUpdate={handleSessionUpdate}
      onLogout={handleLogout}
      onSwitchAccount={handleSwitchAccount}
      onAddAccount={handleAddAccount}
      onRemoveAccount={handleRemoveAccount}
    />
  );
}
