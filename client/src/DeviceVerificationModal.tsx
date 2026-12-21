import { useCallback, useEffect, useState } from 'react';
import { ed25519 } from '@noble/curves/ed25519.js';
import { Api, ApiError } from './api';
import { useI18n } from './i18n';
import { UiIcon } from './UiIcon';
import type { E2EEDevice } from './types';

const TRUST_KEY = 'linoa.e2eeTrust.v1';

function b64UrlToBytes(s: string): Uint8Array {
  const padded = s.replace(/-/g, '+').replace(/_/g, '/') + '='.repeat((4 - (s.length % 4)) % 4);
  const bin = atob(padded);
  const out = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
  return out;
}

function jcs(value: unknown): string {
  if (value === null || typeof value !== 'object') return JSON.stringify(value);
  if (Array.isArray(value)) return '[' + value.map(jcs).join(',') + ']';
  const obj = value as Record<string, unknown>;
  return (
    '{' +
    Object.keys(obj)
      .sort()
      .map((k) => JSON.stringify(k) + ':' + jcs(obj[k]))
      .join(',') +
    '}'
  );
}

async function fingerprint(b64: string | null): Promise<string> {
  if (!b64) return '—';
  try {
    const digest = new Uint8Array(await crypto.subtle.digest('SHA-256', b64UrlToBytes(b64) as unknown as BufferSource));
    return Array.from(digest.slice(0, 12))
      .map((b) => b.toString(16).padStart(2, '0'))
      .join(' ')
      .toUpperCase();
  } catch {
    return b64.slice(0, 20) + '…';
  }
}

type CertStatus = 'verified' | 'unverified' | 'invalid';

function verifyCert(cert: unknown, device: E2EEDevice, handle: string, masterPublicKey: string | null): CertStatus {
  if (!cert || typeof cert !== 'object') return 'unverified';
  if (!masterPublicKey) return 'unverified';
  try {
    const c = cert as any;
    const stmt = c.statement;
    const sig = c.signature;
    if (!stmt || !sig) return 'invalid';
    if (
      stmt.kind !== 'linoa.device_cert.v1' ||
      stmt.handle !== handle ||
      stmt.device_id !== device.device_id ||
      stmt.device_key_id !== device.device_key_id ||
      stmt.identity_key !== device.identity_key
    ) {
      return 'invalid';
    }
    if (sig.alg !== 'ed25519' || typeof sig.value !== 'string') return 'invalid';
    const ok = ed25519.verify(b64UrlToBytes(sig.value), new TextEncoder().encode(jcs(stmt)), b64UrlToBytes(masterPublicKey));
    return ok ? 'verified' : 'invalid';
  } catch {
    return 'invalid';
  }
}

function readTrustMap(): Record<string, { snapshot: string; verifiedAt: string }> {
  try {
    const raw = localStorage.getItem(TRUST_KEY);
    if (!raw) return {};
    const parsed = JSON.parse(raw);
    return parsed && typeof parsed === 'object' ? parsed : {};
  } catch {
    return {};
  }
}

function writeTrustMap(map: Record<string, { snapshot: string; verifiedAt: string }>) {
  try {
    localStorage.setItem(TRUST_KEY, JSON.stringify(map));
  } catch {
    // ignore storage errors
  }
}

interface PeerInfo {
  handle: string;
  identityKeyId: string | null;
  masterPublicKey: string | null;
  masterFingerprint: string;
  devices: { device: E2EEDevice; fingerprint: string; cert: CertStatus }[];
  snapshot: string;
  trust: 'unverified' | 'verified' | 'changed';
}

