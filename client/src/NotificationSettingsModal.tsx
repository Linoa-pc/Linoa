import { useEffect, useState } from 'react';
import { Api, ApiError } from './api';
import { useI18n } from './i18n';
import {
  loadNotifyPrefs,
  saveNotifyPrefs,
  sanitizeNotifyPrefs,
  type NotifyLevel,
  type NotifyPrefs,
  type QuietHours,
} from './notifyPrefs';
import type { Community } from './types';

function hasAnyPrefs(prefs: NotifyPrefs): boolean {
  return (
    Object.keys(prefs.communities).length > 0 ||
    Object.keys(prefs.channels).length > 0 ||
    Object.keys(prefs.threads).length > 0 ||
    prefs.quiet_hours.enabled
  );
}

export default function NotificationSettingsModal({
  api,
  serverUrl,
  handle,
  onClose,
  showToast,
}: {
  api: Api;
  serverUrl: string;
  handle: string;
  onClose: () => void;
  showToast: (msg: string) => void;
}) {
  const { t: tr } = useI18n();
  const [prefs, setPrefs] = useState<NotifyPrefs>(() => loadNotifyPrefs(serverUrl, handle));
  const [communities, setCommunities] = useState<Community[] | null>(null);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    let cancelled = false;
    (async () => {
      try {
        const res = await api.listCommunities();
        const loaded = await Promise.all(
          res.communities.map(async (c) => {
            try {
              const full = await api.getCommunity(c.community_id);
              return full.community;
            } catch {
              return null;
            }
          }),
        );
        if (cancelled) return;
        setCommunities(loaded.filter((c): c is Community => c !== null));
      } catch (err) {
        if (cancelled) return;
        setError(err instanceof ApiError ? err.message : tr('Failed to load communities'));
        setCommunities([]);
      }
    })();
    return () => {
      cancelled = true;
    };
  }, [api, tr]);

  useEffect(() => {
    let cancelled = false;
    api
      .getNotificationPrefs()
      .then((res) => {
        if (cancelled) return;
        const server = sanitizeNotifyPrefs(res);
        if (hasAnyPrefs(server)) {
          setPrefs(server);
          saveNotifyPrefs(serverUrl, handle, server);
        } else {
          const local = loadNotifyPrefs(serverUrl, handle);
          if (hasAnyPrefs(local)) {
            void api.setNotificationPrefs(local).catch(() => {});
          }
        }
      })
      .catch(() => {
        // keep local prefs when server sync is unavailable
      });
    return () => {
      cancelled = true;
    };
  }, [api, serverUrl, handle]);

  function updatePrefs(next: NotifyPrefs) {
    setPrefs(next);
    saveNotifyPrefs(serverUrl, handle, next);
    void api.setNotificationPrefs(next).catch(() => {
      showToast(tr('Failed to save notification preferences on the server'));
    });
  }

  function setCommunityLevel(communityId: string, value: NotifyLevel) {
    const next: NotifyPrefs = {
      ...prefs,
      communities: { ...prefs.communities },
    };
    if (value === 'all') delete next.communities[communityId];
    else next.communities[communityId] = value;
    updatePrefs(next);
    showToast(tr('Notification preferences saved'));
  }

  function setChannelLevel(channelId: string, value: NotifyLevel | 'inherit') {
    const next: NotifyPrefs = {
      ...prefs,
      channels: { ...prefs.channels },
    };
    if (value === 'inherit') delete next.channels[channelId];
    else next.channels[channelId] = value;
    updatePrefs(next);
    showToast(tr('Notification preferences saved'));
  }

  function updateQuietHours(patch: Partial<QuietHours>) {
    const nextQuiet: QuietHours = {
      ...prefs.quiet_hours,
      ...patch,
      timezone_offset_minutes: -new Date().getTimezoneOffset(),
    };
    updatePrefs({ ...prefs, quiet_hours: nextQuiet });
    showToast(tr('Notification preferences saved'));
  }

  const levelLabel = (level: NotifyLevel) =>
    level === 'all' ? tr('All messages') : level === 'mentions' ? tr('Mentions only') : tr('Muted');

  return (
    <div
      className="modal-backdrop nested-modal"
      onClick={(e) => {
        e.stopPropagation();
        onClose();
      }}
    >
      <div
        className="modal settings-modal notify-settings-modal"
        role="dialog"
        aria-modal="true"
        onClick={(e) => e.stopPropagation()}
      >
        <h2>{tr('Notification settings')}</h2>
        <p className="modal-sub">
          {tr('Choose which messages notify you. Mentions only includes direct mentions, role mentions, and @everyone.')}
        </p>

        <section className="settings-section quiet-hours-section">
          <h3>{tr('Quiet hours')}</h3>
          <p className="field-hint">
            {tr('Suppress notification sounds, browser notifications, and push wake-ups during this local-time window.')}
          </p>
          <label className="checkbox-row">
            <input
              type="checkbox"
              checked={prefs.quiet_hours.enabled}
              onChange={(e) => updateQuietHours({ enabled: e.target.checked })}
            />
            <span>{tr('Enable quiet hours')}</span>
          </label>
          <div className="quiet-hours-grid">
            <label>
              {tr('Start')}
              <input
                type="time"
                value={prefs.quiet_hours.start}
                disabled={!prefs.quiet_hours.enabled}
                onChange={(e) => updateQuietHours({ start: e.target.value })}
              />
            </label>
            <label>
              {tr('End')}
              <input
                type="time"
                value={prefs.quiet_hours.end}
                disabled={!prefs.quiet_hours.enabled}
                onChange={(e) => updateQuietHours({ end: e.target.value })}
              />
            </label>
          </div>
          <label className="checkbox-row">
            <input
              type="checkbox"
              checked={prefs.quiet_hours.allow_mentions}
              disabled={!prefs.quiet_hours.enabled}
              onChange={(e) => updateQuietHours({ allow_mentions: e.target.checked })}
            />
            <span>{tr('Still notify me when I am mentioned')}</span>
          </label>
          <p className="field-hint">{tr("Uses this device's current UTC offset.")}</p>
        </section>

        {!communities && !error && <p className="field-hint">{tr('Loading…')}</p>}
        {error && <div className="auth-error">{error}</div>}
        {communities && communities.length === 0 && !error && (
          <p className="field-hint">{tr('Join a community to configure notifications.')}</p>
        )}
        {communities?.map((community) => (
          <section className="settings-section notify-community" key={community.community_id}>
            <div className="notify-community-head">
              <div>
                <div className="verify-peer-handle">{community.name}</div>
                <div className="verify-peer-key">{community.handle}</div>
              </div>
              <select
                value={prefs.communities[community.community_id] ?? 'all'}
                onChange={(e) => setCommunityLevel(community.community_id, e.target.value as NotifyLevel)}
                aria-label={tr('Community default')}
              >
                {(['all', 'mentions', 'none'] as NotifyLevel[]).map((lvl) => (
                  <option key={lvl} value={lvl}>
                    {levelLabel(lvl)}
                  </option>
                ))}
              </select>
            </div>
            <div className="notify-channel-list">
              {community.channels.map((ch) => (
                <div className="notify-channel-row" key={ch.channel_id}>
                  <span className="notify-channel-name">#{ch.name}</span>
                  <select
                    value={prefs.channels[ch.channel_id] ?? 'inherit'}
                    onChange={(e) => setChannelLevel(ch.channel_id, e.target.value as NotifyLevel | 'inherit')}
                    aria-label={tr('Channel override')}
                  >
                    <option value="inherit">{tr('Inherit community setting')}</option>
                    <option value="all">{tr('All messages')}</option>
                    <option value="mentions">{tr('Mentions only')}</option>
                    <option value="none">{tr('Muted')}</option>
                  </select>
                </div>
              ))}
            </div>
          </section>
        ))}
        <div className="modal-actions">
          <button type="button" className="secondary" onClick={onClose}>
            {tr('Close')}
          </button>
        </div>
      </div>
    </div>
  );
}
