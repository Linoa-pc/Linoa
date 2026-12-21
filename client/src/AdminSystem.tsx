import { useEffect, useState } from 'react';
import { Api, ApiError } from './api';
import { useI18n } from './i18n';
import type { AuditLogEntry, EquivocationProof, ServerMetrics } from './types';

export default function AdminSystem({ api, showToast }: { api: Api; showToast: (msg: string) => void }) {
  const { t: tr } = useI18n();
  const [metrics, setMetrics] = useState<{ server_name: string; uptime_seconds: number; metrics: ServerMetrics } | null>(null);
  const [logs, setLogs] = useState<AuditLogEntry[] | null>(null);
  const [actionFilter, setActionFilter] = useState('');
  const [actorFilter, setActorFilter] = useState('');
  const [appliedAction, setAppliedAction] = useState('');
  const [appliedActor, setAppliedActor] = useState('');
  const [busy, setBusy] = useState(false);
  const [proofs, setProofs] = useState<EquivocationProof[] | null>(null);
  const [syncing, setSyncing] = useState(false);

  useEffect(() => {
    let cancelled = false;
    api
      .getServerMetrics()
      .then((res) => {
        if (!cancelled) setMetrics(res);
      })
      .catch((err) => {
        if (!cancelled) showToast(err instanceof ApiError ? err.message : tr('Failed to load metrics'));
      });
    return () => {
      cancelled = true;
    };
  }, [api, showToast, tr]);

  useEffect(() => {
    let cancelled = false;
    api
      .listAuditLogs({ limit: 150, action: appliedAction, actor: appliedActor })
      .then((res) => {
        if (!cancelled) setLogs(res.logs ?? []);
      })
      .catch((err) => {
        if (cancelled) return;
        setLogs([]);
        showToast(err instanceof ApiError ? err.message : tr('Failed to load audit logs'));
      });
    return () => {
      cancelled = true;
    };
  }, [api, appliedAction, appliedActor, showToast, tr]);

  useEffect(() => {
    let cancelled = false;
    api
      .listEquivocationProofs()
      .then((res) => {
        if (!cancelled) setProofs(res.proofs ?? []);
      })
      .catch((err) => {
        if (cancelled) return;
        setProofs([]);
        showToast(err instanceof ApiError ? err.message : tr('Failed to load integrity proofs'));
      });
    return () => {
      cancelled = true;
    };
  }, [api, showToast, tr]);

  async function syncCheckpointsNow() {
    if (syncing) return;
    setSyncing(true);
    try {
      const res = await api.syncCheckpoints();
      setProofs(res.proofs ?? []);
      showToast(
        (res.proofs ?? []).length > 0 ? tr('Equivocation detected') : tr('Checkpoints verified'),
      );
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to verify checkpoints'));
    } finally {
      setSyncing(false);
    }
  }

  async function downloadBackup() {
    setBusy(true);
    try {
      const blob = await api.downloadServerBackup();
      const url = URL.createObjectURL(blob);
      const a = document.createElement('a');
      a.href = url;
      a.download = `linoa-backup-${new Date().toISOString().slice(0, 19).replace(/[:T]/g, '-')}.zip`;
      document.body.appendChild(a);
      a.click();
      a.remove();
      window.setTimeout(() => URL.revokeObjectURL(url), 1000);
      showToast(tr('Server backup downloaded'));
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to download server backup'));
    } finally {
      setBusy(false);
    }
  }

  const metricItems: { key: keyof ServerMetrics; label: string }[] = [
    { key: 'users', label: tr('Users') },
    { key: 'communities', label: tr('Communities') },
    { key: 'channels', label: tr('Channels') },
    { key: 'members', label: tr('Member records') },
    { key: 'messages', label: tr('Messages') },
    { key: 'events', label: tr('Events') },
    { key: 'attachments', label: tr('Attachments') },
    { key: 'e2ee_envelopes', label: tr('E2EE envelopes') },
    { key: 'sessions_active', label: tr('Active sessions') },
    { key: 'devices_active', label: tr('Active devices') },
    { key: 'invites', label: tr('Active invites') },
    { key: 'audit_logs', label: tr('Audit entries') },
  ];

  function uptimeText(seconds: number): string {
    const d = Math.floor(seconds / 86400);
    const h = Math.floor((seconds % 86400) / 3600);
    const m = Math.floor((seconds % 3600) / 60);
    return d > 0 ? `${d}d ${h}h ${m}m` : h > 0 ? `${h}h ${m}m` : `${m}m`;
  }

  return (
    <>
      <div className="admin-page-head">
        <h1>{tr('System & audit')}</h1>
        <p className="admin-page-desc">{tr('Server metrics, audit log, and backup download.')}</p>
      </div>

      <section className="admin-section-card">
        <div className="admin-section-head">
          <h2>{tr('Metrics')}</h2>
          {metrics && (
            <span className="admin-cell-dim">
              {metrics.server_name} · {tr('uptime')} {uptimeText(metrics.uptime_seconds)}
            </span>
          )}
        </div>
        {!metrics && <p className="admin-cell-dim">{tr('Loading…')}</p>}
        {metrics && (
          <div className="admin-metrics-grid">
            {metricItems.map((item) => (
              <div className="admin-metric-card" key={item.key}>
                <div className="admin-metric-value">{metrics.metrics[item.key]}</div>
                <div className="admin-metric-label">{item.label}</div>
              </div>
            ))}
          </div>
        )}
      </section>

      <section className="admin-section-card">
        <div className="admin-section-head">
          <div>
            <h2>{tr('Server backup')}</h2>
            <p className="admin-section-desc">
              {tr('Downloads a ZIP containing a consistent database snapshot, server identity/key files, VAPID keys, and media blobs. Store it securely.')}
            </p>
          </div>
          <button type="button" className="primary small" disabled={busy} onClick={() => void downloadBackup()}>
            {busy ? tr('Preparing…') : tr('Download backup')}
          </button>
        </div>
      </section>

      <section className="admin-section-card">
        <div className="admin-section-head">
          <div>
            <h2>{tr('Integrity checkpoints')}</h2>
            <p className="admin-section-desc">
              {tr('Host-signed log checkpoints are exchanged with participant servers to detect conflicting logs (equivocation).')}
            </p>
          </div>
          <button type="button" className="secondary small" disabled={syncing} onClick={() => void syncCheckpointsNow()}>
            {syncing ? tr('Verifying…') : tr('Verify now')}
          </button>
        </div>
        {proofs === null && <p className="admin-cell-dim">{tr('Loading…')}</p>}
        {proofs !== null && proofs.length === 0 && (
          <div className="admin-empty">{tr('No equivocation detected.')}</div>
        )}
        {proofs !== null && proofs.length > 0 && (
          <div className="equivocation-list">
            {proofs.map((proof) => (
              <div className="equivocation-card" key={proof.proof_id}>
                <div className="equivocation-head">
                  <span className="equivocation-title">{tr('Equivocation detected')}</span>
                  <span className="admin-cell-dim">{new Date(proof.detected_at).toLocaleString()}</span>
                </div>
                <div className="equivocation-meta">
                  {tr('Host')}: <strong>{proof.host}</strong> · {tr('Sequence')}: <strong>{proof.seq}</strong> ·{' '}
                  {tr('Community')}: <code>{proof.community_id}</code>
                </div>
                <div className="equivocation-heads">
                  <div>
                    <span className="admin-cell-dim">{tr('Observed event A')}</span>
                    <code>{proof.event_id_a}</code>
                    <code className="equivocation-hash">{proof.event_hash_a}</code>
                  </div>
                  <div>
                    <span className="admin-cell-dim">{tr('Observed event B')}</span>
                    <code>{proof.event_id_b}</code>
                    <code className="equivocation-hash">{proof.event_hash_b}</code>
                  </div>
                </div>
                <div className="admin-cell-dim">
                  {tr('Reported by {server}', { server: proof.source_server })}
                </div>
              </div>
            ))}
          </div>
        )}
      </section>

      <section className="admin-section-card">
        <div className="admin-section-head">
          <h2>{tr('Audit log')}</h2>
        </div>
        <form
          className="admin-filter-card"
          onSubmit={(e) => {
            e.preventDefault();
            setAppliedAction(actionFilter.trim());
            setAppliedActor(actorFilter.trim());
          }}
        >
          <input
            className="admin-search-input"
            value={actionFilter}
            onChange={(e) => setActionFilter(e.target.value)}
            placeholder={tr('Filter by action…')}
          />
          <input
            className="admin-search-input"
            value={actorFilter}
            onChange={(e) => setActorFilter(e.target.value)}
            placeholder={tr('Filter by actor handle…')}
          />
          <button type="submit" className="primary small">
            {tr('Filter')}
          </button>
          <button
            type="button"
            className="secondary small"
            onClick={() => {
              setActionFilter('');
              setActorFilter('');
              setAppliedAction('');
              setAppliedActor('');
            }}
          >
            {tr('Clear')}
          </button>
        </form>
        {logs === null && <p className="admin-cell-dim">{tr('Loading…')}</p>}
        {logs !== null && logs.length === 0 && <div className="admin-empty">{tr('No audit entries.')}</div>}
        {logs !== null && logs.length > 0 && (
          <div className="admin-table-wrap">
            <table className="admin-table">
              <thead>
                <tr>
                  <th>{tr('Time')}</th>
                  <th>{tr('Actor')}</th>
                  <th>{tr('Action')}</th>
                  <th>{tr('Target')}</th>
                  <th>{tr('Detail')}</th>
                </tr>
              </thead>
              <tbody>
                {logs.map((entry) => (
                  <tr key={entry.id}>
                    <td className="admin-cell-dim">{new Date(entry.created_at).toLocaleString()}</td>
                    <td>{entry.actor_handle}</td>
                    <td className="admin-mono">{entry.action}</td>
                    <td className="admin-mono admin-cell-dim">{entry.target}</td>
                    <td className="admin-cell-dim">{entry.detail}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>
    </>
  );
}