export default function DeviceVerificationModal({
  api,
  peerHandles,
  onClose,
}: {
  api: Api;
  peerHandles: string[];
  onClose: () => void;
}) {
  const { t: tr } = useI18n();
  const [peers, setPeers] = useState<PeerInfo[] | null>(null);
  const [error, setError] = useState<string | null>(null);

  const load = useCallback(async () => {
    setPeers(null);
    setError(null);
    try {
      const results: PeerInfo[] = [];
      for (const handle of peerHandles) {
        const [user, e2ee] = await Promise.all([api.getUser(handle), api.getE2EEUser(handle)]);
        const ik = user.identity_key as { key_id?: string; public_key?: string } | null | undefined;
        const masterPublicKey = ik?.public_key ?? null;
        const activeDevices = (e2ee.devices ?? []).filter((d) => !d.revoked && !!d.identity_key);
        const deviceEntries = [];
        for (const d of activeDevices) {
          deviceEntries.push({
            device: d,
            fingerprint: await fingerprint(d.identity_key),
            cert: verifyCert(d.identity_cert, d, e2ee.user || handle, masterPublicKey),
          });
        }
        const snapshot = JSON.stringify({
          master: masterPublicKey ?? '',
          devices: activeDevices.map((d) => `${d.device_id}:${d.identity_key}`).sort(),
        });
        const saved = readTrustMap()[`${api.baseUrl}|${handle.toLowerCase()}`];
        const trust: PeerInfo['trust'] = !saved ? 'unverified' : saved.snapshot === snapshot ? 'verified' : 'changed';
        results.push({
          handle,
          identityKeyId: ik?.key_id ?? null,
          masterPublicKey,
          masterFingerprint: await fingerprint(masterPublicKey),
          devices: deviceEntries,
          snapshot,
          trust,
        });
      }
      setPeers(results);
    } catch (err) {
      setError(err instanceof ApiError ? err.message : tr('Failed to load device information'));
    }
  }, [api, peerHandles, tr]);

  useEffect(() => {
    load();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [api, peerHandles.join(',')]);

  function markVerified(peer: PeerInfo) {
    const map = readTrustMap();
    map[`${api.baseUrl}|${peer.handle.toLowerCase()}`] = { snapshot: peer.snapshot, verifiedAt: new Date().toISOString() };
    writeTrustMap(map);
    setPeers((cur) => (cur ? cur.map((p) => (p.handle === peer.handle ? { ...p, trust: 'verified' } : p)) : cur));
  }

  function forgetVerification(peer: PeerInfo) {
    const map = readTrustMap();
    delete map[`${api.baseUrl}|${peer.handle.toLowerCase()}`];
    writeTrustMap(map);
    setPeers((cur) => (cur ? cur.map((p) => (p.handle === peer.handle ? { ...p, trust: 'unverified' } : p)) : cur));
  }

  return (
    <div className="modal-backdrop" onClick={onClose}>
      <div className="modal settings-modal" role="dialog" aria-modal="true" onClick={(e) => e.stopPropagation()}>
        <h2>{tr('Verify devices')}</h2>
        <p className="modal-sub">
          <UiIcon name="shield" size={13} /> {tr('End-to-end encryption identity verification')}
        </p>
        {!peers && !error && <p className="field-hint">{tr('Loading…')}</p>}
        {error && <div className="auth-error">{error}</div>}
        {peers?.map((peer) => (
          <section className="settings-section verify-peer" key={peer.handle}>
            <div className="verify-peer-head">
              <div>
                <div className="verify-peer-handle">{peer.handle}</div>
                <div className="verify-peer-key">
                  {peer.identityKeyId ? `${tr('Identity key')} ${peer.identityKeyId}` : tr('No identity key registered (TOFU)')}
                </div>
              </div>
              <span className={`verify-badge ${peer.trust === 'verified' ? 'ok' : peer.trust === 'changed' ? 'bad' : 'warn'}`}>
                {peer.trust === 'verified'
                  ? tr('Verified')
                  : peer.trust === 'changed'
                    ? tr('Keys changed')
                    : tr('Unverified')}
              </span>
            </div>
            {peer.trust === 'changed' && (
              <div className="verify-warning">
                {tr('The keys for this user changed since you last verified them. Verify the new fingerprint out of band before trusting it.')}
              </div>
            )}
            <div className="verify-fingerprint-row">
              <span>{tr('Identity key fingerprint')}</span>
              <code className="fingerprint">{peer.masterFingerprint}</code>
            </div>
            {peer.devices.length === 0 && <p className="field-hint">{tr('No E2EE-capable devices.')}</p>}
            <div className="verify-devices">
              {peer.devices.map(({ device, fingerprint: fp, cert }) => (
                <div className="verify-device" key={device.device_id}>
                  <div className="verify-device-head">
                    <span className="verify-device-name">{device.name || tr('Unnamed device')}</span>
                    <span className={`verify-badge ${cert === 'verified' ? 'ok' : cert === 'invalid' ? 'bad' : 'warn'}`}>
                      {cert === 'verified'
                        ? tr('Certificate valid')
                        : cert === 'invalid'
                          ? tr('Invalid certificate')
                          : tr('Not certified')}
                    </span>
                  </div>
                  <div className="verify-device-id">{device.device_id}</div>
                  <code className="fingerprint">{fp}</code>
                </div>
              ))}
            </div>
            <div className="inline-actions">
              {peer.trust !== 'verified' && (
                <button type="button" className="primary small" onClick={() => markVerified(peer)}>
                  {tr('Mark as verified')}
                </button>
              )}
              {peer.trust !== 'unverified' && (
                <button type="button" className="secondary small" onClick={() => forgetVerification(peer)}>
                  {tr('Forget verification')}
                </button>
              )}
            </div>
          </section>
        ))}
        <p className="field-hint">
          {tr('Compare these fingerprints with the other person through a trusted channel. If they match, mark the contact as verified.')}
        </p>
        <div className="modal-actions">
          <button type="button" className="secondary" onClick={onClose}>
            {tr('Close')}
          </button>
        </div>
      </div>
    </div>
  );
}
