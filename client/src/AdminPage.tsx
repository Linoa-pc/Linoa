import { useCallback, useEffect, useMemo, useState } from 'react';
import { Api, ApiError, readStoredSessionTokens } from './api';
import AdminSystem from './AdminSystem';
import { LangSwitch, useI18n } from './i18n';
import { ServerIdentityNote, ServerSettingsFields } from './ServerSettings';
import { UiIcon } from './UiIcon';
import type {
  AdminCommunitySummary,
  AdminUser,
  FederationBlock,
  CreatedServerBot,
  ServerInvite,
  ServerSettingsInput,
  ServerSetupState,
  StoredSession,
  User,
} from './types';

type AdminSection = 'users' | 'communities' | 'invites' | 'bots' | 'federation' | 'settings' | 'system';

const ADMIN_ROUTES: Record<AdminSection, string> = {
  users: '/admin',
  communities: '/admin/communities',
  invites: '/admin/invites',
  bots: '/admin/bots',
  federation: '/admin/federation',
  settings: '/admin/settings',
  system: '/admin/system',
};

function sectionFromPath(): AdminSection {
  const p = window.location.pathname.replace(/\/+$/, '') || '/';
  if (p === '/admin/communities') return 'communities';
  if (p === '/admin/invites') return 'invites';
  if (p === '/admin/bots') return 'bots';
  if (p === '/admin/federation') return 'federation';
  if (p === '/admin/settings') return 'settings';
  if (p === '/admin/system') return 'system';
  return 'users';
}

function initials(name: string): string {
  const parts = name.trim().split(/\s+/).filter(Boolean);
  if (parts.length === 0) return '?';
  if (parts.length === 1) return parts[0].slice(0, 2).toUpperCase();
  return (parts[0][0] + parts[1][0]).toUpperCase();
}

function formatDate(value: string): string {
  const d = new Date(value);
  return Number.isNaN(d.getTime()) ? value : d.toLocaleString();
}

function AdminAvatar({
  api,
  user,
  size = 36,
}: {
  api: Api;
  user: { handle: string; display_name: string; avatar?: unknown };
  size?: number;
}) {
  const [url, setUrl] = useState<string | null>(null);
  useEffect(() => {
    let cancelled = false;
    let objectUrl: string | null = null;
    setUrl(null);
    if (!user.avatar) return;
    api
      .fetchAvatar(user.handle)
      .then((blob) => {
        if (cancelled) return;
        objectUrl = URL.createObjectURL(blob);
        setUrl(objectUrl);
      })
      .catch(() => {
        if (!cancelled) setUrl(null);
      });
    return () => {
      cancelled = true;
      if (objectUrl) URL.revokeObjectURL(objectUrl);
    };
  }, [api, user.handle, user.avatar]);
  return (
    <span className="avatar admin-avatar" style={{ width: size, height: size }}>
      {url ? <img src={url} alt="" /> : initials(user.display_name || user.handle)}
    </span>
  );
}

