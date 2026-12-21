const PREFIX = 'linoa.cache.v1:';

function cacheKey(serverUrl: string, handle: string, name: string): string {
  return `${PREFIX}${serverUrl}:${handle}:${name}`;
}

export function cacheGet<T>(serverUrl: string, handle: string, name: string): T | null {
  try {
    const raw = localStorage.getItem(cacheKey(serverUrl, handle, name));
    if (!raw) return null;
    return JSON.parse(raw) as T;
  } catch {
    return null;
  }
}

export function cacheSet(serverUrl: string, handle: string, name: string, value: unknown): void {
  try {
    localStorage.setItem(cacheKey(serverUrl, handle, name), JSON.stringify(value));
  } catch {
    // Ignore quota or serialization errors; cache is best-effort.
  }
}

export function cacheRemove(serverUrl: string, handle: string, name: string): void {
  try {
    localStorage.removeItem(cacheKey(serverUrl, handle, name));
  } catch {
    // ignore
  }
}
