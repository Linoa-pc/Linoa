import { useCallback, useEffect, useState } from 'react';
import { Api, ApiError } from './api';
import { useI18n } from './i18n';
import type { ScheduledMessage } from './types';
import { UiIcon } from './UiIcon';

function defaultScheduleValue(): string {
  const d = new Date(Date.now() + 5 * 60 * 1000);
  const pad = (n: number) => String(n).padStart(2, '0');
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

export default function ScheduledMessagesModal({
  api,
  channelId,
  channelName,
  canSchedule,
  draftPreview,
  onSchedule,
  onClose,
  showToast,
}: {
  api: Api;
  channelId: string | null;
  channelName?: string;
  canSchedule: boolean;
  draftPreview: string;
  onSchedule: (scheduledFor: string) => Promise<void>;
  onClose: () => void;
  showToast: (msg: string) => void;
}) {
  const { t: tr } = useI18n();
  const [items, setItems] = useState<ScheduledMessage[] | null>(null);
  const [scheduledFor, setScheduledFor] = useState(defaultScheduleValue);
  const [busy, setBusy] = useState(false);
  const [canceling, setCanceling] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);

  const load = useCallback(async () => {
    try {
      const res = await api.listScheduledMessages();
      setItems(res.scheduled_messages ?? []);
    } catch (err) {
      setItems([]);
      setError(err instanceof ApiError ? err.message : tr('Failed to load scheduled messages'));
    }
  }, [api, tr]);

  useEffect(() => {
    void load();
  }, [load]);

  async function submit(e: React.FormEvent) {
    e.preventDefault();
    if (busy || !canSchedule || !channelId) return;
    const when = new Date(scheduledFor);
    if (Number.isNaN(when.getTime()) || when.getTime() <= Date.now() + 1000) {
      setError(tr('Select a future date and time.'));
      return;
    }
    setBusy(true);
    setError(null);
    try {
      await onSchedule(when.toISOString());
    } catch (err) {
      setError(err instanceof ApiError ? err.message : tr('Failed to schedule message'));
    } finally {
      setBusy(false);
    }
  }

  async function cancelItem(scheduleId: string) {
    if (canceling) return;
    setCanceling(scheduleId);
    try {
      await api.cancelScheduledMessage(scheduleId);
      setItems((prev) => (prev ?? []).filter((item) => item.schedule_id !== scheduleId));
      showToast(tr('Scheduled message cancelled'));
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to cancel scheduled message'));
    } finally {
      setCanceling(null);
    }
  }

  return (
    <div className="modal-backdrop" onClick={onClose}>
      <div className="modal scheduled-modal" role="dialog" aria-modal="true" onClick={(e) => e.stopPropagation()}>
        <h2>{tr('Scheduled messages')}</h2>
        <p className="modal-sub">{tr('Messages you have scheduled to send later.')}</p>
        {canSchedule && channelId && (
          <form className="scheduled-form" onSubmit={submit}>
            <div className="scheduled-draft">
              <span className="scheduled-form-label">{tr('Message to schedule')}</span>
              <div className="scheduled-draft-text">{draftPreview || tr('Attachment')}</div>
              {channelName && <span className="field-hint">#{channelName}</span>}
            </div>
            <label>
              {tr('Send at')}
              <input
                type="datetime-local"
                value={scheduledFor}
                onChange={(e) => setScheduledFor(e.target.value)}
              />
            </label>
            {error && <div className="auth-error">{error}</div>}
            <div className="inline-actions">
              <button type="submit" className="primary small" disabled={busy}>
                <UiIcon name="clock" size={13} /> {busy ? tr('Scheduling…') : tr('Schedule')}
              </button>
            </div>
          </form>
        )}
        {!canSchedule && error && <div className="auth-error">{error}</div>}
        {!canSchedule && <p className="field-hint">{tr('Write a message first to schedule it.')}</p>}
        <div className="scheduled-list-head">{tr('Upcoming')}</div>
        {items === null && <p className="field-hint">{tr('Loading…')}</p>}
        {items !== null && items.length === 0 && <div className="admin-empty">{tr('No scheduled messages.')}</div>}
        {items !== null && items.length > 0 && (
          <div className="scheduled-list">
            {items.map((item) => (
              <div className="scheduled-item" key={item.schedule_id}>
                <div className="scheduled-item-main">
                  <div className="scheduled-item-meta">
                    <span>#{item.channel_name || item.channel_id}</span>
                    <span>{new Date(item.scheduled_for).toLocaleString()}</span>
                  </div>
                  <div className="scheduled-item-content">{item.content || tr('Attachment')}</div>
                </div>
                <button
                  type="button"
                  className="danger small"
                  disabled={canceling === item.schedule_id}
                  onClick={() => void cancelItem(item.schedule_id)}
                >
                  {tr('Cancel')}
                </button>
              </div>
            ))}
          </div>
        )}
        <div className="modal-actions">
          <button type="button" className="secondary" onClick={onClose}>
            {tr('Close')}
          </button>
        </div>
      </div>
    </div>
  );
}
