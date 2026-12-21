import { useState } from 'react';
import { Api, ApiError } from './api';
import { useI18n } from './i18n';
import type { MessageView } from './types';

const QUICK_REASONS = ['Spam', 'Harassment', 'Hate speech', 'Sexual content', 'Violence', 'Other'];

export default function ReportModal({
  api,
  message,
  onClose,
  showToast,
}: {
  api: Api;
  message: MessageView;
  onClose: () => void;
  showToast: (msg: string) => void;
}) {
  const { t: tr } = useI18n();
  const [reason, setReason] = useState('');
  const [busy, setBusy] = useState(false);

  async function submit(e: React.FormEvent) {
    e.preventDefault();
    const trimmed = reason.trim();
    if (!trimmed || busy) return;
    setBusy(true);
    try {
      await api.reportMessage(message.id, trimmed);
      showToast(tr('Report submitted'));
      onClose();
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to submit report'));
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="modal-backdrop" onClick={onClose}>
      <form className="modal report-modal" onClick={(e) => e.stopPropagation()} onSubmit={submit}>
        <h2>{tr('Report message')}</h2>
        <p className="modal-sub">{tr('Tell moderators why this message should be reviewed.')}</p>
        <div className="forward-preview">
          <div className="forward-preview-author">{message.displayName}</div>
          <div className="forward-preview-text">
            {message.content || (message.attachments.length > 0 ? tr('Attachment') : '')}
          </div>
        </div>
        <div className="report-reason-chips">
          {QUICK_REASONS.map((key) => (
            <button
              key={key}
              type="button"
              className={`chip-btn ${reason === tr(key) ? 'active' : ''}`}
              onClick={() => setReason(tr(key))}
            >
              {tr(key)}
            </button>
          ))}
        </div>
        <label>
          {tr('Reason')}
          <textarea
            value={reason}
            onChange={(e) => setReason(e.target.value)}
            maxLength={500}
            rows={3}
            placeholder={tr('Describe the issue (1–500 characters)')}
            autoFocus
          />
        </label>
        <div className="modal-actions">
          <button type="button" className="secondary" onClick={onClose} disabled={busy}>
            {tr('Cancel')}
          </button>
          <button type="submit" className="primary" disabled={busy || !reason.trim()}>
            {busy ? tr('Submitting…') : tr('Submit report')}
          </button>
        </div>
      </form>
    </div>
  );
}
