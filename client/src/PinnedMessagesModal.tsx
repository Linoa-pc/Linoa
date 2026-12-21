import { useEffect, useState } from 'react';
import { Api, ApiError } from './api';
import { useI18n } from './i18n';
import { UiIcon } from './UiIcon';
import type { PinnedMessage } from './types';

export default function PinnedMessagesModal({
  api,
  communityId,
  onClose,
  onSelect,
}: {
  api: Api;
  communityId: string;
  onClose: () => void;
  onSelect: (pin: PinnedMessage) => void;
}) {
  const { t: tr } = useI18n();
  const [pins, setPins] = useState<PinnedMessage[] | null>(null);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    let cancelled = false;
    api
      .listPins(communityId)
      .then((res) => {
        if (!cancelled) setPins(res.pins ?? []);
      })
      .catch((err) => {
        if (cancelled) return;
        setError(err instanceof ApiError ? err.message : tr('Failed to load pinned messages'));
        setPins([]);
      });
    return () => {
      cancelled = true;
    };
  }, [api, communityId, tr]);

  return (
    <div className="modal-backdrop" onClick={onClose}>
      <div className="modal search-modal" role="dialog" aria-modal="true" onClick={(e) => e.stopPropagation()}>
        <h2>
          <UiIcon name="pin" size={16} /> {tr('Pinned messages')}
        </h2>
        <p className="modal-sub">{tr('Messages pinned by moderators in channels you can view.')}</p>
        {error && <div className="auth-error">{error}</div>}
        {pins === null && !error && <p className="field-hint">{tr('Loading…')}</p>}
        {pins !== null && pins.length === 0 && !error && (
          <p className="field-hint">{tr('No pinned messages yet.')}</p>
        )}
        {pins !== null && pins.length > 0 && (
          <div className="search-results">
            {pins.map((pin) => (
              <button type="button" className="search-result" key={pin.event_id} onClick={() => onSelect(pin)}>
                <div className="search-result-meta">
                  <span className="search-result-channel">#{pin.channel_name}</span>
                  <span className="search-result-actor">{pin.actor}</span>
                  <span className="search-result-time">{new Date(pin.created_at).toLocaleString()}</span>
                </div>
                <div className="search-result-content">{pin.content || tr('Attachment')}</div>
                <div className="search-result-meta pin-meta">
                  {tr('Pinned by {name} · {time}', {
                    name: pin.pinned_by,
                    time: new Date(pin.pinned_at).toLocaleString(),
                  })}
                </div>
              </button>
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
