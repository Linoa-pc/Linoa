import { useEffect, useState } from 'react';
import { ApiError, type Api } from './api';
import type { Community, Member, User } from './types';
import { useI18n } from './i18n';
import { UserAvatar } from './UserAvatar';

export default function ProfileModal({
  api,
  handle,
  community,
  members,
  me,
  onClose,
  onMessage,
}: {
  api: Api;
  handle: string;
  community: Community | null;
  members: Member[];
  me: User;
  onClose: () => void;
  onMessage?: (handle: string) => void;
}) {
  const { t: tr } = useI18n();
  const [profile, setProfile] = useState<User | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    let cancelled = false;
    setLoading(true);
    setError(null);
    setProfile(null);
    api
      .getUser(handle)
      .then((u) => {
        if (cancelled) return;
        setProfile(u);
        setLoading(false);
      })
      .catch((err) => {
        if (cancelled) return;
        setError(err instanceof ApiError ? err.message : tr('Failed to load profile'));
        setLoading(false);
      });
    return () => {
      cancelled = true;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [api, handle]);

  const member = members.find((m) => m.user.handle === handle) ?? null;
  const displayName =
    profile?.display_name || member?.user.profile.display_name || handle.split('@')[0];
  const avatar = profile ? profile.avatar : member?.user.profile.avatar ?? null;
  const homeServer = profile?.home_server || handle.split('@')[1] || '';
  const isSelf = me.handle === handle;
  const roles =
    community && member
      ? community.roles.filter(
          (r) => r.role_id !== community.everyone_role_id && member.roles.includes(r.role_id),
        )
      : [];
  const bio = profile?.bio?.trim() ?? '';

  return (
    <div className="modal-backdrop" onClick={onClose}>
      <div className="modal profile-modal" role="dialog" aria-modal="true" onClick={(e) => e.stopPropagation()}>
        <div className="profile-head">
          <UserAvatar
            api={api}
            handle={handle}
            displayName={displayName}
            avatar={avatar}
            className="profile-avatar"
          />
          <div className="profile-identity">
            <div className="profile-name-row">
              <h2>{displayName}</h2>
              {isSelf && <span className="badge">{tr('You')}</span>}
              {(profile?.is_bot || member?.user.profile.is_bot) && <span className="badge bot-badge">{tr('BOT')}</span>}
              {community?.owner === handle && <span className="badge">{tr('owner')}</span>}
            </div>
            <div className="profile-handle">@{handle}</div>
            {homeServer && (
              <div className="profile-server">
                <span className="profile-server-label">{tr('Home server')}</span> {homeServer}
              </div>
            )}
          </div>
          <button type="button" className="secondary small profile-close" onClick={onClose}>
            {tr('Close')}
          </button>
        </div>

        {loading && <p className="field-hint">{tr('Loading…')}</p>}
        {error && <p className="profile-error">{error}</p>}
        {!loading && !error && (
          <>
            <section className="profile-section">
              <h3>{tr('About')}</h3>
              {bio ? <p className="profile-bio">{bio}</p> : <p className="field-hint">{tr('No bio yet.')}</p>}
            </section>
            {roles.length > 0 && (
              <section className="profile-section">
                <h3>{tr('Roles')}</h3>
                <div className="profile-roles">
                  {roles.map((role) => (
                    <span
                      key={role.role_id}
                      className="profile-role-chip"
                      style={role.color ? { borderColor: role.color, color: role.color } : undefined}
                    >
                      {role.name}
                    </span>
                  ))}
                </div>
              </section>
            )}
            {member?.joined_at && (
              <div className="profile-meta">
                {tr('Member since')} {new Date(member.joined_at).toLocaleDateString()}
              </div>
            )}
          </>
        )}

        {!isSelf && onMessage && (
          <div className="modal-actions">
            <button type="button" className="secondary" onClick={onClose}>
              {tr('Close')}
            </button>
            <button
              type="button"
              className="primary"
              disabled={loading}
              onClick={() => {
                onMessage(handle);
                onClose();
              }}
            >
              {tr('Send message')}
            </button>
          </div>
        )}
      </div>
    </div>
  );
}
