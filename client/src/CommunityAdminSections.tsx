import { useCallback, useEffect, useState } from 'react';
import { Api, ApiError } from './api';
import { useI18n } from './i18n';
import type { Community, Member, Role, User } from './types';

const ROLE_PERMISSION_OPTIONS: { id: string; label: string }[] = [
  { id: 'manage_community', label: 'Manage community' },
  { id: 'manage_channels', label: 'Manage channels' },
  { id: 'manage_roles', label: 'Manage roles' },
  { id: 'moderate_members', label: 'Moderate members' },
  { id: 'manage_join_requests', label: 'Manage join requests' },
  { id: 'manage_messages', label: 'Manage messages' },
  { id: 'create_invites', label: 'Create invites' },
  { id: 'send_messages', label: 'Send messages' },
  { id: 'attach_files', label: 'Attach files' },
  { id: 'add_reactions', label: 'Add reactions' },
  { id: 'mention_everyone', label: 'Mention everyone' },
];

function RolePermissionChecks({ value, onChange }: { value: string[]; onChange: (next: string[]) => void }) {
  const { t: tr } = useI18n();
  function toggle(id: string) {
    onChange(value.includes(id) ? value.filter((v) => v !== id) : [...value, id]);
  }
  return (
    <div className="role-perm-grid">
      {ROLE_PERMISSION_OPTIONS.map((perm) => (
        <label className="checkbox-row" key={perm.id}>
          <input type="checkbox" checked={value.includes(perm.id)} onChange={() => toggle(perm.id)} />
          <span>{tr(perm.label)}</span>
        </label>
      ))}
    </div>
  );
}

function permLabel(tr: (key: string) => string, id: string): string {
  return tr(ROLE_PERMISSION_OPTIONS.find((o) => o.id === id)?.label ?? id);
}

// ---------------- Roles ----------------

