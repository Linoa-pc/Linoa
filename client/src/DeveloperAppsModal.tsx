import { useCallback, useEffect, useState } from 'react';
import { Api, ApiError } from './api';
import { useI18n } from './i18n';
import type { OAuthApp, OAuthConnection } from './types';

const SCOPES = ['profile', 'read', 'write', 'gateway', 'e2ee'] as const;

function scopeLabel(scope: string): string {
  switch (scope) {
    case 'profile':
      return 'Profile';
    case 'read':
      return 'Read data';
    case 'write':
      return 'Write data';
    case 'gateway':
      return 'Realtime gateway';
    case 'e2ee':
      return 'End-to-end encryption';
    default:
      return scope;
  }
}

function scopeDescription(scope: string): string {
  switch (scope) {
    case 'profile':
      return 'Read your basic profile and user information.';
    case 'read':
      return 'Read communities, channels, messages, members, search, and bookmarks.';
    case 'write':
      return 'Send and manage messages, reactions, read state, bookmarks, and profile changes.';
    case 'gateway':
      return 'Connect to the real-time gateway for live events.';
    case 'e2ee':
      return 'Use end-to-end encryption keys, envelopes, attachments, and backups.';
    default:
      return '';
  }
}

export default function DeveloperAppsModal({
  api,
  showToast,
  onClose,
}: {
  api: Api;
  showToast: (msg: string) => void;
  onClose: () => void;
}) {
  const { t: tr } = useI18n();
  const [tab, setTab] = useState<'apps' | 'connected'>('apps');
  const [apps, setApps] = useState<OAuthApp[] | null>(null);
  const [connections, setConnections] = useState<OAuthConnection[] | null>(null);
  const [name, setName] = useState('');
  const [description, setDescription] = useState('');
  const [redirectUris, setRedirectUris] = useState('');
  const [clientType, setClientType] = useState<'public' | 'confidential'>('public');
  const [scopes, setScopes] = useState<string[]>([...SCOPES]);
  const [creating, setCreating] = useState(false);
  const [created, setCreated] = useState<{ app: OAuthApp; secret: string | null } | null>(null);
  const [copied, setCopied] = useState<string | null>(null);

  const load = useCallback(async () => {
    try {
      const res = await api.listOAuthApps();
      setApps(res.apps ?? []);
    } catch (err) {
      setApps([]);
      showToast(err instanceof ApiError ? err.message : tr('Failed to load OAuth apps'));
    }
    try {
      const res = await api.listOAuthConnections();
      setConnections(res.connections ?? []);
    } catch (err) {
      setConnections([]);
      showToast(err instanceof ApiError ? err.message : tr('Failed to load connected apps'));
    }
  }, [api, showToast, tr]);

  useEffect(() => {
    void load();
  }, [load]);

  function toggleScope(scope: string) {
    setScopes((prev) => (prev.includes(scope) ? prev.filter((s) => s !== scope) : [...prev, scope]));
  }

  async function createApp(e: React.FormEvent) {
    e.preventDefault();
    if (creating || !name.trim()) return;
    const uris = redirectUris
      .split(/\r?\n/)
      .map((line) => line.trim())
      .filter(Boolean);
    if (uris.length === 0) {
      showToast(tr('Enter at least one redirect URI'));
      return;
    }
    if (scopes.length === 0) {
      showToast(tr('Select at least one scope'));
      return;
    }
    setCreating(true);
    try {
      const res = await api.createOAuthApp({
        name: name.trim(),
        description: description.trim(),
        redirect_uris: uris,
        scopes,
        client_type: clientType,
      });
      setCreated({ app: res.app, secret: res.client_secret });
      setApps((prev) => [res.app, ...(prev ?? [])]);
      setName('');
      setDescription('');
      setRedirectUris('');
      setClientType('public');
      setScopes([...SCOPES]);
      showToast(tr('OAuth app created'));
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to create OAuth app'));
    } finally {
      setCreating(false);
    }
  }

  async function deleteApp(app: OAuthApp) {
    if (!window.confirm(tr('Delete app {name}? All tokens for this app will be revoked.', { name: app.name }))) return;
    try {
      await api.deleteOAuthApp(app.app_id);
      setApps((prev) => (prev ?? []).filter((a) => a.app_id !== app.app_id));
      if (created?.app.app_id === app.app_id) setCreated(null);
      showToast(tr('OAuth app deleted'));
      await load();
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to delete OAuth app'));
    }
  }

  async function revokeConnection(conn: OAuthConnection) {
    if (!window.confirm(tr('Revoke access for {name}?', { name: conn.name }))) return;
    try {
      await api.revokeOAuthConnection(conn.token_id);
      setConnections((prev) => (prev ?? []).filter((c) => c.token_id !== conn.token_id));
      showToast(tr('App access revoked'));
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to revoke app access'));
    }
  }

  async function copyText(text: string, key: string, label: string) {
    try {
      await navigator.clipboard.writeText(text);
      setCopied(key);
      window.setTimeout(() => setCopied((cur) => (cur === key ? null : cur)), 2000);
      showToast(tr('{label} copied', { label }));
    } catch {
      window.prompt(tr('Copy {label}', { label }), text);
    }
  }

  return (
    <div className="modal-backdrop" onClick={onClose}>
      <div className="modal settings-modal oauth-apps-modal" role="dialog" aria-modal="true" onClick={(e) => e.stopPropagation()}>
        <h2>{tr('Apps & integrations')}</h2>
        <p className="modal-sub">
          {tr('Register OAuth 2.0 applications so external clients and services can connect to your Linoa account with explicit scopes.')}
        </p>
        <div className="asset-tabs oauth-tabs">
          <button type="button" className={tab === 'apps' ? 'active' : ''} onClick={() => setTab('apps')}>
            {tr('Developer apps')}
          </button>
          <button type="button" className={tab === 'connected' ? 'active' : ''} onClick={() => setTab('connected')}>
            {tr('Connected apps')}
          </button>
        </div>

        {tab === 'apps' && (
          <>
            {created && (
              <div className="oauth-secret-panel">
                <div className="oauth-secret-title">{tr('App created: {name}', { name: created.app.name })}</div>
                <p className="field-hint">{tr('Copy the client ID now. For confidential clients, copy the client secret now — it will not be shown again.')}</p>
                <div className="oauth-credential-row">
                  <code>{created.app.client_id}</code>
                  <button
                    type="button"
                    className="secondary small"
                    onClick={() => void copyText(created.app.client_id, 'client', tr('Client ID'))}
                  >
                    {copied === 'client' ? tr('Copied!') : tr('Copy client ID')}
                  </button>
                </div>
                {created.secret && (
                  <div className="oauth-credential-row">
                    <code>{created.secret}</code>
                    <button
                      type="button"
                      className="secondary small"
                      onClick={() => void copyText(created.secret ?? '', 'secret', tr('Client secret'))}
                    >
                      {copied === 'secret' ? tr('Copied!') : tr('Copy client secret')}
                    </button>
                  </div>
                )}
              </div>
            )}

            <form className="oauth-app-form" onSubmit={createApp}>
              <h3>{tr('Register a new app')}</h3>
              <label>
                {tr('App name')}
                <input value={name} onChange={(e) => setName(e.target.value)} maxLength={80} placeholder={tr('My Linoa Client')} />
              </label>
              <label>
                {tr('Description (optional)')}
                <input value={description} onChange={(e) => setDescription(e.target.value)} maxLength={500} placeholder={tr('What does this app do?')} />
              </label>
              <label>
                {tr('Redirect URIs (one per line)')}
                <textarea
                  value={redirectUris}
                  onChange={(e) => setRedirectUris(e.target.value)}
                  rows={3}
                  placeholder={'https://app.example/callback\nhttp://127.0.0.1:3000/callback'}
                />
              </label>
              <p className="field-hint">
                {tr('Use HTTPS, loopback HTTP (127.0.0.1/localhost), or a linoa:// callback. PKCE with S256 is required.')}
              </p>
              <label>
                {tr('Client type')}
                <select value={clientType} onChange={(e) => setClientType(e.target.value as 'public' | 'confidential')}>
                  <option value="public">{tr('Public (PKCE, no secret)')}</option>
                  <option value="confidential">{tr('Confidential (client secret required)')}</option>
                </select>
              </label>
              <div className="oauth-scope-picker">
                <div className="oauth-scope-picker-title">{tr('Allowed scopes')}</div>
                {SCOPES.map((scope) => (
                  <label className="oauth-scope-check" key={scope}>
                    <input type="checkbox" checked={scopes.includes(scope)} onChange={() => toggleScope(scope)} />
                    <span>
                      <strong>{tr(scopeLabel(scope))}</strong>
                      <small>{tr(scopeDescription(scope))}</small>
                    </span>
                  </label>
                ))}
              </div>
              <div className="inline-actions">
                <button type="submit" className="primary small" disabled={creating || !name.trim()}>
                  {creating ? tr('Creating…') : tr('Create app')}
                </button>
              </div>
            </form>

            <div className="oauth-list-head">{tr('Your apps')}</div>
            {apps === null && <p className="field-hint">{tr('Loading…')}</p>}
            {apps !== null && apps.length === 0 && <div className="admin-empty">{tr('No OAuth apps yet.')}</div>}
            {apps !== null && apps.length > 0 && (
              <div className="oauth-card-list">
                {apps.map((app) => (
                  <div className="oauth-card" key={app.app_id}>
                    <div className="oauth-card-main">
                      <div className="oauth-card-title">
                        <strong>{app.name}</strong>
                        <span className="badge">{app.client_type === 'confidential' ? tr('Confidential') : tr('Public')}</span>
                      </div>
                      {app.description && <p className="oauth-card-desc">{app.description}</p>}
                      <div className="oauth-card-meta">
                        <span>
                          {tr('Client ID')}: <code>{app.client_id}</code>
                        </span>
                        <button
                          type="button"
                          className="text-btn"
                          onClick={() => void copyText(app.client_id, `app-${app.app_id}`, tr('Client ID'))}
                        >
                          {copied === `app-${app.app_id}` ? tr('Copied!') : tr('Copy')}
                        </button>
                      </div>
                      <div className="oauth-card-meta">
                        <span>{tr('Redirect URIs')}:</span>
                        <code>{app.redirect_uris.join(', ')}</code>
                      </div>
                      <div className="oauth-chip-row">
                        {app.scopes.map((scope) => (
                          <span className="oauth-chip" key={scope}>
                            {tr(scopeLabel(scope))}
                          </span>
                        ))}
                      </div>
                    </div>
                    <button type="button" className="danger small" onClick={() => void deleteApp(app)}>
                      {tr('Delete')}
                    </button>
                  </div>
                ))}
              </div>
            )}
          </>
        )}

        {tab === 'connected' && (
          <>
            {connections === null && <p className="field-hint">{tr('Loading…')}</p>}
            {connections !== null && connections.length === 0 && (
              <div className="admin-empty">{tr('No apps are connected to your account.')}</div>
            )}
            {connections !== null && connections.length > 0 && (
              <div className="oauth-card-list">
                {connections.map((conn) => (
                  <div className="oauth-card" key={conn.token_id}>
                    <div className="oauth-card-main">
                      <div className="oauth-card-title">
                        <strong>{conn.name}</strong>
                      </div>
                      {conn.description && <p className="oauth-card-desc">{conn.description}</p>}
                      <div className="oauth-card-meta">
                        <span>
                          {tr('Authorized {time}', { time: new Date(conn.created_at).toLocaleString() })}
                          {conn.last_used_at ? ` · ${tr('Last used {time}', { time: new Date(conn.last_used_at).toLocaleString() })}` : ''}
                        </span>
                      </div>
                      <div className="oauth-chip-row">
                        {conn.scopes.map((scope) => (
                          <span className="oauth-chip" key={scope}>
                            {tr(scopeLabel(scope))}
                          </span>
                        ))}
                      </div>
                    </div>
                    <button type="button" className="danger small" onClick={() => void revokeConnection(conn)}>
                      {tr('Revoke')}
                    </button>
                  </div>
                ))}
              </div>
            )}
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
