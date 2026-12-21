import { useState } from 'react';
import { Api, ApiError } from './api';
import { useI18n } from './i18n';
import { UiIcon } from './UiIcon';
import type { SearchResult } from './types';

const SEARCH_FILTER_RE = /^(from:|in:|has:|before:|after:)/i;

function searchTextQuery(query: string) {
  return query
    .trim()
    .split(/\s+/)
    .filter((token) => token && !SEARCH_FILTER_RE.test(token))
    .join(' ');
}

function highlight(text: string, query: string) {
  const q = searchTextQuery(query);
  if (!q) return text;
  const escaped = q.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
  const parts = text.split(new RegExp(`(${escaped})`, 'ig'));
  return parts.map((part, idx) =>
    part.toLowerCase() === q.toLowerCase() ? (
      <mark key={idx} className="search-mark">
        {part}
      </mark>
    ) : (
      part
    ),
  );
}

export default function SearchModal({
  api,
  communityId,
  onClose,
  onSelect,
}: {
  api: Api;
  communityId?: string;
  onClose: () => void;
  onSelect: (result: SearchResult) => void;
}) {
  const { t: tr } = useI18n();
  const [query, setQuery] = useState('');
  const [submitted, setSubmitted] = useState('');
  const [results, setResults] = useState<SearchResult[] | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);

  async function submit(e: React.FormEvent) {
    e.preventDefault();
    const q = query.trim();
    if (!q || loading) return;
    setLoading(true);
    setError(null);
    setSubmitted(q);
    try {
      const res = await api.searchMessages(q, { communityId, limit: 50 });
      setResults(res.results);
    } catch (err) {
      setError(err instanceof ApiError ? err.message : tr('Failed to search messages'));
      setResults([]);
    } finally {
      setLoading(false);
    }
  }

  return (
    <div className="modal-backdrop" onClick={onClose}>
      <div className="modal search-modal" role="dialog" aria-modal="true" onClick={(e) => e.stopPropagation()}>
        <h2>{tr('Search messages')}</h2>
        <form className="search-form" onSubmit={submit}>
          <div className="search-input-wrap">
            <UiIcon name="search" size={16} />
            <input
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              placeholder={tr('Search messages…')}
              autoFocus
            />
          </div>
          <button className="primary small" type="submit" disabled={loading || !query.trim()}>
            {loading ? tr('Searching…') : tr('Search')}
          </button>
        </form>
        {error && <div className="auth-error">{error}</div>}
        <p className="field-hint search-filter-hint">
          {tr('Filter with from:user, in:#channel, has:attachment, before:YYYY-MM-DD, after:YYYY-MM-DD')}
        </p>
        {results === null && !loading && <p className="field-hint">{tr('Type a keyword to search messages in this community.')}</p>}
        {results !== null && results.length === 0 && !loading && <p className="field-hint">{tr('No messages found.')}</p>}
        {results !== null && results.length > 0 && (
          <>
            <div className="search-result-count">{tr('{count} results', { count: results.length })}</div>
            <div className="search-results">
              {results.map((r) => (
                <button type="button" className="search-result" key={r.event_id} onClick={() => onSelect(r)}>
                  <div className="search-result-meta">
                    <span className="search-result-channel">#{r.channel_name}</span>
                    <span className="search-result-actor">{r.actor}</span>
                    <span className="search-result-time">{new Date(r.created_at).toLocaleString()}</span>
                  </div>
                  <div className="search-result-content">{highlight(r.content, submitted)}</div>
                </button>
              ))}
            </div>
          </>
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
