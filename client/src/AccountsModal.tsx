import { useI18n } from './i18n';
import type { StoredSession } from './types';

function accountInitials(name: string): string {
  const parts = name.trim().split(/\s+/).filter(Boolean);
  if (parts.length === 0) return '?';
  if (parts.length === 1) return parts[0].slice(0, 2).toUpperCase();
  return (parts[0][0] + parts[1][0]).toUpperCase();
}

function serverHost(url: string): string {
  try {
    return new URL(url).host;
  } catch {
    return url;
  }
}

export default function AccountsModal({
  accounts,
  current,
  onSwitch,
  onAdd,
  onRemove,
  onClose,
}: {
  accounts: StoredSession[];
  current: StoredSession;
  onSwitch: (session: StoredSession) => void;
  onAdd: () => void;
  onRemove: (session: StoredSession) => void;
  onClose: () => void;
}) {
  const { t: tr } = useI18n();
  const currentId = `${current.serverUrl}|${current.user.user_id}`;

  return (
    <div className="modal-backdrop" onClick={onClose}>
      <div className="modal settings-modal accounts-modal" role="dialog" aria-modal="true" onClick={(e) => e.stopPropagation()}>
        <h2>{tr('Accounts')}</h2>
        <p className="modal-sub">{tr('Switch between accounts on this server or other Linoa servers.')}</p>
        <div className="accounts-list">
          {accounts.map((acc) => {
            const id = `${acc.serverUrl}|${acc.user.user_id}`;
            const isCurrent = id === currentId;
            return (
              <div className={`account-row ${isCurrent ? 'current' : ''}`} key={id}>
                <div className="avatar">{accountInitials(acc.user.display_name || acc.user.handle)}</div>
                <div className="account-meta">
                  <div className="account-name">
                    {acc.user.display_name || acc.user.handle}
                    {isCurrent && <span className="badge">{tr('current')}</span>}
                  </div>
                  <div className="account-handle">{acc.user.handle}</div>
                  <div className="account-server">{serverHost(acc.serverUrl)}</div>
                </div>
                <div className="account-actions">
                  {!isCurrent && (
                    <button
                      type="button"
                      className="primary small"
                      onClick={() => {
                        onSwitch(acc);
                        onClose();
                      }}
                    >
                      {tr('Switch')}
                    </button>
                  )}
                  {!isCurrent && (
                    <button
                      type="button"
                      className="danger small"
                      onClick={() => {
                        if (window.confirm(tr('Remove saved account {handle}?', { handle: acc.user.handle }))) {
                          onRemove(acc);
                        }
                      }}
                    >
                      {tr('Remove')}
                    </button>
                  )}
                </div>
              </div>
            );
          })}
        </div>
        <div className="inline-actions">
          <button type="button" className="secondary small" onClick={onAdd}>
            {tr('Add account')}
          </button>
        </div>
        <div className="modal-actions">
          <button type="button" className="secondary" onClick={onClose}>
            {tr('Close')}
          </button>
        </div>
      </div>
    </div>
  );
}
