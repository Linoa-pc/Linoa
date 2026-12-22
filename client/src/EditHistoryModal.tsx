import { useEffect, useState, type ReactNode } from 'react';
import { Api, ApiError } from './api';
import { useI18n } from './i18n';
import type { MessageHistory } from './types';

export default function EditHistoryModal({
  api,
  messageId,
  authorName,
  renderContent,
  onClose,
}: {
  api: Api;
  messageId: string;
  authorName: string;
  renderContent: (content: string) => ReactNode;
  onClose: () => void;
}) {
  const { t: tr } = useI18n();
  const [history, setHistory] = useState<MessageHistory | null>(null);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    let cancelled = false;
    api
      .getMessageHistory(messageId)
      .then((res) => {
        if (!cancelled) setHistory(res);
      })
      .catch((err) => {
        if (!cancelled) setError(err instanceof ApiError ? err.message : tr('Failed to load edit history'));
      });
    return () => {
      cancelled = true;
    };
  }, [api, messageId, tr]);

  return (
    <div className="modal-backdrop" onClick={onClose}>
      <div className="modal edit-history-modal" role="dialog" aria-modal="true" onClick={(e) => e.stopPropagation()}>
        <h2>{tr('Edit history')}</h2>
        <p className="modal-sub">{authorName}</p>
        {!history && !error && <p className="field-hint">{tr('Loading…')}</p>}
        {error && <div className="auth-error">{error}</div>}
        {history?.deleted && <div className="admin-empty">{tr('This message was deleted.')}</div>}
        {history && !history.deleted && (
          <div className="edit-history-list">
            {history.versions.map((version, idx) => (
              <div className="edit-history-item" key={version.event_id}>
                <div className="edit-history-meta">
                  <span>
                    {idx === history.versions.length - 1
                      ? tr('Current')
                      : idx === 0
                        ? tr('Original')
                        : tr('Version {n}', { n: idx + 1 })}
                  </span>
                  <span>{new Date(version.created_at).toLocaleString()}</span>
                </div>
                <div className="edit-history-content">{renderContent(version.content)}</div>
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