export default function AdminPage({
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

  const [me, setMe] = useState<User>(session.user);
  const [access, setAccess] = useState<'checking' | 'admin' | 'denied'>('checking');
  const [setup, setSetup] = useState<ServerSetupState | null>(null);
  const [section, setSection] = useState<AdminSection>(() => sectionFromPath());
  const [toast, setToast] = useState<string | null>(null);

  const showToast = useCallback((msg: string) => {
    setToast(msg);
    window.setTimeout(() => setToast((cur) => (cur === msg ? null : cur)), 4000);
  }, []);

  useEffect(() => {
    let cancelled = false;
    (async () => {
      try {
        const u = await api.getMe();
        if (cancelled) return;
        setMe(u);
        if (!u.is_server_admin) {
          setAccess('denied');
          return;
        }
        const ss = await api.getServerSetup();
        if (cancelled) return;
        setSetup(ss);
        if (ss.setup_required) {
          setSection('settings');
          window.history.replaceState({}, '', ADMIN_ROUTES.settings);
        }
        setAccess('admin');
      } catch (err) {
        if (cancelled) return;
        if (err instanceof ApiError && err.status === 401) {
          onLogout();
          return;
        }
        setAccess('denied');
      }
    })();
    return () => {
      cancelled = true;
    };
  }, [api, onLogout]);

  function go(next: AdminSection) {
    setSection(next);
    window.history.replaceState({}, '', ADMIN_ROUTES[next]);
  }

  async function logout() {
    try {
      await api.logout();
    } catch {
      // ignore
    }
    onLogout();
  }

  if (access === 'checking') {
    return (
      <div className="admin-gate">
        <div className="admin-gate-card">
          <div className="admin-brand-mark">L.</div>
          <p>{tr('Loading…')}</p>
        </div>
      </div>
    );
  }

  if (access === 'denied') {
    return (
      <div className="admin-gate">
        <div className="admin-gate-card">
          <div className="admin-brand-mark">L.</div>
          <h1>{tr('Administrator access required')}</h1>
          <p>{tr('This account does not have permission to open the server admin page.')}</p>
          <a className="primary admin-link-btn" href="/">
            {tr('Back to Linoa')}
          </a>
        </div>
      </div>
    );
  }

  const navItems: { id: AdminSection; label: string; icon: 'users' | 'shield' | 'mail' | 'settings' }[] = [
    { id: 'users', label: tr('Users'), icon: 'users' },
    { id: 'communities', label: tr('Communities'), icon: 'shield' },
  ];
  const configItems: { id: AdminSection; label: string; icon: 'mail' | 'webhook' | 'shield' | 'settings' | 'monitor' }[] = [
    { id: 'invites', label: tr('Server invites'), icon: 'mail' },
    { id: 'bots', label: tr('Bots'), icon: 'webhook' },
    { id: 'federation', label: tr('Federation'), icon: 'shield' },
    { id: 'settings', label: tr('Server settings'), icon: 'settings' },
    { id: 'system', label: tr('System & audit'), icon: 'monitor' },
  ];

  return (
    <div className="admin-shell">
      <aside className="admin-sidebar">
        <div className="admin-brand">
          <div className="admin-brand-mark">L.</div>
          <div className="admin-brand-text">
            <div className="admin-brand-title">{tr('Linoa Admin')}</div>
            <div className="admin-brand-sub">{setup?.display_name || setup?.server_name || session.serverUrl}</div>
          </div>
        </div>

        <nav className="admin-nav" aria-label={tr('Admin navigation')}>
          <div className="admin-nav-group">{tr('Lookup')}</div>
          {navItems.map((item) => (
            <button
              key={item.id}
              type="button"
              className={`admin-nav-item ${section === item.id ? 'active' : ''}`}
              onClick={() => go(item.id)}
            >
              <UiIcon name={item.icon} size={16} />
              <span>{item.label}</span>
            </button>
          ))}
          <div className="admin-nav-group">{tr('Configuration')}</div>
          {configItems.map((item) => (
            <button
              key={item.id}
              type="button"
              className={`admin-nav-item ${section === item.id ? 'active' : ''}`}
              onClick={() => go(item.id)}
            >
              <UiIcon name={item.icon} size={16} />
              <span>{item.label}</span>
            </button>
          ))}
        </nav>

        <div className="admin-sidebar-foot">
          <div className="admin-server-name">{setup?.server_name}</div>
          <a className="admin-nav-item admin-back-link" href="/">
            <UiIcon name="arrow-left" size={16} />
            <span>{tr('Back to Linoa')}</span>
          </a>
        </div>
      </aside>

      <div className="admin-main">
        <header className="admin-topbar">
          <div className="admin-topbar-context">
            <span className="admin-topbar-label">{tr('Server administration')}</span>
          </div>
          <div className="admin-topbar-right">
            <div className="admin-me">
              <AdminAvatar api={api} user={me} size={32} />
              <div className="admin-me-meta">
                <div className="admin-me-name">{me.display_name}</div>
                <div className="admin-me-handle">{me.handle}</div>
              </div>
            </div>
            <LangSwitch />
            <button type="button" className="secondary small" onClick={logout}>
              {tr('Log out')}
            </button>
          </div>
        </header>

        <main className="admin-content">
          {section === 'users' && <AdminUsers api={api} showToast={showToast} />}
          {section === 'communities' && <AdminCommunities api={api} showToast={showToast} />}
          {section === 'invites' && <AdminInvites api={api} showToast={showToast} />}
          {section === 'bots' && <AdminBots api={api} showToast={showToast} />}
          {section === 'federation' && <AdminFederation api={api} showToast={showToast} />}
          {section === 'system' && <AdminSystem api={api} showToast={showToast} />}
          {section === 'settings' && setup && (
            <AdminSettings
              api={api}
              initial={setup}
              onSaved={(next) => setSetup(next)}
              showToast={showToast}
            />
          )}
        </main>
      </div>

      {toast && <div className="toast">{toast}</div>}
    </div>
  );
}

// ---------------- Users ----------------

function AdminUsers({ api, showToast }: { api: Api; showToast: (msg: string) => void }) {
  const { t: tr } = useI18n();
  const [queryInput, setQueryInput] = useState('');
  const [query, setQuery] = useState('');
  const [limit, setLimit] = useState(25);
  const [users, setUsers] = useState<AdminUser[] | null>(null);
  const [total, setTotal] = useState(0);
  const [peek, setPeek] = useState<AdminUser | null>(null);

  useEffect(() => {
    let cancelled = false;
    api
      .listServerUsers(query, limit)
      .then((res) => {
        if (cancelled) return;
        setUsers(res.users);
        setTotal(res.total);
      })
      .catch((err) => {
        if (cancelled) return;
        setUsers([]);
        showToast(err instanceof ApiError ? err.message : tr('Failed to load users'));
      });
    return () => {
      cancelled = true;
    };
  }, [api, query, limit, showToast, tr]);

  function submit(e: React.FormEvent) {
    e.preventDefault();
    setQuery(queryInput.trim());
  }

  function clear() {
    setQueryInput('');
    setQuery('');
  }

  async function copyIds() {
    if (!users || users.length === 0) return;
    const text = users.map((u) => u.user_id).join('\n');
    try {
      await navigator.clipboard.writeText(text);
      showToast(tr('User IDs copied'));
    } catch {
      window.prompt(tr('Copy user IDs'), text);
    }
  }

  return (
    <>
      <div className="admin-page-head">
        <h1>{tr('Users')}</h1>
        <p className="admin-page-desc">{tr('Every account is listed, oldest first. Type to narrow the list.')}</p>
      </div>

      <form className="admin-filter-card" onSubmit={submit}>
        <input
          className="admin-search-input"
          value={queryInput}
          onChange={(e) => setQueryInput(e.target.value)}
          placeholder={tr('Search by user ID, handle, or display name…')}
          aria-label={tr('Search users')}
        />
        <select
          className="admin-limit-select"
          value={limit}
          onChange={(e) => setLimit(Number(e.target.value))}
          aria-label={tr('Results per page')}
        >
          <option value={25}>25</option>
          <option value={50}>50</option>
          <option value={100}>100</option>
        </select>
        <button className="primary" type="submit">
          {tr('Search')}
        </button>
        <button className="secondary" type="button" onClick={clear}>
          {tr('Clear')}
        </button>
      </form>

      <div className="admin-result-bar">
        <span>
          {users === null
            ? tr('Loading…')
            : query
              ? tr('Showing {shown} of {total} users', { shown: users.length, total })
              : tr('{count} users on this instance', { count: total })}
        </span>
        <button type="button" className="secondary small" onClick={copyIds} disabled={!users || users.length === 0}>
          <UiIcon name="copy" size={13} /> {tr('Copy IDs')}
        </button>
      </div>

      {users !== null && users.length === 0 && (
        <div className="admin-empty">{tr('No users match this search.')}</div>
      )}

      {users !== null && users.length > 0 && (
        <div className="admin-table-wrap">
          <table className="admin-table">
            <thead>
              <tr>
                <th>{tr('User')}</th>
                <th>{tr('ID')}</th>
                <th>{tr('Status')}</th>
                <th aria-label={tr('Actions')} />
              </tr>
            </thead>
            <tbody>
              {users.map((u) => (
                <tr key={u.user_id}>
                  <td>
                    <div className="admin-user-cell">
                      <AdminAvatar api={api} user={u} />
                      <div className="admin-user-text">
                        <div className="admin-user-name">{u.display_name}</div>
                        <div className="admin-user-handle">{u.handle}</div>
                      </div>
                    </div>
                  </td>
                  <td className="admin-mono">{u.user_id}</td>
                  <td>
                    <span className={`admin-status-pill ${u.is_server_admin ? 'admin' : ''}`}>
                      {u.is_server_admin ? tr('Administrator') : tr('User')}
                    </span>
                  </td>
                  <td className="admin-row-actions">
                    <button type="button" className="secondary small" onClick={() => setPeek(u)}>
                      {tr('Peek')}
                    </button>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}

      {peek && <AdminUserPeek api={api} user={peek} onClose={() => setPeek(null)} />}
    </>
  );
}

function AdminUserPeek({ api, user, onClose }: { api: Api; user: AdminUser; onClose: () => void }) {
  const { t: tr } = useI18n();
  return (
    <div className="admin-modal-backdrop" onClick={onClose}>
      <div className="admin-modal" role="dialog" aria-modal="true" onClick={(e) => e.stopPropagation()}>
        <div className="admin-peek-head">
          <AdminAvatar api={api} user={user} size={48} />
          <div>
            <h2>{user.display_name}</h2>
            <div className="admin-user-handle">{user.handle}</div>
          </div>
        </div>
        <dl className="admin-peek-grid">
          <div>
            <dt>{tr('User ID')}</dt>
            <dd className="admin-mono">{user.user_id}</dd>
          </div>
          <div>
            <dt>{tr('Status')}</dt>
            <dd>
              <span className={`admin-status-pill ${user.is_server_admin ? 'admin' : ''}`}>
                {user.is_server_admin ? tr('Administrator') : tr('User')}
              </span>
            </dd>
          </div>
          <div>
            <dt>{tr('Joined at')}</dt>
            <dd>{formatDate(user.created_at)}</dd>
          </div>
          <div>
            <dt>{tr('DM policy')}</dt>
            <dd>{user.dm_policy || '—'}</dd>
          </div>
          <div className="admin-peek-full">
            <dt>{tr('Bio')}</dt>
            <dd>{user.bio || '—'}</dd>
          </div>
        </dl>
        <div className="admin-modal-actions">
          <button type="button" className="secondary" onClick={onClose}>
            {tr('Close')}
          </button>
        </div>
      </div>
    </div>
  );
}

// ---------------- Communities ----------------

function AdminCommunities({ api, showToast }: { api: Api; showToast: (msg: string) => void }) {
  const { t: tr } = useI18n();
  const [queryInput, setQueryInput] = useState('');
  const [query, setQuery] = useState('');
  const [limit, setLimit] = useState(25);
  const [communities, setCommunities] = useState<AdminCommunitySummary[] | null>(null);
  const [total, setTotal] = useState(0);
  const [migrating, setMigrating] = useState<string | null>(null);
  const [reloadTick, setReloadTick] = useState(0);

  useEffect(() => {
    let cancelled = false;
    api
      .listServerCommunities(query, limit)
      .then((res) => {
        if (cancelled) return;
        setCommunities(res.communities);
        setTotal(res.total);
      })
      .catch((err) => {
        if (cancelled) return;
        setCommunities([]);
        showToast(err instanceof ApiError ? err.message : tr('Failed to load communities'));
      });
    return () => {
      cancelled = true;
    };
  }, [api, query, limit, showToast, tr, reloadTick]);

  function submit(e: React.FormEvent) {
    e.preventDefault();
    setQuery(queryInput.trim());
  }

  function clear() {
    setQueryInput('');
    setQuery('');
  }

  async function migrateCommunity(c: AdminCommunitySummary) {
    const currentLocal = c.handle.includes('@') ? c.handle.slice(0, c.handle.lastIndexOf('@')) : c.handle;
    const newHost = window.prompt(tr('Target host (host[:port])'), '');
    if (!newHost || !newHost.trim()) return;
    const newLocal = window.prompt(tr('Target community localpart'), currentLocal);
    if (newLocal === null) return;
    if (
      !window.confirm(
        tr('Migrate {name} ({id}) to {host}? This transfers authority irreversibly.', {
          name: c.name,
          id: c.community_id,
          host: newHost.trim(),
        }),
      )
    ) {
      return;
    }
    setMigrating(c.community_id);
    try {
      const res = await api.migrateCommunity(c.community_id, newHost.trim(), newLocal.trim() || currentLocal);
      showToast(tr('Community migrated to {host}', { host: res.migration?.new_host ?? newHost.trim() }));
      setReloadTick((n) => n + 1);
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Migration failed'));
    } finally {
      setMigrating(null);
    }
  }

  async function copyIds() {
    if (!communities || communities.length === 0) return;
    const text = communities.map((c) => c.community_id).join('\n');
    try {
      await navigator.clipboard.writeText(text);
      showToast(tr('Community IDs copied'));
    } catch {
      window.prompt(tr('Copy community IDs'), text);
    }
  }

  return (
    <>
      <div className="admin-page-head">
        <h1>{tr('Communities')}</h1>
        <p className="admin-page-desc">{tr('Communities hosted on this server, oldest first.')}</p>
      </div>

      <form className="admin-filter-card" onSubmit={submit}>
        <input
          className="admin-search-input"
          value={queryInput}
          onChange={(e) => setQueryInput(e.target.value)}
          placeholder={tr('Search by community ID, handle, name, or owner…')}
          aria-label={tr('Search communities')}
        />
        <select
          className="admin-limit-select"
          value={limit}
          onChange={(e) => setLimit(Number(e.target.value))}
          aria-label={tr('Results per page')}
        >
          <option value={25}>25</option>
          <option value={50}>50</option>
          <option value={100}>100</option>
        </select>
        <button className="primary" type="submit">
          {tr('Search')}
        </button>
        <button className="secondary" type="button" onClick={clear}>
          {tr('Clear')}
        </button>
      </form>

      <div className="admin-result-bar">
        <span>
          {communities === null
            ? tr('Loading…')
            : query
              ? tr('Showing {shown} of {total} communities', { shown: communities.length, total })
              : tr('{count} communities on this instance', { count: total })}
        </span>
        <button type="button" className="secondary small" onClick={copyIds} disabled={!communities || communities.length === 0}>
          <UiIcon name="copy" size={13} /> {tr('Copy IDs')}
        </button>
      </div>

      {communities !== null && communities.length === 0 && (
        <div className="admin-empty">{tr('No communities match this search.')}</div>
      )}

      {communities !== null && communities.length > 0 && (
        <div className="admin-table-wrap">
          <table className="admin-table">
            <thead>
              <tr>
                <th>{tr('Community')}</th>
                <th>{tr('Owner')}</th>
                <th>{tr('Members')}</th>
                <th>{tr('Visibility')}</th>
                <th>{tr('ID')}</th>
                <th>{tr('Actions')}</th>
              </tr>
            </thead>
            <tbody>
              {communities.map((c) => (
                <tr key={c.community_id}>
                  <td>
                    <div className="admin-user-cell">
                      <span className="avatar admin-avatar">{initials(c.name)}</span>
                      <div className="admin-user-text">
                        <div className="admin-user-name">{c.name}</div>
                        <div className="admin-user-handle">{c.handle}</div>
                      </div>
                    </div>
                  </td>
                  <td className="admin-cell-dim">{c.owner}</td>
                  <td>{c.member_count}</td>
                  <td>
                    <span className="admin-status-pill">{c.visibility}</span>
                  </td>
                  <td className="admin-mono admin-cell-dim">{c.community_id}</td>
                  <td>
                    <button
                      type="button"
                      className="secondary small"
                      disabled={migrating !== null}
                      onClick={() => migrateCommunity(c)}
                    >
                      {tr('Migrate')}
                    </button>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </>
  );
}

// ---------------- Invites ----------------

function AdminInvites({ api, showToast }: { api: Api; showToast: (msg: string) => void }) {
  const { t: tr } = useI18n();
  const [invites, setInvites] = useState<ServerInvite[] | null>(null);
  const [maxUses, setMaxUses] = useState('');
  const [expiry, setExpiry] = useState('never');
  const [note, setNote] = useState('');
  const [busy, setBusy] = useState(false);
  const [copiedId, setCopiedId] = useState<string | null>(null);

  const load = useCallback(async () => {
    try {
      const res = await api.listServerInvites();
      setInvites(res.invites);
    } catch (err) {
      setInvites([]);
      showToast(err instanceof ApiError ? err.message : tr('Failed to load server invites'));
    }
  }, [api, showToast, tr]);

  useEffect(() => {
    load();
  }, [load]);

  async function createInvite(e: React.FormEvent) {
    e.preventDefault();
    if (busy) return;
    let maxUsesVal: number | null = null;
    if (maxUses.trim()) {
      const n = Number(maxUses);
      if (!Number.isInteger(n) || n < 1) {
        showToast(tr('Max uses must be a positive integer'));
        return;
      }
      maxUsesVal = n;
    }
    const hoursByKey: Record<string, number> = { '1h': 1, '24h': 24, '7d': 24 * 7, '30d': 24 * 30 };
    const hours = hoursByKey[expiry];
    const expires_at = hours ? new Date(Date.now() + hours * 3600 * 1000).toISOString() : null;
    setBusy(true);
    try {
      const res = await api.createServerInvite({ max_uses: maxUsesVal, expires_at, note: note.trim() });
      setInvites((prev) => [res.invite, ...(prev ?? [])]);
      setMaxUses('');
      setExpiry('never');
      setNote('');
      showToast(tr('Server invite created'));
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to create server invite'));
    } finally {
      setBusy(false);
    }
  }

  async function copyInvite(url: string, inviteId: string) {
    try {
      await navigator.clipboard.writeText(url);
      setCopiedId(inviteId);
      window.setTimeout(() => setCopiedId((cur) => (cur === inviteId ? null : cur)), 2000);
      showToast(tr('Server invite link copied'));
    } catch {
      window.prompt(tr('Copy server invite link'), url);
    }
  }

  async function revokeInvite(inv: ServerInvite) {
    if (!window.confirm(tr('Revoke this server invite? The link will stop working immediately.'))) return;
    try {
      await api.revokeServerInvite(inv.invite_id);
      setInvites((prev) => (prev ?? []).map((i) => (i.invite_id === inv.invite_id ? { ...i, revoked: true } : i)));
      showToast(tr('Server invite revoked'));
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to revoke server invite'));
    }
  }

  function statusOf(inv: ServerInvite): { label: string; cls: string } {
    if (inv.revoked) return { label: tr('Revoked'), cls: 'bad' };
    if (inv.max_uses != null && inv.uses >= inv.max_uses) return { label: tr('Exhausted'), cls: 'bad' };
    if (inv.expires_at && new Date(inv.expires_at).getTime() <= Date.now()) return { label: tr('Expired'), cls: 'bad' };
    return { label: tr('Active'), cls: 'ok' };
  }

  return (
    <>
      <div className="admin-page-head">
        <h1>{tr('Server invites')}</h1>
        <p className="admin-page-desc">{tr('Invite links let new users register on this server.')}</p>
      </div>

      <form className="admin-card admin-invite-form" onSubmit={createInvite}>
        <div className="admin-card-title">{tr('Create invite')}</div>
        <div className="invite-create-row server-invite-create">
          <label>
            {tr('Note (optional)')}
            <input
              value={note}
              onChange={(e) => setNote(e.target.value)}
              placeholder={tr('Who is this invite for?')}
              maxLength={120}
            />
          </label>
          <label>
            {tr('Max uses')}
            <input
              type="number"
              min={1}
              value={maxUses}
              onChange={(e) => setMaxUses(e.target.value)}
              placeholder={tr('Unlimited')}
            />
          </label>
          <label>
            {tr('Expires')}
            <select value={expiry} onChange={(e) => setExpiry(e.target.value)}>
              <option value="never">{tr('Never')}</option>
              <option value="1h">{tr('1 hour')}</option>
              <option value="24h">{tr('24 hours')}</option>
              <option value="7d">{tr('7 days')}</option>
              <option value="30d">{tr('30 days')}</option>
            </select>
          </label>
          <button className="primary" type="submit" disabled={busy}>
            {busy ? tr('Creating…') : tr('Create invite')}
          </button>
        </div>
      </form>

      <div className="admin-result-bar">
        <span>{tr('Registration invites')}</span>
      </div>

      {invites === null && <p className="field-hint">{tr('Loading…')}</p>}
      {invites !== null && invites.length === 0 && <div className="admin-empty">{tr('No server invites yet.')}</div>}
      {invites !== null && invites.length > 0 && (
        <div className="invite-list">
          {invites.map((inv) => {
            const st = statusOf(inv);
            return (
              <div className={`invite-card ${st.cls}`} key={inv.invite_id}>
                <div className="invite-info">
                  <div className="invite-code-row">
                    <span className={`invite-status ${st.cls}`}>{st.label}</span>
                    <code className="invite-code">{inv.code}</code>
                  </div>
                  <div className="invite-url">{inv.url}</div>
                  <div className="invite-meta">
                    {inv.note ? `${inv.note} · ` : ''}
                    {inv.max_uses == null
                      ? tr('{uses} uses · unlimited', { uses: inv.uses })
                      : tr('{uses} / {max} uses', { uses: inv.uses, max: inv.max_uses })}
                    {' · '}
                    {inv.expires_at
                      ? tr('Expires {time}', { time: new Date(inv.expires_at).toLocaleString() })
                      : tr('Never expires')}
                    {' · '}
                    {tr('Created by {handle}', { handle: inv.creator_handle })}
                  </div>
                </div>
                <div className="inline-actions">
                  <button type="button" className="secondary small" onClick={() => copyInvite(inv.url, inv.invite_id)}>
                    {copiedId === inv.invite_id ? tr('Copied!') : tr('Copy link')}
                  </button>
                  {!inv.revoked && (
                    <button type="button" className="danger small" onClick={() => revokeInvite(inv)}>
                      {tr('Revoke')}
                    </button>
                  )}
                </div>
              </div>
            );
          })}
        </div>
      )}
    </>
  );
}

// ---------------- Bots ----------------

function AdminBots({ api, showToast }: { api: Api; showToast: (msg: string) => void }) {
  const { t: tr } = useI18n();
  const [bots, setBots] = useState<User[] | null>(null);
  const [handle, setHandle] = useState('');
  const [displayName, setDisplayName] = useState('');
  const [busy, setBusy] = useState(false);
  const [created, setCreated] = useState<CreatedServerBot | null>(null);
  const [copied, setCopied] = useState(false);

  const load = useCallback(async () => {
    try {
      const res = await api.listServerBots();
      setBots(res.bots);
    } catch (err) {
      setBots([]);
      showToast(err instanceof ApiError ? err.message : tr('Failed to load bots'));
    }
  }, [api, showToast, tr]);

  useEffect(() => {
    load();
  }, [load]);

  async function createBot(e: React.FormEvent) {
    e.preventDefault();
    if (busy || !handle.trim()) return;
    setBusy(true);
    try {
      const res = await api.createServerBot({
        handle: handle.trim(),
        display_name: displayName.trim() || handle.trim(),
      });
      setCreated(res);
      setCopied(false);
      setBots((prev) => [...(prev ?? []).filter((b) => b.user_id !== res.bot.user_id), res.bot]);
      setHandle('');
      setDisplayName('');
      showToast(tr('Bot created'));
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to create bot'));
    } finally {
      setBusy(false);
    }
  }

  async function copyToken() {
    if (!created) return;
    try {
      await navigator.clipboard.writeText(created.access_token);
      setCopied(true);
      showToast(tr('Token copied'));
    } catch {
      window.prompt(tr('Copy bot access token'), created.access_token);
    }
  }

  async function deleteBot(bot: User) {
    if (!window.confirm(tr('Delete bot {handle}? Its tokens will be revoked.', { handle: bot.handle }))) return;
    try {
      await api.deleteServerBot(bot.user_id);
      setBots((prev) => (prev ?? []).filter((b) => b.user_id !== bot.user_id));
      if (created?.bot.user_id === bot.user_id) setCreated(null);
      showToast(tr('Bot deleted'));
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to delete bot'));
    }
  }

  return (
    <>
      <div className="admin-page-head">
        <h1>{tr('Bots')}</h1>
        <p className="admin-page-desc">
          {tr('Bot accounts authenticate with a long-lived Bearer token and can use the Client API and Gateway like a user.')}
        </p>
      </div>

      <form className="admin-card admin-invite-form" onSubmit={createBot}>
        <div className="admin-card-title">{tr('Create bot')}</div>
        <div className="invite-create-row server-invite-create admin-bot-create">
          <label>
            {tr('Handle')}
            <input
              value={handle}
              onChange={(e) => setHandle(e.target.value)}
              placeholder={tr('e.g. helper')}
              maxLength={32}
              autoComplete="off"
            />
          </label>
          <label>
            {tr('Display name')}
            <input
              value={displayName}
              onChange={(e) => setDisplayName(e.target.value)}
              placeholder={tr('Helper Bot')}
              maxLength={64}
              autoComplete="off"
            />
          </label>
          <button className="primary" type="submit" disabled={busy || !handle.trim()}>
            {busy ? tr('Creating…') : tr('Create bot')}
          </button>
        </div>
      </form>

      {created && (
        <div className="admin-card admin-bot-token">
          <div className="admin-card-title">{tr('Bot token')}</div>
          <p className="field-hint">{tr('Copy this token now. It will not be shown again.')}</p>
          <div className="admin-bot-token-row">
            <code>{created.access_token}</code>
            <button type="button" className="secondary small" onClick={copyToken}>
              {copied ? tr('Copied!') : tr('Copy token')}
            </button>
          </div>
          <div className="field-hint">
            {tr('Bot handle')}: @{created.bot.handle} · {tr('Device')}: {created.device_id} · {tr('Expires {time}', { time: formatDate(created.expires_at) })}
          </div>
        </div>
      )}

      <div className="admin-result-bar">
        <span>{tr('Server bots')}</span>
      </div>

      {bots === null && <p className="field-hint">{tr('Loading…')}</p>}
      {bots !== null && bots.length === 0 && <div className="admin-empty">{tr('No bots yet.')}</div>}
      {bots !== null && bots.length > 0 && (
        <div className="admin-table-wrap">
          <table className="admin-table">
            <thead>
              <tr>
                <th>{tr('Bot')}</th>
                <th>{tr('Handle')}</th>
                <th>{tr('Created')}</th>
                <th aria-label={tr('Actions')} />
              </tr>
            </thead>
            <tbody>
              {bots.map((bot) => (
                <tr key={bot.user_id}>
                  <td>
                    <div className="admin-user-cell">
                      <AdminAvatar api={api} user={bot} size={32} />
                      <div>
                        <div className="admin-user-name">{bot.display_name}</div>
                      </div>
                    </div>
                  </td>
                  <td className="admin-mono">@{bot.handle}</td>
                  <td>{formatDate(bot.created_at)}</td>
                  <td>
                    <div className="inline-actions">
                      <button type="button" className="danger small" onClick={() => deleteBot(bot)}>
                        {tr('Delete bot')}
                      </button>
                    </div>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </>
  );
}

// ---------------- Federation ----------------


function AdminFederation({ api, showToast }: { api: Api; showToast: (msg: string) => void }) {
  const { t: tr } = useI18n();
  const [blocks, setBlocks] = useState<FederationBlock[] | null>(null);
  const [server, setServer] = useState('');
  const [reason, setReason] = useState('');
  const [busy, setBusy] = useState(false);

  const load = useCallback(async () => {
    try {
      const res = await api.listFederationBlocks();
      setBlocks(res.blocks);
    } catch (err) {
      setBlocks([]);
      showToast(err instanceof ApiError ? err.message : tr('Failed to load blocked servers'));
    }
  }, [api, showToast, tr]);

  useEffect(() => {
    load();
  }, [load]);

  async function blockServer(e: React.FormEvent) {
    e.preventDefault();
    const name = server.trim();
    if (!name || busy) return;
    setBusy(true);
    try {
      const res = await api.blockFederationServer(name, reason.trim());
      setBlocks((prev) => [res.block, ...(prev ?? []).filter((b) => b.server !== res.block.server)]);
      setServer('');
      setReason('');
      showToast(tr('Server blocked'));
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to block server'));
    } finally {
      setBusy(false);
    }
  }

  async function unblock(name: string) {
    if (!window.confirm(tr('Unblock {server}?', { server: name }))) return;
    setBusy(true);
    try {
      await api.unblockFederationServer(name);
      setBlocks((prev) => (prev ?? []).filter((b) => b.server !== name));
      showToast(tr('Server unblocked'));
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to unblock server'));
    } finally {
      setBusy(false);
    }
  }

  return (
    <>
      <div className="admin-page-head">
        <h1>{tr('Federation')}</h1>
        <p className="admin-page-desc">
          {tr('Blocked servers are rejected from federating with this server (join, events, E2EE relay, media, voice).')}
        </p>
      </div>

      <form className="admin-filter-card admin-block-form" onSubmit={blockServer}>
        <input
          className="admin-search-input"
          value={server}
          onChange={(e) => setServer(e.target.value)}
          placeholder={tr('Server name — e.g. server-b.example')}
          aria-label={tr('Server name')}
        />
        <input
          className="admin-search-input"
          value={reason}
          onChange={(e) => setReason(e.target.value)}
          placeholder={tr('Reason (optional)')}
          aria-label={tr('Reason (optional)')}
          maxLength={200}
        />
        <button className="primary" type="submit" disabled={busy || !server.trim()}>
          {busy ? tr('Saving…') : tr('Block server')}
        </button>
      </form>

      <div className="admin-result-bar">
        <span>
          {blocks === null
            ? tr('Loading…')
            : tr('{count} blocked servers', { count: blocks.length })}
        </span>
      </div>

      {blocks !== null && blocks.length === 0 && (
        <div className="admin-empty">{tr('No blocked servers.')}</div>
      )}

      {blocks !== null && blocks.length > 0 && (
        <div className="admin-table-wrap">
          <table className="admin-table">
            <thead>
              <tr>
                <th>{tr('Server')}</th>
                <th>{tr('Reason')}</th>
                <th>{tr('Blocked at')}</th>
                <th aria-label={tr('Actions')} />
              </tr>
            </thead>
            <tbody>
              {blocks.map((b) => (
                <tr key={b.server}>
                  <td className="admin-mono">{b.server}</td>
                  <td className="admin-cell-dim">{b.reason || '—'}</td>
                  <td className="admin-cell-dim">{formatDate(b.created_at)}</td>
                  <td className="admin-row-actions">
                    <button type="button" className="secondary small" disabled={busy} onClick={() => unblock(b.server)}>
                      {tr('Unblock')}
                    </button>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </>
  );
}

// ---------------- Settings ----------------

function AdminSettings({
  api,
  initial,
  onSaved,
  showToast,
}: {
  api: Api;
  initial: ServerSetupState;
  onSaved: (next: ServerSetupState) => void;
  showToast: (msg: string) => void;
}) {
  const { t: tr } = useI18n();
  const [displayName, setDisplayName] = useState(initial.display_name);
  const [description, setDescription] = useState(initial.description);
  const [mode, setMode] = useState(initial.registration_mode);
  const [directoryEnabled, setDirectoryEnabled] = useState(initial.directory_enabled);
  const [powEnabled, setPowEnabled] = useState(initial.pow_enabled ?? false);
  const [emailVerificationRequired, setEmailVerificationRequired] = useState(
    initial.email_verification_required ?? false,
  );
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  async function submit(e: React.FormEvent) {
    e.preventDefault();
    if (!displayName.trim()) {
      setError(tr('Server name is required'));
      return;
    }
    setBusy(true);
    setError(null);
    const input: ServerSettingsInput = {
      display_name: displayName.trim(),
      description,
      registration_mode: mode,
      directory_enabled: directoryEnabled,
      pow_enabled: powEnabled,
      email_verification_required: emailVerificationRequired,
    };
    try {
      const res = initial.setup_required
        ? await api.completeServerSetup(input)
        : await api.updateServerSettings(input);
      onSaved(res);
      showToast(tr('Server settings saved'));
    } catch (err) {
      setError(err instanceof ApiError ? err.message : tr('Failed to save server settings'));
    } finally {
      setBusy(false);
    }
  }

  return (
    <>
      <div className="admin-page-head">
        <h1>{tr('Server settings')}</h1>
        <p className="admin-page-desc">{tr('Configure how this server appears and who can register.')}</p>
      </div>

      <form className="admin-card admin-settings-form" onSubmit={submit}>
        <ServerIdentityNote serverName={initial.server_name} />
        <ServerSettingsFields
          displayName={displayName}
          setDisplayName={setDisplayName}
          description={description}
          setDescription={setDescription}
          mode={mode}
          setMode={setMode}
          directoryEnabled={directoryEnabled}
          setDirectoryEnabled={setDirectoryEnabled}
          powEnabled={powEnabled}
          setPowEnabled={setPowEnabled}
          emailVerificationRequired={emailVerificationRequired}
          setEmailVerificationRequired={setEmailVerificationRequired}
          emailVerificationAvailable={initial.email_verification_available ?? false}
        />
        {error && <div className="auth-error">{error}</div>}
        <div className="admin-form-actions">
          <button className="primary" type="submit" disabled={busy || !displayName.trim()}>
            {busy ? tr('Saving…') : tr('Save')}
          </button>
        </div>
      </form>
    </>
  );
}
