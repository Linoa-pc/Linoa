export type UiIconName =
  | 'voice'
  | 'video'
  | 'paperclip'
  | 'lock'
  | 'search'
  | 'mail'
  | 'refresh'
  | 'settings'
  | 'plus'
  | 'wave'
  | 'trash'
  | 'users'
  | 'arrow-left'
  | 'shield'
  | 'copy'
  | 'edit'
  | 'monitor'
  | 'pin'
  | 'bookmark'
  | 'sticker'
  | 'forward'
  | 'webhook'
  | 'maximize'
  | 'minimize'
  | 'clock';

export function UiIcon({ name, size = 16 }: { name: UiIconName; size?: number }) {
  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.7"
      strokeLinecap="round"
      strokeLinejoin="round"
      className="ui-icon"
      aria-hidden="true"
    >
      {name === 'voice' && (
        <>
          <polygon points="11 5 6 9 2 9 2 15 6 15 11 19 11 5" />
          <path d="M15.5 8.5a5 5 0 0 1 0 7" />
          <path d="M18.5 5.5a9 9 0 0 1 0 13" />
        </>
      )}
      {name === 'video' && (
        <>
          <rect x="2" y="5" width="14" height="14" rx="2.5" />
          <path d="M16 10.5 22 7v10l-6-3.5Z" />
        </>
      )}
      {name === 'paperclip' && (
        <path d="M21.44 11.05 12.25 20.24a6 6 0 0 1-8.49-8.49l9.19-9.19a4 4 0 0 1 5.66 5.66l-9.2 9.19a2 2 0 0 1-2.83-2.83l8.49-8.48" />
      )}
      {name === 'lock' && (
        <>
          <rect x="4" y="11" width="16" height="10" rx="2.5" />
          <path d="M8 11V7.5a4 4 0 0 1 8 0V11" />
        </>
      )}
      {name === 'search' && (
        <>
          <circle cx="11" cy="11" r="7" />
          <path d="m20 20-3.6-3.6" />
        </>
      )}
      {name === 'mail' && (
        <>
          <rect x="3" y="5" width="18" height="14" rx="2.5" />
          <path d="m3.5 7 8.5 6 8.5-6" />
        </>
      )}
      {name === 'refresh' && (
        <>
          <path d="M20.5 12a8.5 8.5 0 1 1-2.4-5.9" />
          <path d="M20.5 4v5h-5" />
        </>
      )}
      {name === 'settings' && (
        <>
          <path d="M4 6h10M18 6h2M4 12h2M10 12h10M4 18h8M16 18h4" />
          <circle cx="16" cy="6" r="2" />
          <circle cx="8" cy="12" r="2" />
          <circle cx="14" cy="18" r="2" />
        </>
      )}
      {name === 'plus' && <path d="M12 5v14M5 12h14" />}
      {name === 'wave' && <path d="M4 10v4M8 7v10M12 4v16M16 8v8M20 10v4" />}
      {name === 'trash' && (
        <>
          <path d="M4 7h16" />
          <path d="M9 7V4.5h6V7" />
          <path d="M6.5 7 7.5 20h9l1-13" />
          <path d="M10 11v5M14 11v5" />
        </>
      )}
      {name === 'users' && (
        <>
          <path d="M16 21v-2a4 4 0 0 0-4-4H6a4 4 0 0 0-4 4v2" />
          <circle cx="9" cy="7" r="4" />
          <path d="M22 21v-2a4 4 0 0 0-3-3.87" />
          <path d="M16 3.13a4 4 0 0 1 0 7.75" />
        </>
      )}
      {name === 'arrow-left' && (
        <>
          <path d="M19 12H5" />
          <path d="m12 19-7-7 7-7" />
        </>
      )}
      {name === 'shield' && (
        <>
          <path d="M12 22s8-4 8-10V5l-8-3-8 3v7c0 6 8 10 8 10Z" />
          <path d="m9 12 2 2 4-4" />
        </>
      )}
      {name === 'copy' && (
        <>
          <rect x="9" y="9" width="12" height="12" rx="2.5" />
          <path d="M5 15H4.5A1.5 1.5 0 0 1 3 13.5v-9A1.5 1.5 0 0 1 4.5 3h9A1.5 1.5 0 0 1 15 4.5V5" />
        </>
      )}
      {name === 'edit' && (
        <>
          <path d="M12 20h9" />
          <path d="M16.5 3.5a2.12 2.12 0 0 1 3 3L7 19l-4 1 1-4Z" />
        </>
      )}
      {name === 'bookmark' && <path d="M6 4h12v17l-6-4-6 4V4Z" />}
      {name === 'forward' && (
        <>
          <path d="M14 5l7 7-7 7" />
          <path d="M21 12H9a5 5 0 0 0-5 5v2" />
        </>
      )}
      {name === 'webhook' && (
        <>
          <path d="M10 13a5 5 0 0 0 7.07 0l2.12-2.12a5 5 0 0 0-7.07-7.07l-1.01 1.01" />
          <path d="M14 11a5 5 0 0 0-7.07 0L4.81 13.12a5 5 0 0 0 7.07 7.07l1.01-1.01" />
        </>
      )}
      {name === 'sticker' && (
        <>
          <path d="M20 12.5V6a2 2 0 0 0-2-2H6a2 2 0 0 0-2 2v12a2 2 0 0 0 2 2h6.5" />
          <path d="M12.5 20v-6a1.5 1.5 0 0 1 1.5-1.5h6" />
          <path d="M8.5 9.5h.01M15.5 9.5h.01M8.5 13.5c1 .7 2 .7 3 0" />
        </>
      )}
      {name === 'pin' && (
        <>
          <path d="M12 17v5" />
          <path d="M9 3h6l-1 6 3 3v2H7v-2l3-3-1-6Z" />
        </>
      )}
      {name === 'monitor' && (
        <>
          <rect x="2.5" y="4" width="19" height="13" rx="2.5" />
          <path d="M8 21h8M12 17v4" />
        </>
      )}
      {name === 'maximize' && (
        <>
          <path d="M8 3H3v5" />
          <path d="M16 3h5v5" />
          <path d="M21 16v5h-5" />
          <path d="M3 16v5h5" />
        </>
      )}
      {name === 'minimize' && (
        <>
          <path d="M3 8h5V3" />
          <path d="M21 8h-5V3" />
          <path d="M16 21v-5h5" />
          <path d="M8 21v-5H3" />
        </>
      )}
      {name === 'clock' && (
        <>
          <circle cx="12" cy="12" r="9" />
          <path d="M12 7v5l3 2" />
        </>
      )}
    </svg>
  );
}
