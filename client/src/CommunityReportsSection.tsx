import { useCallback, useEffect, useState } from 'react';
import { Api, ApiError } from './api';
import { useI18n } from './i18n';
import type { Community, ReportView } from './types';

type ReportTab = 'open' | 'resolved' | 'dismissed' | 'all';

function formatReportTime(iso: string): string {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return '';
  return d.toLocaleString();
}

export function CommunityReportsSection({
  api,
  community,
  onOpenMessage,
  showToast,
}: {
  api: Api;
  community: Community;
  onOpenMessage?: (channelId: string, eventId: string) => void;
  showToast: (msg: string) => void;
}) {
  const { t: tr } = useI18n();
  const [tab, setTab] = useState<ReportTab>('open');
  const [reports, setReports] = useState<ReportView[] | null>(null);
  const [loading, setLoading] = useState(false);
  const [busyId, setBusyId] = useState<string | null>(null);
  const [notes, setNotes] = useState<Record<string, string>>({});

  const load = useCallback(async () => {
    setLoading(true);
    try {
      const res = await api.listReports(community.community_id, tab);
      setReports(res.reports ?? []);
    } catch (err) {
      if (err instanceof ApiError && err.status === 404) {
        setReports([]);
        return;
      }
      showToast(err instanceof ApiError ? err.message : tr('Failed to load reports'));
      setReports((cur) => cur ?? []);
    } finally {
      setLoading(false);
    }
  }, [api, community.community_id, showToast, tab, tr]);

  useEffect(() => {
    void load();
  }, [load]);

  async function updateStatus(rep: ReportView, status: 'resolved' | 'dismissed' | 'open') {
    setBusyId(rep.report_id);
    try {
      const note = notes[rep.report_id]?.trim();
      await api.updateReport(community.community_id, rep.report_id, {
        status,
        ...(note ? { note } : {}),
      });
      showToast(
        status === 'resolved'
          ? tr('Report resolved')
          : status === 'dismissed'
            ? tr('Report dismissed')
            : tr('Report reopened'),
      );
      await load();
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to update report'));
    } finally {
      setBusyId(null);
    }
  }

  const tabs: { id: ReportTab; label: string }[] = [
    { id: 'open', label: tr('Unresolved') },
    { id: 'resolved', label: tr('Resolved') },
    { id: 'dismissed', label: tr('Dismissed') },
    { id: 'all', label: tr('All') },
  ];

  return (
    <section className="settings-section reports-section">
      <h3>{tr('Moderation reports')}</h3>
      <p className="field-hint">{tr('Reports submitted by members appear here for review.')}</p>

      <div className="asset-tabs" role="tablist">
        {tabs.map((t) => (
          <button
            key={t.id}
            type="button"
            role="tab"
            aria-selected={tab === t.id}
            className={tab === t.id ? 'active' : ''}
            onClick={() => setTab(t.id)}
          >
            {t.label}
          </button>
        ))}
      </div>

      {loading && reports === null && <p className="field-hint">{tr('Loading…')}</p>}
      {reports !== null && reports.length === 0 && (
        <p className="field-hint">{tab === 'open' ? tr('No open reports.') : tr('No reports.')}</p>
      )}
      {reports !== null && reports.length > 0 && (
        <div className="report-list">
          {reports.map((rep) => {
            const statusLabel =
              rep.status === 'open' ? tr('Unresolved') : rep.status === 'resolved' ? tr('Resolved') : tr('Dismissed');
            const msg = rep.message;
            const preview = msg
              ? msg.redacted
                ? tr('(deleted message)')
                : msg.content || (msg.attachment_count > 0 ? tr('Attachment') : '')
              : tr('Original message unavailable');
            return (
              <article key={rep.report_id} className={`report-card report-${rep.status}`}>
                <div className="report-card-head">
                  <span className={`report-status-badge ${rep.status}`}>{statusLabel}</span>
                  <span className="report-reason">{rep.reason}</span>
                  <span className="report-time">{formatReportTime(rep.created_at)}</span>
                </div>
                <div className="report-reporter">
                  {tr('Reported by {name}', {
                    name: `${rep.reporter_display_name || rep.reporter} (${rep.reporter})`,
                  })}
                </div>
                <div className="report-message">
                  {msg && (
                    <div className="report-message-meta">
                      <strong>{msg.actor_display_name || msg.actor}</strong>
                      <span>{msg.actor}</span>
                      <span>#{msg.channel_name}</span>
                    </div>
                  )}
                  <div className={`report-message-preview ${msg?.redacted ? 'deleted' : ''}`}>{preview}</div>
                  {msg && !msg.redacted && msg.attachment_count > 0 && msg.content && (
                    <div className="field-hint">
                      {tr('{count} attachments', { count: msg.attachment_count })}
                    </div>
                  )}
                </div>
                {rep.resolved_by && (
                  <div className="report-resolution">
                    {rep.status === 'dismissed'
                      ? tr('Dismissed by {name}', { name: rep.resolved_by })
                      : tr('Resolved by {name}', { name: rep.resolved_by })}
                    {rep.resolved_at ? ` · ${formatReportTime(rep.resolved_at)}` : ''}
                    {rep.resolution_note ? ` — ${rep.resolution_note}` : ''}
                  </div>
                )}
                <div className="report-actions">
                  {msg && !msg.redacted && onOpenMessage && (
                    <button
                      type="button"
                      className="secondary small"
                      onClick={() => onOpenMessage(rep.channel_id, rep.message_event_id)}
                    >
                      {tr('View message')}
                    </button>
                  )}
                  {rep.status === 'open' ? (
                    <>
                      <input
                        className="report-note-input"
                        value={notes[rep.report_id] ?? ''}
                        onChange={(e) => setNotes((prev) => ({ ...prev, [rep.report_id]: e.target.value }))}
                        placeholder={tr('Note (optional)')}
                        maxLength={500}
                      />
                      <button
                        type="button"
                        className="primary small"
                        disabled={busyId === rep.report_id}
                        onClick={() => void updateStatus(rep, 'resolved')}
                      >
                        {tr('Resolve')}
                      </button>
                      <button
                        type="button"
                        className="secondary small"
                        disabled={busyId === rep.report_id}
                        onClick={() => void updateStatus(rep, 'dismissed')}
                      >
                        {tr('Dismiss')}
                      </button>
                    </>
                  ) : (
                    <button
                      type="button"
                      className="secondary small"
                      disabled={busyId === rep.report_id}
                      onClick={() => void updateStatus(rep, 'open')}
                    >
                      {tr('Reopen')}
                    </button>
                  )}
                </div>
              </article>
            );
          })}
        </div>
      )}
    </section>
  );
}
