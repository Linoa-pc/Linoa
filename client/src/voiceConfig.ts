/// <reference types="vite/client" />

export function getIceServers(): RTCIceServer[] {
  const rawJson = import.meta.env.VITE_ICE_SERVERS;
  if (rawJson) {
    try {
      const parsed = JSON.parse(rawJson);
      if (Array.isArray(parsed)) {
        return parsed as RTCIceServer[];
      }
    } catch {
      // fall back to the URL-based configuration below
    }
  }
  const servers: RTCIceServer[] = [];
  const stunRaw = import.meta.env.VITE_STUN_URL ?? 'stun:stun.l.google.com:19302';
  const stunUrls = stunRaw
    .split(',')
    .map((s) => s.trim())
    .filter(Boolean);
  if (stunUrls.length > 0) {
    servers.push({ urls: stunUrls });
  }
  const turnUrl = import.meta.env.VITE_TURN_URL;
  if (turnUrl) {
    const urls = turnUrl
      .split(',')
      .map((s) => s.trim())
      .filter(Boolean);
    const turn: RTCIceServer = { urls };
    if (import.meta.env.VITE_TURN_USERNAME) turn.username = import.meta.env.VITE_TURN_USERNAME;
    if (import.meta.env.VITE_TURN_CREDENTIAL) turn.credential = import.meta.env.VITE_TURN_CREDENTIAL;
    servers.push(turn);
  }
  return servers;
}
