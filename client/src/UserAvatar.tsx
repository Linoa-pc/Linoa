import { useEffect, useState } from 'react';
import type { Api } from './api';
import type { MediaRef } from './types';

function initials(name: string): string {
  const parts = name.trim().split(/\s+/).filter(Boolean);
  if (parts.length === 0) return '?';
  if (parts.length === 1) return parts[0].slice(0, 2).toUpperCase();
  return (parts[0][0] + parts[1][0]).toUpperCase();
}

const avatarUrlCache = new Map<string, Promise<string | null>>();

function loadAvatarUrl(api: Api, handle: string, avatar: MediaRef | null | undefined): Promise<string | null> {
  if (!avatar) return Promise.resolve(null);
  const key = `${api.baseUrl}|${handle}|${avatar.attachment_id}`;
  const existing = avatarUrlCache.get(key);
  if (existing) return existing;
  const pending = api
    .fetchAvatar(handle)
    .then((blob) => URL.createObjectURL(blob))
    .catch(() => {
      avatarUrlCache.delete(key);
      return null;
    });
  avatarUrlCache.set(key, pending);
  return pending;
}

export function UserAvatar({
  api,
  handle,
  displayName,
  avatar,
  className = 'avatar',
}: {
  api: Api;
  handle: string;
  displayName?: string;
  avatar: MediaRef | null | undefined;
  className?: string;
}) {
  const [url, setUrl] = useState<string | null>(null);

  useEffect(() => {
    let cancelled = false;
    setUrl(null);
    void loadAvatarUrl(api, handle, avatar).then((next) => {
      if (!cancelled) setUrl(next);
    });
    return () => {
      cancelled = true;
    };
  }, [api, handle, avatar]);

  if (url) {
    return <img className={className} src={url} alt="" />;
  }
  return <div className={className}>{initials(displayName || handle)}</div>;
}
