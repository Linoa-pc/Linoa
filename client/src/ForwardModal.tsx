import { useEffect, useState } from 'react';
import { Api, ApiError } from './api';
import { useI18n } from './i18n';
import type { Community, CommunitySummary, MessageView } from './types';

export default function ForwardModal({
  api,
  message,
  communities,
  currentCommunityId,
  currentChannelId,
  onSend,
  onClose,
  showToast,
}: {
  api: Api;
  message: MessageView;
  communities: CommunitySummary[];
  currentCommunityId?: string;
  currentChannelId?: string;
  onSend: (communityId: string, channelId: string, message: MessageView) => Promise<void>;
  onClose: () => void;
  showToast: (msg: string) => void;
}) {
  const { t: tr } = useI18n();
  const [communityId, setCommunityId] = useState(
    currentCommunityId && communities.some((c) => c.community_id === currentCommunityId)
      ? currentCommunityId
      : communities[0]?.community_id ?? '',
  );
  const [detail, setDetail] = useState<Community | null>(null);
  const [channelId, setChannelId] = useState('');
  const [loading, setLoading] = useState(false);
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    if (!communityId) {
      setDetail(null);
      setChannelId('');
      return;
    }
    let cancelled = false;
    setLoading(true);
    setDetail(null);
    setChannelId('');
    api
      .getCommunity(communityId)
      .then((res) => {
        if (cancelled) return;
        const sorted = [...res.community.channels].sort((a, b) => a.position - b.position);
        setDetail({ ...res.community, channels: sorted });
        const preferred = sorted.find((c) => c.channel_id !== currentChannelId) ?? sorted[0];
        setChannelId(preferred?.channel_id ?? '');
      })
      .catch(() => {
        if (!cancelled) setDetail(null);
      })
      .finally(() => {
        if (!cancelled) setLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, [api, communityId, currentChannelId]);

  async function submit(e: React.FormEvent) {
    e.preventDefault();
    if (!communityId || !channelId || busy || loading) return;
    setBusy(true);
    try {
      await onSend(communityId, channelId, message);
      onClose();
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to forward message'));
    } finally {
      setBusy(false);
    }
  }

  const preview = message.content || (message.attachments.length > 0 ? tr('Attachment') : '');

  return (
    <div className="modal-backdrop" onClick={onClose}>
      <form className="modal forward-modal" onClick={(e) => e.stopPropagation()} onSubmit={submit}>
        <h2>{tr('Forward message')}</h2>
        <p className="modal-sub">{tr('Send a copy of this message to another channel you can access.')}</p>
        <div className="forward-preview">
          <div className="forward-preview-author">{message.displayName}</div>
          <div className="forward-preview-text">{preview.length > 240 ? `${preview.slice(0, 239)}…` : preview}</div>
          {message.attachments.length > 0 && (
            <div className="field-hint">
              {message.attachments.length === 1
                ? tr('1 attachment will be copied')
                : tr('{count} attachments will be copied', { count: message.attachments.length })}
            </div>
          )}
        </div>
        <label>
          {tr('Community')}
          <select value={communityId} onChange={(e) => setCommunityId(e.target.value)}>
            {communities.map((c) => (
              <option key={c.community_id} value={c.community_id}>
                {c.name} ({c.handle})
              </option>
            ))}
          </select>
        </label>
        <label>
          {tr('Channel')}
          {loading ? (
            <p className="field-hint">{tr('Loading…')}</p>
          ) : (
            <select value={channelId} onChange={(e) => setChannelId(e.target.value)} disabled={!detail}>
              {!detail && <option value="">{tr('Select a channel…')}</option>}
              {detail?.channels.map((ch) => (
                <option key={ch.channel_id} value={ch.channel_id}>
                  #{ch.name}
                </option>
              ))}
            </select>
          )}
        </label>
        <div className="modal-actions">
          <button type="button" className="secondary" onClick={onClose} disabled={busy}>
            {tr('Cancel')}
          </button>
          <button type="submit" className="primary" disabled={busy || loading || !channelId}>
            {busy ? tr('Forwarding…') : tr('Forward')}
          </button>
        </div>
      </form>
    </div>
  );
}
