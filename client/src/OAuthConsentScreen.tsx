import { useEffect, useMemo, useState } from 'react';
import { Api, ApiError, readStoredSessionTokens } from './api';
import { useI18n } from './i18n';
import type { OAuthAuthorizeInfo, StoredSession } from './types';

function oauthQueryFromLocation(): Record<string, string> {
  const out: Record<string, string> = {};
  try {
    const q = new URLSearchParams(window.location.search);
    for (const key of [
      'client_id',
      'response_type',
      'redirect_uri',
      'scope',
      'state',
      'code_challenge',
      'code_challenge_method',
    ]) {
      const value = q.get(key);
      if (value !== null) out[key] = value;
    }
  } catch {
    // ignore malformed URL
  }
  return out;
}

function scopeLabelKey(scope: string): string {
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

function scopeDescKey(scope: string): string {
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

export default function OAuthConsentScreen({
  session,
  onSessionUpdate,
  onLogout,
}: {
  session: StoredSession;
  onSessionUpdate: (patch: Partial<StoredSession>) => void;
  onLogout: () => void;
}) {
  const { t: tr } = useI18n();
  const api = useMemo(() => {
    const a = new Api(session.serverUrl, session.access_token, session.refresh_token, session.device.device_id);
    a.onTokens = (access, refresh) => onSessionUpdate({ access_token: access, refresh_token: refresh });
    a.getStoredTokens = () => readStoredSessionTokens(a.baseUrl, session.user.user_id, session.device.device_id);
    return a;
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [session.serverUrl]);

  useEffect(() => {
    if (api.accessToken !== session.access_token) api.accessToken = session.access_token;
    if (api.refreshToken !== session.refresh_token) api.refreshToken = session.refresh_token;
  }, [api, session.access_token, session.refresh_token]);

  const query = useMemo(() => oauthQueryFromLocation(), []);
  const [info, setInfo] = useState<OAuthAuthorizeInfo | null>(null);
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    let cancelled = false;
    setLoading(true);
    setError(null);
    if (!query.client_id || !query.redirect_uri) {
      setError(tr('Invalid authorization request. Missing client_id or redirect_uri.'));
      setLoading(false);
      return;
    }
    api
      .getOAuthAuthorize(query)
      .then((res) => {
        if (cancelled) return;
        setInfo(res);
        setLoading(false);
      })
      .catch((err) => {
        if (cancelled) return;
        setError(err instanceof ApiError ? err.message : tr('Failed to load authorization request'));
        setLoading(false);
      });
    return () => {
      cancelled = true;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [api, query]);

  async function decide(decision: 'approve' | 'deny') {
    if (!info || busy) return;
    setBusy(true);
    setError(null);
    try {
      const res = await api.decideOAuthAuthorize({
        ...query,
        response_type: query.response_type || 'code',
        scope: info.scope,
        decision,
      });
      window.location.assign(res.redirect_url);
    } catch (err) {
      setError(err instanceof ApiError ? err.message : tr('Authorization failed'));
      setBusy(false);
    }
  }

  function redirectHost(uri: string): string {
    try {
      return new URL(uri).host || uri;
    } catch {
      return uri;
    }
  }

  return (
    <div className="oauth-consent-page">
      <div className="oauth-consent-card">
        <div className="oauth-consent-brand">
          <span className="oauth-consent-logo">L.</span>
          <span>{tr('Linoa authorization')}</span>
        </div>
        {loading && <p className="field-hint">{tr('Loading…')}</p>}
        {!loading && error && !info && (
          <>
            <h1>{tr('Authorization request failed')}</h1>
            <div className="auth-error">{error}</div>
            <div className="oauth-consent-actions">
              <button type="button" className="secondary" onClick={() => window.location.assign('/')}>
                {tr('Back to Linoa')}
              </button>
            </div>
          </>
        )}
        {!loading && info && (
          <>
            <p className="oauth-consent-kicker">{tr('An external application wants to access your account')}</p>
            <h1>{tr('Authorize {app}?', { app: info.app.name })}</h1>
            {info.app.description && <p className="oauth-consent-description">{info.app.description}</p>}
            <div className="oauth-consent-meta">
              <div>
                <span>{tr('Signed in as')}</span>
                <strong>{info.requested_by}</strong>
              </div>
              <div>
                <span>{tr('Redirects to')}</span>
                <strong>{redirectHost(info.redirect_uri)}</strong>
              </div>
              {info.app.owner_handle && (
                <div>
                  <span>{tr('Developer')}</span>
                  <strong>{info.app.owner_handle}</strong>
                </div>
              )}
            </div>
            <div className="oauth-scope-list">
              <h2>{tr('This will allow the app to')}</h2>
              {info.scopes.map((scope) => (
                <div className="oauth-scope-row" key={scope}>
                  <span className="oauth-scope-mark">✓</span>
                  <div>
                    <strong>{tr(scopeLabelKey(scope))}</strong>
                    <p>{info.scope_descriptions[scope] || tr(scopeDescKey(scope))}</p>
                  </div>
                </div>
              ))}
            </div>
            {error && <div className="auth-error">{error}</div>}
            <div className="oauth-consent-actions">
              <button type="button" className="secondary" disabled={busy} onClick={() => void decide('deny')}>
                {tr('Deny')}
              </button>
              <button type="button" className="primary" disabled={busy} onClick={() => void decide('approve')}>
                {busy ? tr('Authorizing…') : tr('Authorize')}
              </button>
            </div>
            <div className="oauth-consent-foot">
              <button type="button" className="text-btn" onClick={onLogout}>
                {tr('Use a different account')}
              </button>
            </div>
          </>
        )}
      </div>
    </div>
  );
}
