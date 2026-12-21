import { useI18n } from './i18n';

export function ServerSettingsFields({
  displayName,
  setDisplayName,
  description,
  setDescription,
  mode,
  setMode,
  directoryEnabled,
  setDirectoryEnabled,
  powEnabled,
  setPowEnabled,
  emailVerificationRequired,
  setEmailVerificationRequired,
  emailVerificationAvailable = false,
  autoFocus,
}: {
  displayName: string;
  setDisplayName: (v: string) => void;
  description: string;
  setDescription: (v: string) => void;
  mode: string;
  setMode: (v: string) => void;
  directoryEnabled: boolean;
  setDirectoryEnabled: (v: boolean) => void;
  powEnabled: boolean;
  setPowEnabled: (v: boolean) => void;
  emailVerificationRequired: boolean;
  setEmailVerificationRequired: (v: boolean) => void;
  emailVerificationAvailable?: boolean;
  autoFocus?: boolean;
}) {
  const { t: tr } = useI18n();
  return (
    <>
      <label>
        {tr('Server name')}
        <input
          value={displayName}
          onChange={(e) => setDisplayName(e.target.value)}
          placeholder={tr('My Linoa Server')}
          maxLength={80}
          autoFocus={autoFocus}
        />
      </label>
      <label>
        {tr('Description')}
        <input
          value={description}
          onChange={(e) => setDescription(e.target.value)}
          placeholder={tr('A small self-hosted community')}
          maxLength={500}
        />
      </label>
      <label>
        {tr('Registration policy')}
        <select value={mode} onChange={(e) => setMode(e.target.value)}>
          <option value="open">{tr('Open — anyone can create an account')}</option>
          <option value="invite">{tr('Invite only')}</option>
          <option value="closed">{tr('Closed — no new registrations')}</option>
        </select>
      </label>
      <p className="field-hint">
        {mode === 'open'
          ? tr('Anyone who can reach this server can register.')
          : mode === 'invite'
            ? tr('New registrations require an invite code created by a server admin.')
            : tr('No new accounts can be created on this server.')}
      </p>
      <label className="checkbox-row">
        <input
          type="checkbox"
          checked={directoryEnabled}
          onChange={(e) => setDirectoryEnabled(e.target.checked)}
        />
        <span>{tr("List public communities in this server's public directory")}</span>
      </label>
      <label className="checkbox-row">
        <input
          type="checkbox"
          checked={powEnabled}
          onChange={(e) => setPowEnabled(e.target.checked)}
        />
        <span>{tr('Require proof-of-work during registration')}</span>
      </label>
      <p className="field-hint">
        {tr('Clients solve a small SHA-256 puzzle before registering, slowing automated account creation without requiring an external CAPTCHA service.')}
      </p>
      <label className="checkbox-row">
        <input
          type="checkbox"
          checked={emailVerificationRequired}
          disabled={!emailVerificationAvailable}
          onChange={(e) => setEmailVerificationRequired(e.target.checked)}
        />
        <span>{tr('Require email verification during registration')}</span>
      </label>
      <p className="field-hint">
        {emailVerificationAvailable
          ? tr('New accounts must enter a 6-digit code sent to their email address before they can log in.')
          : tr('Configure SMTP with LINOA_SMTP_ADDR and LINOA_SMTP_FROM to enable email verification.')}
      </p>
    </>
  );
}

export function ServerIdentityNote({ serverName, compact }: { serverName: string; compact?: boolean }) {
  const { t: tr } = useI18n();
  return (
    <div className="server-identity-note">
      <div className="server-identity-head">
        <span className="server-identity-label">{tr('Server identity')}</span>
        <span className="server-identity-badge">{tr('permanent')}</span>
      </div>
      <div className="server-identity-value">{serverName}</div>
      <p>
        {compact
          ? tr('This address was pinned on first boot and cannot be changed.')
          : tr('This address is pinned on first boot and cannot be changed later. User handles, signatures, and federation depend on it.')}
      </p>
    </div>
  );
}
