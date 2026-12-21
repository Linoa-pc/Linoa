import { useEffect, useState } from 'react';
import { Api, ApiError } from './api';
import { useI18n } from './i18n';
import { UiIcon } from './UiIcon';
import type { BookmarkView } from './types';

export default function BookmarksModal({
  api,
  onClose,
  onSelect,
}: {
  api: Api;
  onClose: () => void;
  onSelect: (bookmark: BookmarkView) => void;
}) {
  const { t: tr } = useI18n();
  const [bookmarks, setBookmarks] = useState<BookmarkView[] | null>(null);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    let cancelled = false;
    api
      .listBookmarks()
      .then((res) => {
        if (!cancelled) setBookmarks(res.bookmarks ?? []);
      })
      .catch((err) => {
        if (cancelled) return;
        setError(err instanceof ApiError ? err.message : tr('Failed to load saved messages'));
        setBookmarks([]);
      });
    return () => {
      cancelled = true;
    };
  }, [api, tr]);

  return (
    <div className="modal-backdrop" onClick={onClose}>
      <div className="modal search-modal" role="dialog" aria-modal="true" onClick={(e) => e.stopPropagation()}>
        <h2>
          <UiIcon name="bookmark" size={16} /> {tr('Saved messages')}
        </h2>
        <p className="modal-sub">{tr('Messages you saved for later. Only you can see this list.')}</p>
        {error && <div className="auth-error">{error}</div>}
        {bookmarks === null && !error && <p className="field-hint">{tr('Loading…')}</p>}
        {bookmarks !== null && bookmarks.length === 0 && !error && (
          <p className="field-hint">{tr('No saved messages yet. Use Save on any message to keep it here.')}</p>
        )}
        {bookmarks !== null && bookmarks.length > 0 && (
          <div className="search-results">
            {bookmarks.map((bookmark) => (
              <button
                type="button"
                className="search-result"
                key={bookmark.event_id}
                onClick={() => onSelect(bookmark)}
              >
                <div className="search-result-meta">
                  <span className="search-result-channel">
                    {bookmark.community_name} / #{bookmark.channel_name}
                  </span>
                  <span className="search-result-actor">{bookmark.actor}</span>
                  <span className="search-result-time">{new Date(bookmark.created_at).toLocaleString()}</span>
                </div>
                <div className="search-result-content">{bookmark.content || tr('Attachment')}</div>
                <div className="search-result-meta pin-meta">
                  {tr('Saved {time}', { time: new Date(bookmark.bookmarked_at).toLocaleString() })}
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
