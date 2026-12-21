import { useCallback, useEffect, useState } from 'react';
import { Api, ApiError } from './api';
import { useI18n } from './i18n';
import type { Community, OutgoingWebhook } from './types';

export function CommunityOutgoingWebhooksSection({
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
  const [webhooks, setWebhooks] = useState<OutgoingWebhook[] | null>(null);
  const [loading, setLoading] = useState(false);
  const [busy, setBusy] = useState(false);
  const [name, setName] = useState('');
  const [channelId, setChannelId] = useState(channels[0]?.channel_id ?? '');
  const [endpointUrl, setEndpointUrl] = useState('');
  const [created, setCreated] = useState<OutgoingWebhook | null>(null);
  const [deletingId, setDeletingId] = useState<string | null>(null);

  const load = useCallback(async () => {
    setLoading(true);
    try {
      const res = await api.listOutgoingWebhooks(community.community_id);
      setWebhooks(res.webhooks ?? []);
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to load outgoing webhooks'));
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
    if (busy || !name.trim() || !channelId || !endpointUrl.trim()) return;
    setBusy(true);
    try {
      const res = await api.createOutgoingWebhook(community.community_id, {
        name: name.trim(),
        channel_id: channelId,
        url: endpointUrl.trim(),
      });
      setCreated(res.webhook);
      setName('');
      setEndpointUrl('');
      await load();
      showToast(tr('Outgoing webhook created'));
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to create outgoing webhook'));
    } finally {
      setBusy(false);
    }
  }

  async function remove(hook: OutgoingWebhook) {
    if (deletingId) return;
    if (!window.confirm(tr('Delete outgoing webhook {name}?', { name: hook.name }))) return;
    setDeletingId(hook.webhook_id);
    try {
      await api.deleteOutgoingWebhook(community.community_id, hook.webhook_id);
      if (created?.webhook_id === hook.webhook_id) setCreated(null);
      await load();
      showToast(tr('Outgoing webhook deleted'));
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to delete outgoing webhook'));
    } finally {
      setDeletingId(null);
    }
  }

  async function copySecret() {
    if (!created?.secret) return;
    try {
      await navigator.clipboard.writeText(created.secret);
      showToast(tr('Secret copied'));
    } catch {
      showToast(tr('Could not copy URL'));
    }
  }

  return (
    <section className="settings-section webhooks-section">
      <h3>{tr('Outgoing webhooks')}</h3>
      <p className="field-hint">
        {tr('Outgoing webhooks POST channel message events to an external URL. Requests are signed with HMAC-SHA256.')}
      </p>

      {loading && webhooks === null && <p className="field-hint">{tr('Loading…')}</p>}
      {webhooks !== null && webhooks.length === 0 && <p className="field-hint">{tr('No outgoing webhooks yet.')}</p>}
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
                  #{hook.channel_name || hook.channel_id} · {hook.url}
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

      {created?.secret && (
        <div className="webhook-created">
          <strong>{tr('Outgoing webhook created')}</strong>
          <p className="field-hint">{tr('Copy secret now. It will not be shown again.')}</p>
          <div className="webhook-url-row">
            <code>{created.secret}</code>
            <button type="button" className="secondary small" onClick={() => void copySecret()}>
              {tr('Copy secret')}
            </button>
          </div>
          <p className="field-hint">
            {tr('Requests include X-Linoa-Signature: sha256=<HMAC-SHA256 of the body>.')}
          </p>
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
        <label>
          {tr('Endpoint URL')}
          <input
            value={endpointUrl}
            onChange={(e) => setEndpointUrl(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === 'Enter') {
                e.preventDefault();
                void create();
              }
            }}
            placeholder="https://example.com/webhook"
            maxLength={2048}
          />
        </label>
        <button
          type="button"
          className="primary small"
          disabled={busy || !name.trim() || !channelId || !endpointUrl.trim()}
          onClick={() => void create()}
        >
          {busy ? tr('Creating…') : tr('Create outgoing webhook')}
        </button>
      </div>
    </section>
  );
}
