import { useCallback, useEffect, useState } from 'react';
import { Api, ApiError } from './api';
import { useI18n } from './i18n';
import type { Community, Webhook } from './types';

export function CommunityWebhooksSection({
  api,
  community,
  showToast,
}: {
  api: Api;
  community: Community;
  showToast: (msg: string) => void;
}) {
  const { t: tr } = useI18n();
  const channels = [...community.channels].sort((a, b) => a.position - b.position);
  const [webhooks, setWebhooks] = useState<Webhook[] | null>(null);
  const [loading, setLoading] = useState(false);
  const [busy, setBusy] = useState(false);
  const [name, setName] = useState('');
  const [channelId, setChannelId] = useState(channels[0]?.channel_id ?? '');
  const [created, setCreated] = useState<Webhook | null>(null);
  const [deletingId, setDeletingId] = useState<string | null>(null);

  const load = useCallback(async () => {
    setLoading(true);
    try {
      const res = await api.listWebhooks(community.community_id);
      setWebhooks(res.webhooks ?? []);
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to load webhooks'));
      setWebhooks((cur) => cur ?? []);
    } finally {
      setLoading(false);
    }
  }, [api, community.community_id, showToast, tr]);

  useEffect(() => {
    void load();
  }, [load]);

  useEffect(() => {
    if (!channels.some((c) => c.channel_id === channelId)) {
      setChannelId(channels[0]?.channel_id ?? '');
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [community.community_id]);

  async function create() {
    if (busy || !name.trim() || !channelId) return;
    setBusy(true);
    try {
      const res = await api.createWebhook(community.community_id, {
        name: name.trim(),
        channel_id: channelId,
      });
      setCreated(res.webhook);
      setName('');
      await load();
      showToast(tr('Webhook created'));
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to create webhook'));
    } finally {
      setBusy(false);
    }
  }

  async function remove(hook: Webhook) {
    if (deletingId) return;
    if (!window.confirm(tr('Delete webhook {name}?', { name: hook.name }))) return;
    setDeletingId(hook.webhook_id);
    try {
      await api.deleteWebhook(community.community_id, hook.webhook_id);
      if (created?.webhook_id === hook.webhook_id) setCreated(null);
      await load();
      showToast(tr('Webhook deleted'));
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to delete webhook'));
    } finally {
      setDeletingId(null);
    }
  }

  async function copyUrl() {
    if (!created?.url) return;
    try {
      await navigator.clipboard.writeText(created.url);
      showToast(tr('URL copied'));
    } catch {
      showToast(tr('Could not copy URL'));
    }
  }

  return (
    <section className="settings-section webhooks-section">
      <h3>{tr('Incoming webhooks')}</h3>
      <p className="field-hint">
        {tr('Incoming webhooks let external services post messages into a channel using a secret URL. Keep webhook URLs private.')}
      </p>

      {loading && webhooks === null && <p className="field-hint">{tr('Loading…')}</p>}
      {webhooks !== null && webhooks.length === 0 && <p className="field-hint">{tr('No webhooks yet.')}</p>}
      {webhooks !== null && webhooks.length > 0 && (
        <div className="webhook-list">
          {webhooks.map((hook) => (
            <div className="webhook-row" key={hook.webhook_id}>
              <span className="webhook-icon">
                <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.7" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                  <path d="M10 13a5 5 0 0 0 7.07 0l2.12-2.12a5 5 0 0 0-7.07-7.07l-1.01 1.01" />
                  <path d="M14 11a5 5 0 0 0-7.07 0L4.81 13.12a5 5 0 0 0 7.07 7.07l1.01-1.01" />
                </svg>
              </span>
              <div className="webhook-meta">
                <span className="webhook-name">{hook.name}</span>
                <span className="webhook-sub">
                  #{hook.channel_name || hook.channel_id} · {tr('Created by {name}', { name: hook.created_by })}
                </span>
              </div>
              <button
                type="button"
                className="secondary small"
                disabled={deletingId === hook.webhook_id}
                onClick={() => void remove(hook)}
              >
                {deletingId === hook.webhook_id ? '…' : tr('Delete')}
              </button>
            </div>
          ))}
        </div>
      )}

      {created?.url && (
        <div className="webhook-created">
          <strong>{tr('Webhook created')}</strong>
          <p className="field-hint">{tr('Copy this URL now. The token will not be shown again.')}</p>
          <div className="webhook-url-row">
            <code>{created.url}</code>
            <button type="button" className="secondary small" onClick={() => void copyUrl()}>
              {tr('Copy URL')}
            </button>
          </div>
          <div className="webhook-example">
            curl -X POST -H &quot;Content-Type: application/json&quot; -d &apos;{'{'}&quot;content&quot;:&quot;Hello&quot;{'}'}&apos; {created.url}
          </div>
        </div>
      )}

      <div className="webhook-create-form">
        <label>
          {tr('Webhook name')}
          <input
            value={name}
            onChange={(e) => setName(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === 'Enter') {
                e.preventDefault();
                void create();
              }
            }}
            placeholder={tr('e.g. Build notifications')}
            maxLength={64}
          />
        </label>
        <label>
          {tr('Channel')}
          <select value={channelId} onChange={(e) => setChannelId(e.target.value)}>
            {channels.map((ch) => (
              <option key={ch.channel_id} value={ch.channel_id}>
                #{ch.name}
              </option>
            ))}
          </select>
        </label>
        <button
          type="button"
          className="primary small"
          disabled={busy || !name.trim() || !channelId}
          onClick={() => void create()}
        >
          {busy ? tr('Creating…') : tr('Create webhook')}
        </button>
      </div>
      <p className="field-hint">
        {tr('Send a JSON request with a content field:')} <code>POST {'{'}...{'}'} {'{'}content: "Hello"{'}'}</code>
      </p>
    </section>
  );
}