export function RolesSection({
  api,
  community,
  me,
  showToast,
}: {
  api: Api;
  community: Community;
  me: User;
  showToast: (msg: string) => void;
}) {
  const { t: tr } = useI18n();
  const isOwner = community.owner === me.handle;
  const [roles, setRoles] = useState<Role[]>(community.roles);
  const [rolesBusy, setRolesBusy] = useState(false);
  const [newRoleName, setNewRoleName] = useState('');
  const [newRoleColor, setNewRoleColor] = useState('#8bf3e6');
  const [newRolePosition, setNewRolePosition] = useState('');
  const [newRoleMentionable, setNewRoleMentionable] = useState(true);
  const [newRolePerms, setNewRolePerms] = useState<string[]>(['send_messages']);
  const [editingRoleId, setEditingRoleId] = useState<string | null>(null);
  const [editRoleName, setEditRoleName] = useState('');
  const [editRoleColor, setEditRoleColor] = useState('#8bf3e6');
  const [editRolePosition, setEditRolePosition] = useState('0');
  const [editRoleMentionable, setEditRoleMentionable] = useState(true);
  const [editRolePerms, setEditRolePerms] = useState<string[]>([]);

  const loadRoles = useCallback(async () => {
    try {
      const res = await api.listRoles(community.community_id);
      setRoles(res.roles);
    } catch {
      // keep current list
    }
  }, [api, community.community_id]);

  useEffect(() => {
    loadRoles();
  }, [loadRoles]);

  async function createRole() {
    if (!newRoleName.trim() || rolesBusy) return;
    let position: number | undefined;
    if (newRolePosition.trim() !== '') {
      const n = Number(newRolePosition);
      if (!Number.isInteger(n) || n < 0) {
        showToast(tr('Role position must be a non-negative integer'));
        return;
      }
      position = n;
    }
    setRolesBusy(true);
    try {
      const res = await api.createRole(community.community_id, {
        name: newRoleName.trim(),
        color: newRoleColor,
        mentionable: newRoleMentionable,
        permissions: newRolePerms,
        ...(position !== undefined ? { position } : {}),
      });
      setRoles((prev) => [...prev, res.role]);
      setNewRoleName('');
      setNewRolePosition('');
      setNewRolePerms(['send_messages']);
      showToast(tr('Role created'));
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to create role'));
    } finally {
      setRolesBusy(false);
    }
  }

  function startEditRole(role: Role) {
    setEditingRoleId(role.role_id);
    setEditRoleName(role.name);
    setEditRoleColor(role.color ?? '#8bf3e6');
    setEditRolePosition(String(role.position));
    setEditRoleMentionable(role.mentionable);
    setEditRolePerms([...role.permissions]);
  }

  async function saveEditRole(roleId: string) {
    if (!editRoleName.trim() || rolesBusy) return;
    const n = Number(editRolePosition);
    if (!Number.isInteger(n) || n < 0) {
      showToast(tr('Role position must be a non-negative integer'));
      return;
    }
    setRolesBusy(true);
    try {
      const res = await api.updateRole(community.community_id, roleId, {
        name: editRoleName.trim(),
        color: editRoleColor,
        position: n,
        mentionable: editRoleMentionable,
        permissions: editRolePerms,
      });
      setRoles((prev) => prev.map((r) => (r.role_id === roleId ? res.role : r)));
      setEditingRoleId(null);
      showToast(tr('Role updated'));
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to update role'));
    } finally {
      setRolesBusy(false);
    }
  }

  async function deleteRole(role: Role) {
    if (!window.confirm(tr('Delete role {name}?', { name: role.name }))) return;
    setRolesBusy(true);
    try {
      await api.deleteRole(community.community_id, role.role_id);
      setRoles((prev) => prev.filter((r) => r.role_id !== role.role_id));
      showToast(tr('Role deleted'));
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to delete role'));
    } finally {
      setRolesBusy(false);
    }
  }

  return (
    <section className="settings-section">
      <h3>{tr('Roles')}</h3>
      <p className="field-hint">
        {tr('Roles bundle permissions. Higher positions rank above lower ones; @everyone applies to all members.')}
      </p>
      <div className="role-list">
        {[...roles]
          .sort((a, b) => b.position - a.position)
          .map((role) => {
            const isEveryone = role.role_id === community.everyone_role_id;
            const editing = editingRoleId === role.role_id;
            return (
              <div className="role-card" key={role.role_id}>
                {editing ? (
                  <div className="role-editor">
                    <div className="role-editor-row">
                      <input
                        value={editRoleName}
                        onChange={(e) => setEditRoleName(e.target.value)}
                        placeholder={tr('Role name')}
                        maxLength={64}
                      />
                      <input
                        type="color"
                        value={editRoleColor}
                        onChange={(e) => setEditRoleColor(e.target.value)}
                        title={tr('Role color')}
                      />
                      <input
                        type="number"
                        min={0}
                        value={editRolePosition}
                        onChange={(e) => setEditRolePosition(e.target.value)}
                        disabled={isEveryone}
                        title={tr('Position')}
                      />
                    </div>
                    <label className="checkbox-row">
                      <input
                        type="checkbox"
                        checked={editRoleMentionable}
                        onChange={(e) => setEditRoleMentionable(e.target.checked)}
                      />
                      <span>{tr('Mentionable')}</span>
                    </label>
                    <RolePermissionChecks value={editRolePerms} onChange={setEditRolePerms} />
                    <div className="inline-actions">
                      <button
                        type="button"
                        className="primary small"
                        disabled={rolesBusy || !editRoleName.trim()}
                        onClick={() => saveEditRole(role.role_id)}
                      >
                        {tr('Save role')}
                      </button>
                      <button type="button" className="secondary small" onClick={() => setEditingRoleId(null)}>
                        {tr('Cancel')}
                      </button>
                    </div>
                  </div>
                ) : (
                  <div className="role-card-row">
                    <span className="role-swatch" style={{ background: role.color || 'var(--text-faint)' }} />
                    <div className="role-card-meta">
                      <div className="role-card-name">
                        {role.name}
                        {isEveryone && <span className="badge">{tr('default')}</span>}
                      </div>
                      <div className="role-card-perms">
                        {role.permissions.length === 0
                          ? tr('No permissions')
                          : role.permissions.map((p) => permLabel(tr, p)).join(' · ')}
                      </div>
                    </div>
                    <span className="role-pos">{tr('Position {pos}', { pos: role.position })}</span>
                    {(!isEveryone || isOwner) && (
                      <button type="button" className="secondary small" onClick={() => startEditRole(role)}>
                        {tr('Edit')}
                      </button>
                    )}
                    {!isEveryone && (
                      <button type="button" className="danger small" disabled={rolesBusy} onClick={() => deleteRole(role)}>
                        {tr('Delete')}
                      </button>
                    )}
                  </div>
                )}
              </div>
            );
          })}
      </div>
      <div className="role-editor role-create">
        <div className="role-editor-row">
          <input value={newRoleName} onChange={(e) => setNewRoleName(e.target.value)} placeholder={tr('New role name')} maxLength={64} />
          <input type="color" value={newRoleColor} onChange={(e) => setNewRoleColor(e.target.value)} title={tr('Role color')} />
          <input
            type="number"
            min={0}
            value={newRolePosition}
            onChange={(e) => setNewRolePosition(e.target.value)}
            placeholder={tr('Position')}
            title={tr('Position')}
          />
        </div>
        <label className="checkbox-row">
          <input type="checkbox" checked={newRoleMentionable} onChange={(e) => setNewRoleMentionable(e.target.checked)} />
          <span>{tr('Mentionable')}</span>
        </label>
        <RolePermissionChecks value={newRolePerms} onChange={setNewRolePerms} />
        <div className="inline-actions">
          <button type="button" className="primary small" disabled={rolesBusy || !newRoleName.trim()} onClick={createRole}>
            {rolesBusy ? tr('Creating…') : tr('Create role')}
          </button>
        </div>
      </div>
    </section>
  );
}

