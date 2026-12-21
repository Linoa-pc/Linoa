export type NotifyLevel = 'all' | 'mentions' | 'none';

export interface QuietHours {
  enabled: boolean;
  start: string;
  end: string;
  timezone_offset_minutes: number;
  allow_mentions: boolean;
}

export interface NotifyPrefs {
  communities: Record<string, NotifyLevel>;
  channels: Record<string, NotifyLevel>;
  threads: Record<string, NotifyLevel>;
  quiet_hours: QuietHours;
}

const PREFIX = 'linoa.notify.v1:';
const CLOCK_RE = /^([01]\d|2[0-3]):[0-5]\d$/;

export function defaultQuietHours(): QuietHours {
  return {
    enabled: false,
    start: '22:00',
    end: '07:00',
    timezone_offset_minutes: 0,
    allow_mentions: true,
  };
}

export function notifyPrefsKey(serverUrl: string, handle: string): string {
  return `${PREFIX}${serverUrl}:${handle}`;
}

export function sanitizeQuietHours(input: unknown): QuietHours {
  const base = defaultQuietHours();
  if (!input || typeof input !== 'object') return base;
  const q = input as Record<string, unknown>;
  const start = typeof q.start === 'string' && CLOCK_RE.test(q.start) ? q.start : base.start;
  const end = typeof q.end === 'string' && CLOCK_RE.test(q.end) ? q.end : base.end;
  const rawOffset = typeof q.timezone_offset_minutes === 'number' && Number.isFinite(q.timezone_offset_minutes)
    ? Math.round(q.timezone_offset_minutes)
    : 0;
  return {
    enabled: q.enabled === true,
    start,
    end,
    timezone_offset_minutes: Math.max(-840, Math.min(840, rawOffset)),
    allow_mentions: q.allow_mentions !== false,
  };
}

export function sanitizeNotifyPrefs(input: {
  communities?: Record<string, string>;
  channels?: Record<string, string>;
  threads?: Record<string, string>;
  quiet_hours?: unknown;
} | null | undefined): NotifyPrefs {
  const valid = new Set(['all', 'mentions', 'none']);
  const pick = (src?: Record<string, string>): Record<string, NotifyLevel> => {
    const out: Record<string, NotifyLevel> = {};
    if (!src || typeof src !== 'object') return out;
    for (const [k, v] of Object.entries(src)) {
      if (valid.has(v)) out[k] = v as NotifyLevel;
    }
    return out;
  };
  return {
    communities: pick(input?.communities),
    channels: pick(input?.channels),
    threads: pick(input?.threads),
    quiet_hours: sanitizeQuietHours(input?.quiet_hours),
  };
}

export function loadNotifyPrefs(serverUrl: string, handle: string): NotifyPrefs {
  try {
    const raw = localStorage.getItem(notifyPrefsKey(serverUrl, handle));
    if (!raw) return sanitizeNotifyPrefs(null);
    return sanitizeNotifyPrefs(JSON.parse(raw));
  } catch {
    return sanitizeNotifyPrefs(null);
  }
}

export function saveNotifyPrefs(serverUrl: string, handle: string, prefs: NotifyPrefs): void {
  try {
    localStorage.setItem(notifyPrefsKey(serverUrl, handle), JSON.stringify(prefs));
  } catch {
    // ignore storage errors
  }
}

export function effectiveNotifyLevel(
  prefs: NotifyPrefs,
  communityId: string,
  channelId: string,
  threadRootId?: string,
): NotifyLevel {
  if (threadRootId && prefs.threads[threadRootId]) {
    return prefs.threads[threadRootId];
  }
  return prefs.channels[channelId] ?? prefs.communities[communityId] ?? 'all';
}

export interface NotifyPayload {
  content?: string;
  mentions?: string[];
  mention_roles?: string[];
  mention_everyone?: boolean;
  reply_to?: string | null;
}

export function messageMentionsMe(payload: NotifyPayload, myHandle: string, myRoles: string[]): boolean {
  if (payload.mention_everyone) return true;
  const myLocal = myHandle.split('@')[0].toLowerCase();
  for (const m of payload.mentions ?? []) {
    const raw = String(m).toLowerCase();
    if (raw === myHandle.toLowerCase() || raw === myLocal || raw.split('@')[0] === myLocal) return true;
  }
  for (const r of payload.mention_roles ?? []) {
    if (myRoles.includes(r)) return true;
  }
  return false;
}

function clockMinutes(value: string): number | null {
  if (!CLOCK_RE.test(value)) return null;
  const [h, m] = value.split(':').map(Number);
  return h * 60 + m;
}

export function inQuietHours(q: QuietHours, now: Date = new Date()): boolean {
  if (!q.enabled) return false;
  const start = clockMinutes(q.start);
  const end = clockMinutes(q.end);
  if (start === null || end === null || start === end) return false;
  const local = new Date(now.getTime() + q.timezone_offset_minutes * 60_000);
  const mins = local.getUTCHours() * 60 + local.getUTCMinutes();
  if (start < end) return mins >= start && mins < end;
  return mins >= start || mins < end;
}

export function shouldNotifyChannelMessage(
  prefs: NotifyPrefs,
  communityId: string,
  channelId: string,
  payload: NotifyPayload,
  myHandle: string,
  myRoles: string[],
  now: Date = new Date(),
): boolean {
  const mentions = messageMentionsMe(payload, myHandle, myRoles);
  if (inQuietHours(prefs.quiet_hours, now)) {
    if (!prefs.quiet_hours.allow_mentions || !mentions) return false;
  }
  const level = effectiveNotifyLevel(prefs, communityId, channelId, payload.reply_to ?? undefined);
  if (level === 'none') return false;
  if (level === 'mentions') return mentions;
  return true;
}