// ---------------- Members ----------------

export function MembersSection({
  api,
  community,
  me,
  showToast,
  canManageRoles,
  canModerate,
}: {
  api: Api;
  community: Community;
  me: User;
  showToast: (msg: string) => void;
  canManageRoles: boolean;
  canModerate: boolean;
}) {
  const { t: tr } = useI18n();
  const [members, setMembers] = useState<Member[] | null>(null);
  const [roleDrafts, setRoleDrafts] = useState<Record<string, string[]>>({});
  const [timeoutChoice, setTimeoutChoice] = useState<Record<string, string>>({});
  const [busyHandle, setBusyHandle] = useState<string | null>(null);
  const [bans, setBans] = useState<{ user: string; reason: string | null; created_at: string }[] | null>(null);
  const assignableRoles = community.roles.filter((r) => r.role_id !== community.everyone_role_id);

  const loadMembers = useCallback(async () => {
    try {
      const res = await api.listMembers(community.community_id);
      setMembers(res.members);
    } catch {
      setMembers(null);
    }
  }, [api, community.community_id]);

  const loadBans = useCallback(async () => {
    try {
      const res = await api.listBans(community.community_id);
      setBans(res.bans);
    } catch {
      setBans([]);
    }
  }, [api, community.community_id]);

  useEffect(() => {
    loadMembers();
    if (canModerate) loadBans();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [loadMembers, loadBans]);

  function draftFor(member: Member): string[] {
    if (roleDrafts[member.user.handle]) return roleDrafts[member.user.handle];
    return (member.roles ?? []).filter((id) => id !== community.everyone_role_id);
  }

  function toggleMemberRole(member: Member, roleId: string) {
    const handle = member.user.handle;
    const cur = draftFor(member);
    const next = cur.includes(roleId) ? cur.filter((id) => id !== roleId) : [...cur, roleId];
    setRoleDrafts((prev) => ({ ...prev, [handle]: next }));
  }

  async function saveMemberRoles(member: Member) {
    const handle = member.user.handle;
    setBusyHandle(handle);
    try {
      await api.updateMemberRoles(community.community_id, handle, draftFor(member));
      setRoleDrafts((prev) => {
        const next = { ...prev };
        delete next[handle];
        return next;
      });
      await loadMembers();
      showToast(tr('Member roles updated'));
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to update member roles'));
    } finally {
      setBusyHandle(null);
    }
  }

  async function timeoutMemberAction(member: Member, minutes: number | null) {
    const handle = member.user.handle;
    setBusyHandle(handle);
    try {
      const until = minutes && minutes > 0 ? new Date(Date.now() + minutes * 60000).toISOString() : null;
      await api.timeoutMember(community.community_id, handle, until);
      await loadMembers();
      showToast(minutes ? tr('Member timed out') : tr('Timeout cleared'));
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to update timeout'));
    } finally {
      setBusyHandle(null);
    }
  }

  async function kickMemberAction(member: Member) {
    const handle = member.user.handle;
    if (!window.confirm(tr('Kick {name} from this community?', { name: member.user.profile?.display_name || handle }))) return;
    setBusyHandle(handle);
    try {
      await api.kickMember(community.community_id, handle);
      await loadMembers();
      showToast(tr('Member kicked'));
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to kick member'));
    } finally {
      setBusyHandle(null);
    }
  }

  async function unbanAction(handle: string) {
    setBusyHandle(handle);
    try {
      await api.unbanMember(community.community_id, handle);
      await loadBans();
      showToast(tr('Member unbanned'));
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to unban member'));
    } finally {
      setBusyHandle(null);
    }
  }

  async function banMemberAction(member: Member) {
    const handle = member.user.handle;
    if (!window.confirm(tr('Ban {name} from this community?', { name: member.user.profile?.display_name || handle }))) return;
    setBusyHandle(handle);
    try {
      await api.banMember(community.community_id, handle);
      await loadMembers();
      await loadBans();
      showToast(tr('Member banned'));
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to ban member'));
    } finally {
      setBusyHandle(null);
    }
  }

  return (
    <section className="settings-section">
      <h3>{tr('Members')}</h3>
      <p className="field-hint">{tr('Assign roles and moderate members. Hierarchy rules apply.')}</p>
      {members === null && <p className="field-hint">{tr('Loading…')}</p>}
      <div className="member-manage-list">
        {(members ?? []).map((m) => {
          const handle = m.user.handle;
          const isOwnerTarget = handle === community.owner;
          const isSelf = handle === me.handle;
          const timedOut = m.timed_out_until && new Date(m.timed_out_until).getTime() > Date.now();
          const draft = draftFor(m);
          const busy = busyHandle === handle;
          return (
            <div className="member-manage-row" key={handle}>
              <div className="member-manage-head">
                <div className="avatar tiny">{initials(m.user.profile?.display_name || handle)}</div>
                <div className="member-manage-meta">
                  <div className="member-manage-name">
                    {m.user.profile?.display_name || handle}
                    {isOwnerTarget && <span className="badge">{tr('owner')}</span>}
                    {timedOut && <span className="badge warn">{tr('timed out')}</span>}
                  </div>
                  <div className="member-manage-handle">{handle}</div>
                </div>
              </div>
              {canManageRoles && !isOwnerTarget && (
                <details className="member-manage-details">
                  <summary>{tr('Roles')}</summary>
                  <div className="role-checks">
                    {assignableRoles.length === 0 && <p className="field-hint">{tr('No assignable roles yet.')}</p>}
                    {assignableRoles.map((r) => (
                      <label className="checkbox-row" key={r.role_id}>
                        <input type="checkbox" checked={draft.includes(r.role_id)} onChange={() => toggleMemberRole(m, r.role_id)} />
                        <span>{r.name}</span>
                      </label>
                    ))}
                  </div>
                  <button type="button" className="primary small" disabled={busy} onClick={() => saveMemberRoles(m)}>
                    {tr('Save roles')}
                  </button>
                </details>
              )}
              {canModerate && !isOwnerTarget && !isSelf && (
                <details className="member-manage-details">
                  <summary>{tr('Moderation')}</summary>
                  <div className="inline-actions">
                    <select
                      value={timeoutChoice[handle] ?? '60'}
                      onChange={(e) => setTimeoutChoice((prev) => ({ ...prev, [handle]: e.target.value }))}
                      aria-label={tr('Timeout duration')}
                    >
                      <option value="10">{tr('10 minutes')}</option>
                      <option value="60">{tr('1 hour')}</option>
                      <option value="1440">{tr('1 day')}</option>
                      <option value="10080">{tr('7 days')}</option>
                    </select>
                    <button
                      type="button"
                      className="secondary small"
                      disabled={busy}
                      onClick={() => timeoutMemberAction(m, Number(timeoutChoice[handle] ?? '60'))}
                    >
                      {tr('Timeout')}
                    </button>
                    {timedOut && (
                      <button type="button" className="secondary small" disabled={busy} onClick={() => timeoutMemberAction(m, null)}>
                        {tr('Clear timeout')}
                      </button>
                    )}
                    <button type="button" className="secondary small" disabled={busy} onClick={() => kickMemberAction(m)}>
                      {tr('Kick')}
                    </button>
                    <button type="button" className="danger small" disabled={busy} onClick={() => banMemberAction(m)}>
                      {tr('Ban')}
                    </button>
                  </div>
                </details>
              )}
            </div>
          );
        })}
      </div>
      {canModerate && bans && (
        <div className="ban-list-wrap">
          <h4>{tr('Banned users ({count})', { count: bans.length })}</h4>
          {bans.length === 0 && <p className="field-hint">{tr('No banned users.')}</p>}
          <div className="ban-list">
            {bans.map((ban) => (
              <div className="ban-row" key={ban.user}>
                <div className="ban-meta">
                  <div className="ban-user">{ban.user}</div>
                  <div className="ban-reason">
                    {ban.reason ? ban.reason : tr('No reason')} · {new Date(ban.created_at).toLocaleString()}
                  </div>
                </div>
                <button type="button" className="secondary small" disabled={busyHandle === ban.user} onClick={() => unbanAction(ban.user)}>
                  {tr('Unban')}
                </button>
              </div>
            ))}
          </div>
        </div>
      )}
    </section>
  );
}

function initials(name: string): string {
  const parts = name.trim().split(/\s+/).filter(Boolean);
  if (parts.length === 0) return '?';
  if (parts.length === 1) return parts[0].slice(0, 2).toUpperCase();
  return (parts[0][0] + parts[1][0]).toUpperCase();
}
