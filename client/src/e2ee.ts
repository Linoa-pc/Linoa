import {
  clientStateDecoder,
  clientStateEncoder,
  createApplicationMessage,
  createCommit,
  createGroup,
  defaultProposalTypes,
  decode,
  defaultCredentialTypes,
  encode,
  generateKeyPackageWithKey,
  getCiphersuiteImpl,
  getGroupMembers,
  joinGroup,
  keyPackageDecoder,
  keyPackageEncoder,
  mlsMessageDecoder,
  mlsMessageEncoder,
  nobleCryptoProvider,
  nodeTypes,
  privateKeyPackageDecoder,
  privateKeyPackageEncoder,
  processKeyPackage,
  processMessage,
  unsafeTestingAuthenticationService,
  wireformats,
  zeroOutUint8Array,
  type SignatureKeyPair,
} from 'ts-mls';
import { ed25519 } from '@noble/curves/ed25519.js';
import type { Api } from './api';
import type { ActorSignature, DMRequestInfo, EncryptedEnvelope } from './types';
import { translate as tr } from './i18n';

const CIPHER_SUITE = 'MLS_128_DHKEMX25519_AES128GCM_SHA256_Ed25519';
const STORAGE_PREFIX = 'linoa.e2ee.v1:';
const ALPHABET = '0123456789ABCDEFGHJKMNPQRSTVWXYZ';

export interface DmAttachment {
  attachment_id: string;
  filename: string;
  content_type: string;
  size_bytes: number;
  key: string;
  iv: string;
  sha256: string;
}

export interface DmMessage {
  id: string;
  conversationId: string;
  sender: string;
  text: string;
  ts: number;
  mine: boolean;
  attachments?: DmAttachment[];
}

export interface DmConversation {
  conversationId: string;
  title: string;
  isGroup: boolean;
  peerHandle: string;
  members: string[];
  epoch: number;
  updatedAt: string;
  lastMessage?: DmMessage;
}

export interface DmCallSignal {
  call_id: string;
  action: 'invite' | 'accept' | 'offer' | 'answer' | 'ice' | 'hangup' | 'decline' | 'busy';
  media?: 'audio' | 'video';
  sdp?: string;
  candidate?: RTCIceCandidateInit;
  to?: string;
}

export interface DmOutboxItem {
  id: string;
  conversationId: string;
  text: string;
  ts: number;
  attachments?: DmAttachment[];
}

export interface DmSnapshot {
  ready: boolean;
  handle: string;
  identityKeyId?: string;
  conversations: DmConversation[];
  requests: DMRequestInfo[];
  outbox: DmOutboxItem[];
  error?: string;
}

interface StoredKeyPackage {
  publicKey: string;
  privateKey: string;
  lastResort: boolean;
}

interface StoredGroup {
  conversationId: string;
  sequencer: string;
  members: string[];
  state: string;
  epoch: number;
  lastSeq: number;
  peer: string;
  messages: DmMessage[];
  createdAt: string;
  updatedAt: string;
}

interface E2EEStore {
  version: 1;
  handle: string;
  identityPublished: boolean;
  master: {
    keyId: string;
    privateKey: string;
    publicKey: string;
    createdAt: string;
  };
  device: {
    deviceId: string;
    sigPrivate: string;
    sigPublic: string;
    deviceKeyId: string;
    certUploaded: boolean;
  };
  keyPackages: StoredKeyPackage[];
  groups: Record<string, StoredGroup>;
  mailboxCursor: string;
  seenEnvelopeIds: string[];
  dmOutbox: DmOutboxItem[];
}

function utf8(s: string): Uint8Array {
  return new TextEncoder().encode(s);
}

function fromUtf8(b: Uint8Array): string {
  return new TextDecoder().decode(b);
}

function bytesToB64Url(bytes: Uint8Array): string {
  let bin = '';
  for (let i = 0; i < bytes.length; i++) bin += String.fromCharCode(bytes[i]);
  return btoa(bin).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
}

function b64UrlToBytes(s: string): Uint8Array {
  const padded = s.replace(/-/g, '+').replace(/_/g, '/') + '='.repeat((4 - (s.length % 4)) % 4);
  const bin = atob(padded);
  const out = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
  return out;
}

function newUlid(): string {
  const bytes = new Uint8Array(16);
  const now = Date.now();
  for (let i = 5; i >= 0; i--) {
    bytes[i] = now % 256;
    // use bit arithmetic below
  }
  let ms = now;
  for (let i = 5; i >= 0; i--) {
    bytes[i] = ms & 0xff;
    ms = Math.floor(ms / 256);
  }
  crypto.getRandomValues(bytes.subarray(6));
  let x = 0n;
  for (const b of bytes) x = (x << 8n) | BigInt(b);
  let out = '';
  for (let i = 0; i < 26; i++) {
    out = ALPHABET[Number(x & 31n)] + out;
    x >>= 5n;
  }
  return out;
}

function newId(prefix: string): string {
  return `${prefix}_${newUlid()}`;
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

function normalizeHandle(raw: string): string {
  const trimmed = raw.trim();
  const at = trimmed.lastIndexOf('@');
  if (at <= 0 || at === trimmed.length - 1) {
    throw new Error(tr('Handle must look like localpart@server'));
  }
  return trimmed.slice(0, at).toLowerCase() + '@' + trimmed.slice(at + 1);
}

function parseServer(handle: string): string {
  const at = handle.lastIndexOf('@');
  return at >= 0 ? handle.slice(at + 1) : '';
}

function memberHandlesFromState(state: any): string[] {
  const leaves = getGroupMembers(state);
  const out: string[] = [];
  for (const leaf of leaves as any[]) {
    const rawBytes = leaf?.credential?.identity;
    if (!(rawBytes instanceof Uint8Array)) continue;
    const raw = fromUtf8(rawBytes);
    const hash = raw.lastIndexOf('#');
    const handle = hash > 0 ? raw.slice(0, hash) : raw;
    if (handle && !out.includes(handle)) out.push(handle);
  }
  return out;
}

interface GroupLeaf {
  leafIndex: number;
  handle: string;
  deviceId: string;
}

function leafEntriesFromState(state: any): GroupLeaf[] {
  const out: GroupLeaf[] = [];
  const tree = state?.ratchetTree ?? [];
  for (let nodeIndex = 0; nodeIndex < tree.length; nodeIndex++) {
    const node = tree[nodeIndex];
    if (node?.nodeType !== nodeTypes.leaf || !node.leaf) continue;
    const rawBytes = node.leaf?.credential?.identity;
    if (!(rawBytes instanceof Uint8Array)) continue;
    const raw = fromUtf8(rawBytes);
    const hash = raw.lastIndexOf('#');
    if (hash <= 0) continue;
    out.push({ leafIndex: nodeIndex / 2, handle: raw.slice(0, hash), deviceId: raw.slice(hash + 1) });
  }
  return out;
}

function hasOtherOwnDevice(state: any, handle: string, deviceId: string): boolean {
  const leaves = getGroupMembers(state);
  for (const leaf of leaves as any[]) {
    const rawBytes = leaf?.credential?.identity;
    if (!(rawBytes instanceof Uint8Array)) continue;
    const raw = fromUtf8(rawBytes);
    const hash = raw.lastIndexOf('#');
    if (hash <= 0) continue;
    if (raw.slice(0, hash) === handle && raw.slice(hash + 1) !== deviceId) return true;
  }
  return false;
}

function sanitizeDmAttachments(raw: unknown): DmAttachment[] | undefined {
  if (!Array.isArray(raw)) return undefined;
  const out: DmAttachment[] = [];
  for (const item of raw.slice(0, 10)) {
    if (!item || typeof item !== 'object') continue;
    const a = item as Record<string, unknown>;
    if (
      typeof a.attachment_id !== 'string' ||
      !a.attachment_id.startsWith('eat_') ||
      typeof a.filename !== 'string' ||
      !a.filename.trim() ||
      a.filename.length > 255 ||
      typeof a.content_type !== 'string' ||
      typeof a.size_bytes !== 'number' ||
      !Number.isFinite(a.size_bytes) ||
      a.size_bytes < 0 ||
      a.size_bytes > 25 * 1024 * 1024 ||
      typeof a.key !== 'string' ||
      typeof a.iv !== 'string' ||
      typeof a.sha256 !== 'string' ||
      !/^[0-9a-f]{64}$/i.test(a.sha256)
    ) continue;
    if (b64UrlToBytes(a.key).length !== 32 || b64UrlToBytes(a.iv).length !== 12) continue;
    out.push({
      attachment_id: a.attachment_id,
      filename: a.filename,
      content_type: a.content_type || 'application/octet-stream',
      size_bytes: a.size_bytes,
      key: a.key,
      iv: a.iv,
      sha256: a.sha256.toLowerCase(),
    });
  }
  return out.length > 0 ? out : undefined;
}

async function deriveBackupKey(
  passphrase: string,
  salt: Uint8Array,
  iterations: number,
  usage: KeyUsage[],
): Promise<CryptoKey> {
  const base = await crypto.subtle.importKey(
    'raw',
    utf8(passphrase) as unknown as BufferSource,
    'PBKDF2',
    false,
    ['deriveKey'],
  );
  return crypto.subtle.deriveKey(
    { name: 'PBKDF2', salt: salt as unknown as BufferSource, iterations, hash: 'SHA-256' },
    base,
    { name: 'AES-GCM', length: 256 },
    false,
    usage,
  );
}

function serializeState(state: any): string {
  return bytesToB64Url(encode(clientStateEncoder, state));
}

function deserializeState(data: string): any {
  const st = decode(clientStateDecoder, b64UrlToBytes(data));
  if (!st) throw new Error('Failed to decode MLS state');
  return st;
}

export class LinoaE2EE {
  private api: Api;
  private handle: string;
  private deviceId: string;
  private storageKey: string;
  private store: E2EEStore | null = null;
  private impl: any = null;
  private context: any = null;
  private requests: DMRequestInfo[] = [];
  private initialized = false;
  private polling = false;
  private flushingOutbox = false;
  private callSignalQueue: Promise<void> = Promise.resolve();
  private callHandler: ((signal: DmCallSignal, conversationId: string, sender: string) => void) | null = null;

  constructor(api: Api, handle: string, deviceId: string) {
    this.api = api;
    this.handle = handle;
    this.deviceId = deviceId;
    this.storageKey = `${STORAGE_PREFIX}${api.baseUrl}:${handle}:${deviceId}`;
  }

  private save() {
    if (!this.store) return;
    try {
      localStorage.setItem(this.storageKey, JSON.stringify(this.store));
    } catch {
      // ignore storage quota errors
    }
  }

  private loadStore(): E2EEStore {
    try {
      const raw = localStorage.getItem(this.storageKey);
      if (raw) {
        const parsed = JSON.parse(raw) as E2EEStore;
        if (parsed.version === 1 && parsed.handle === this.handle && parsed.device?.deviceId === this.deviceId) {
          parsed.groups = parsed.groups ?? {};
          parsed.keyPackages = parsed.keyPackages ?? [];
          parsed.seenEnvelopeIds = parsed.seenEnvelopeIds ?? [];
          parsed.mailboxCursor = parsed.mailboxCursor ?? '';
          parsed.dmOutbox = Array.isArray(parsed.dmOutbox) ? parsed.dmOutbox : [];
          return parsed;
        }
      }
    } catch {
      // corrupted storage: start fresh
    }
    return {
      version: 1,
      handle: this.handle,
      identityPublished: false,
      master: { keyId: '', privateKey: '', publicKey: '', createdAt: '' },
      device: { deviceId: this.deviceId, sigPrivate: '', sigPublic: '', deviceKeyId: '', certUploaded: false },
      keyPackages: [],
      groups: {},
      mailboxCursor: '',
      seenEnvelopeIds: [],
      dmOutbox: [],
    };
  }

  async init(): Promise<void> {
    if (this.initialized) return;
    this.impl = await getCiphersuiteImpl(CIPHER_SUITE, nobleCryptoProvider);
    this.context = { cipherSuite: this.impl, authService: unsafeTestingAuthenticationService };
    this.store = this.loadStore();
    const store = this.store;

    // Reconcile the user's registered identity key with this device's local
    // master key. A user has one identity key shared across devices; a new or
    // stale device must never overwrite the key registered by another device.
    let registeredIdentity: { keyId: string; publicKey: string } | null | undefined;
    try {
      const me = await this.api.getMe();
      const raw = me.identity_key;
      if (raw && typeof raw === 'object') {
        const obj = raw as { key_id?: unknown; public_key?: unknown };
        registeredIdentity =
          typeof obj.key_id === 'string' && typeof obj.public_key === 'string'
            ? { keyId: obj.key_id, publicKey: obj.public_key }
            : null;
      } else {
        registeredIdentity = null;
      }
    } catch {
      // Unknown registration state: avoid publishing or signing blindly.
      registeredIdentity = undefined;
    }

    if (registeredIdentity === undefined) {
      store.identityPublished = false;
      this.save();
    } else if (registeredIdentity) {
      const matches =
        !!store.master.keyId &&
        store.master.keyId === registeredIdentity.keyId &&
        store.master.publicKey === registeredIdentity.publicKey;
      // On mismatch, leave this device's local key unused: actor signatures
      // and device certificates require the registered key's private key.
      store.identityPublished = matches;
      this.save();
    } else {
      // No identity key is registered yet: create one if needed and publish it.
      if (!store.master.keyId) {
        const priv = ed25519.utils.randomSecretKey();
        const pub = ed25519.getPublicKey(priv);
        store.master = {
          keyId: newId('ikey'),
          privateKey: bytesToB64Url(priv),
          publicKey: bytesToB64Url(pub),
          createdAt: new Date().toISOString(),
        };
        this.save();
      }
      const m = store.master;
      const priv = b64UrlToBytes(m.privateKey);
      const proofCore = jcs({
        kind: 'linoa.identity_key.v1',
        handle: this.handle,
        key_id: m.keyId,
        public_key: m.publicKey,
        created_at: m.createdAt,
      });
      const proof = bytesToB64Url(ed25519.sign(utf8(proofCore), priv));
      await this.api.putIdentityKey({
        identity_key: { key_id: m.keyId, alg: 'ed25519', public_key: m.publicKey, created_at: m.createdAt },
        proof: { alg: 'ed25519', value: proof },
      });
      store.identityPublished = true;
      this.save();
    }

    // Device signing key (also the MLS signature key).
    if (!store.device.sigPrivate || !store.device.sigPublic) {
      const priv = ed25519.utils.randomSecretKey();
      const pub = ed25519.getPublicKey(priv);
      store.device.sigPrivate = bytesToB64Url(priv);
      store.device.sigPublic = bytesToB64Url(pub);
      this.save();
    }
    if (!store.device.deviceKeyId) {
      const res = await this.api.putDeviceKey(this.deviceId, store.device.sigPublic);
      store.device.deviceKeyId = res.device_key_id;
      this.save();
    }
    if (store.identityPublished && !store.device.certUploaded && store.master.keyId && store.master.privateKey) {
      const createdAt = new Date().toISOString();
      const statement = {
        kind: 'linoa.device_cert.v1',
        handle: this.handle,
        device_id: this.deviceId,
        device_key_id: store.device.deviceKeyId,
        identity_key: store.device.sigPublic,
        created_at: createdAt,
      };
      const sig = bytesToB64Url(ed25519.sign(utf8(jcs(statement)), b64UrlToBytes(store.master.privateKey)));
      await this.api.putDeviceCertificate(this.deviceId, {
        statement,
        signature: { key_id: store.master.keyId, alg: 'ed25519', value: sig },
      });
      store.device.certUploaded = true;
      this.save();
    }

    await this.ensureKeyPackages();
    this.initialized = true;
  }

  private async generateKeyPackage(lastResort: boolean): Promise<StoredKeyPackage> {
    const store = this.store!;
    const sigKeyPair: SignatureKeyPair = {
      signKey: b64UrlToBytes(store.device.sigPrivate),
      publicKey: b64UrlToBytes(store.device.sigPublic),
    };
    const kp = await generateKeyPackageWithKey({
      credential: {
        credentialType: defaultCredentialTypes.basic,
        identity: utf8(`${this.handle}#${this.deviceId}`),
      },
      signatureKeyPair: sigKeyPair,
      cipherSuite: this.impl,
    });
    return {
      publicKey: bytesToB64Url(encode(keyPackageEncoder, kp.publicPackage)),
      privateKey: bytesToB64Url(encode(privateKeyPackageEncoder, kp.privatePackage)),
      lastResort,
    };
  }

  private async ensureKeyPackages(): Promise<void> {
    const store = this.store!;
    let serverCount = 0;
    let hasLastResort = false;
    try {
      const listing = await this.api.getE2EEUser(this.handle);
      const dev = listing.devices.find((d) => d.device_id === this.deviceId);
      if (dev) {
        serverCount = dev.key_package_count;
        hasLastResort = dev.last_resort_available;
      }
    } catch {
      // If listing fails, still try publishing enough packages below.
    }
    const oneTimeNeeded = Math.max(4 - serverCount, 2 - store.keyPackages.filter((k) => !k.lastResort).length);
    const publishOneTime: string[] = [];
    for (let i = 0; i < oneTimeNeeded; i++) {
      const kp = await this.generateKeyPackage(false);
      store.keyPackages.push(kp);
      publishOneTime.push(kp.publicKey);
    }
    let publishLastResort: string | undefined;
    if (!hasLastResort || !store.keyPackages.some((k) => k.lastResort)) {
      const kp = await this.generateKeyPackage(true);
      store.keyPackages = store.keyPackages.filter((k) => !k.lastResort);
      store.keyPackages.push(kp);
      publishLastResort = kp.publicKey;
    }
    if (publishOneTime.length > 0 || publishLastResort) {
      await this.api.putKeyPackages(this.deviceId, {
        key_packages: publishOneTime,
        ...(publishLastResort ? { last_resort_key_package: publishLastResort } : {}),
      });
    }
    this.save();
  }

  // Signs a content event intent with the user's published Ed25519 identity
  // key. Returns null when E2EE keys are not ready/published; the actor
  // signature is optional in protocol v0.2.
  async signActorSignature(type: string, channelId: string, payload: unknown): Promise<ActorSignature | null> {
    const store = this.store;
    if (!this.initialized || !store || !store.identityPublished || !store.master?.keyId || !store.master?.privateKey) {
      return null;
    }
    const payloadBytes = utf8(jcs(payload));
    const digest = await crypto.subtle.digest('SHA-256', payloadBytes as unknown as BufferSource);
    const payloadSha = Array.from(new Uint8Array(digest))
      .map((b) => b.toString(16).padStart(2, '0'))
      .join('');
    const core = jcs({
      kind: 'linoa.actor_signature.v1',
      type,
      actor: this.handle,
      channel_id: channelId,
      payload_sha256: payloadSha,
    });
    const value = bytesToB64Url(ed25519.sign(utf8(core), b64UrlToBytes(store.master.privateKey)));
    return { key_id: store.master.keyId, alg: 'ed25519', value };
  }

  snapshot(): DmSnapshot {
    const store = this.store;
    const conversations: DmConversation[] = Object.values(store?.groups ?? {})
      .map((g) => {
        const peers = g.members.filter((m) => m !== this.handle);
        const isGroup = peers.length > 1;
        const title = isGroup ? peers.map((p) => p.split('@')[0]).join(', ') : g.peer || peers[0] || g.peer;
        return {
          conversationId: g.conversationId,
          title,
          isGroup,
          peerHandle: g.peer,
          members: g.members,
          epoch: g.epoch,
          updatedAt: g.updatedAt,
          lastMessage: g.messages.length ? g.messages[g.messages.length - 1] : undefined,
        };
      })
      .sort((a, b) => b.updatedAt.localeCompare(a.updatedAt));
    return {
      ready: this.initialized && !!this.store && !!this.context,
      handle: store?.handle ?? this.handle,
      identityKeyId: store?.master.keyId || undefined,
      conversations,
      requests: this.requests,
      outbox: store?.dmOutbox ?? [],
    };
  }

  getMessages(conversationId: string): DmMessage[] {
    return this.store?.groups[conversationId]?.messages ?? [];
  }

  async encryptAttachment(file: File): Promise<DmAttachment> {
    if (file.size > 25 * 1024 * 1024 - 16) {
      throw new Error(tr('File is too large (max 24 MB)'));
    }
    const plain = new Uint8Array(await file.arrayBuffer());
    const key = crypto.getRandomValues(new Uint8Array(32));
    const iv = crypto.getRandomValues(new Uint8Array(12));
    const cryptoKey = await crypto.subtle.importKey('raw', key as unknown as BufferSource, { name: 'AES-GCM' }, false, [
      'encrypt',
    ]);
    const cipherBuf = await crypto.subtle.encrypt(
      { name: 'AES-GCM', iv: iv as unknown as BufferSource },
      cryptoKey,
      plain as unknown as BufferSource,
    );
    const uploaded = await this.api.uploadE2EEAttachment(new Uint8Array(cipherBuf));
    const digest = await crypto.subtle.digest('SHA-256', plain as unknown as BufferSource);
    const sha256 = Array.from(new Uint8Array(digest))
      .map((b) => b.toString(16).padStart(2, '0'))
      .join('');
    return {
      attachment_id: uploaded.attachment_id,
      filename: file.name || 'file',
      content_type: file.type || 'application/octet-stream',
      size_bytes: file.size,
      key: bytesToB64Url(key),
      iv: bytesToB64Url(iv),
      sha256,
    };
  }

  async decryptAttachment(att: DmAttachment): Promise<Blob> {
    const keyBytes = b64UrlToBytes(att.key);
    const iv = b64UrlToBytes(att.iv);
    if (keyBytes.length !== 32 || iv.length !== 12) {
      throw new Error(tr('Invalid attachment key'));
    }
    const cipher = await this.api.downloadE2EEAttachment(att.attachment_id);
    const cryptoKey = await crypto.subtle.importKey('raw', keyBytes as unknown as BufferSource, { name: 'AES-GCM' }, false, [
      'decrypt',
    ]);
    let plain: ArrayBuffer;
    try {
      plain = await crypto.subtle.decrypt(
        { name: 'AES-GCM', iv: iv as unknown as BufferSource },
        cryptoKey,
        new Uint8Array(cipher) as unknown as BufferSource,
      );
    } catch {
      throw new Error(tr('Failed to decrypt attachment'));
    }
    const digest = await crypto.subtle.digest('SHA-256', plain);
    const sha256 = Array.from(new Uint8Array(digest))
      .map((b) => b.toString(16).padStart(2, '0'))
      .join('');
    if (sha256 !== att.sha256.toLowerCase()) {
      throw new Error(tr('Attachment integrity check failed'));
    }
    return new Blob([plain], { type: att.content_type || 'application/octet-stream' });
  }

  async createBackup(passphrase: string): Promise<{ size_bytes: number }> {
    if (!this.initialized || !this.store) throw new Error(tr('E2EE is not ready yet'));
    if (passphrase.length < 8) throw new Error(tr('Backup passphrase must be at least 8 characters'));
    const salt = crypto.getRandomValues(new Uint8Array(16));
    const iv = crypto.getRandomValues(new Uint8Array(12));
    const iterations = 600000;
    const key = await deriveBackupKey(passphrase, salt, iterations, ['encrypt']);
    const aad = utf8(`linoa-e2ee-backup/1:${this.handle}`);
    const plaintext = utf8(JSON.stringify(this.store));
    const cipher = await crypto.subtle.encrypt(
      { name: 'AES-GCM', iv: iv as unknown as BufferSource, additionalData: aad as unknown as BufferSource },
      key,
      plaintext as unknown as BufferSource,
    );
    const envelope = {
      format: 'linoa-e2ee-backup/1',
      created_at: new Date().toISOString(),
      handle: this.handle,
      kdf: { name: 'pbkdf2-sha256', iterations, salt: bytesToB64Url(salt) },
      cipher: { name: 'AES-GCM', iv: bytesToB64Url(iv) },
      data: bytesToB64Url(new Uint8Array(cipher)),
    };
    const bytes = utf8(JSON.stringify(envelope));
    const digest = await crypto.subtle.digest('SHA-256', bytes as unknown as BufferSource);
    const sha256 = Array.from(new Uint8Array(digest))
      .map((b) => b.toString(16).padStart(2, '0'))
      .join('');
    await this.api.uploadE2EEBackup(bytes, {
      sha256,
      kdf: 'pbkdf2-sha256',
      iterations,
      format_version: 1,
    });
    return { size_bytes: bytes.length };
  }

  async restoreBackup(passphrase: string): Promise<void> {
    if (!this.initialized || !this.store) throw new Error(tr('E2EE is not ready yet'));
    if (passphrase.length < 8) throw new Error(tr('Backup passphrase must be at least 8 characters'));
    const dl = await this.api.downloadE2EEBackup();
    let env: any;
    try {
      env = JSON.parse(fromUtf8(new Uint8Array(dl.data)));
    } catch {
      throw new Error(tr('Incorrect passphrase or corrupted backup'));
    }
    if (
      !env ||
      env.format !== 'linoa-e2ee-backup/1' ||
      String(env.handle || '').toLowerCase() !== this.handle.toLowerCase() ||
      !env.kdf ||
      String(env.kdf.name || '').toLowerCase() !== 'pbkdf2-sha256' ||
      typeof env.kdf.salt !== 'string' ||
      typeof env.cipher?.iv !== 'string' ||
      typeof env.data !== 'string'
    ) {
      throw new Error(tr('Incorrect passphrase or corrupted backup'));
    }
    const iterations = Number(env.kdf.iterations);
    if (!Number.isInteger(iterations) || iterations < 10000 || iterations > 10000000) {
      throw new Error(tr('Incorrect passphrase or corrupted backup'));
    }
    let plain: ArrayBuffer;
    try {
      const key = await deriveBackupKey(passphrase, b64UrlToBytes(env.kdf.salt), iterations, ['decrypt']);
      plain = await crypto.subtle.decrypt(
        {
          name: 'AES-GCM',
          iv: b64UrlToBytes(env.cipher.iv) as unknown as BufferSource,
          additionalData: utf8(`linoa-e2ee-backup/1:${this.handle}`) as unknown as BufferSource,
        },
        key,
        b64UrlToBytes(env.data) as unknown as BufferSource,
      );
    } catch {
      throw new Error(tr('Incorrect passphrase or corrupted backup'));
    }
    let restored: E2EEStore;
    try {
      restored = JSON.parse(fromUtf8(new Uint8Array(plain))) as E2EEStore;
    } catch {
      throw new Error(tr('Incorrect passphrase or corrupted backup'));
    }
    if (!restored || restored.version !== 1 || restored.handle !== this.handle || !restored.master?.privateKey) {
      throw new Error(tr('Incorrect passphrase or corrupted backup'));
    }
    const currentDevice = this.store.device;
    this.store = {
      version: 1,
      handle: this.handle,
      identityPublished: false,
      master: restored.master,
      device: { ...currentDevice, certUploaded: false },
      keyPackages: [],
      groups: restored.groups ?? {},
      mailboxCursor: restored.mailboxCursor ?? '',
      seenEnvelopeIds: Array.isArray(restored.seenEnvelopeIds) ? restored.seenEnvelopeIds : [],
      dmOutbox: Array.isArray(restored.dmOutbox) ? restored.dmOutbox : [],
    };
    this.save();
    this.initialized = false;
    this.requests = [];
    await this.init();
  }

  async refreshRequests(): Promise<void> {
    try {
      const res = await this.api.listDMRequests();
      this.requests = res.requests ?? [];
    } catch {
      // ignore transient failures
    }
  }

  async acceptRequest(handle: string): Promise<void> {
    await this.api.acceptDMRequest(handle);
    await this.refreshRequests();
    await this.poll();
  }

  async rejectRequest(handle: string): Promise<void> {
    await this.api.rejectDMRequest(handle);
    await this.refreshRequests();
  }

  private syncMembersFromState(group: StoredGroup, state: any): void {
    const handles = memberHandlesFromState(state);
    if (handles.length > 0) group.members = handles;
    const peers = group.members.filter((m) => m !== this.handle);
    if (peers.length > 0) group.peer = peers[0];
  }

  private async claimDeviceKeyPackages(handle: string, isSelf: boolean): Promise<any[]> {
    const user = await this.api.getE2EEUser(handle);
    const usable = user.devices.filter(
      (d) => !d.revoked && !!d.identity_key && (d.key_package_count > 0 || d.last_resort_available),
    );
    const kps: any[] = [];
    for (const dev of usable) {
      if (isSelf && dev.device_id === this.deviceId) continue;
      if (kps.length >= 32) break;
      try {
        const claim = await this.api.claimKeyPackages(handle, { device_id: dev.device_id, count: 1 });
        const kpRaw = claim.key_packages?.[0];
        if (!kpRaw) continue;
        const kp = decode(keyPackageDecoder, b64UrlToBytes(kpRaw));
        if (kp) kps.push(kp);
      } catch {
        // Skip a device whose KeyPackage could not be claimed.
      }
    }
    return kps;
  }

  async startConversation(peerRaw: string): Promise<string> {
    return this.startGroupConversation([peerRaw]);
  }

  async startGroupConversation(peerRaws: string[]): Promise<string> {
    if (!this.initialized || !this.store || !this.context) throw new Error(tr('E2EE is not ready yet'));
    const store = this.store;
    const peers = Array.from(new Set(peerRaws.map(normalizeHandle)));
    if (peers.length === 0) throw new Error(tr('Enter at least one handle'));
    if (peers.length > 8) throw new Error(tr('Group DMs support up to 8 other members'));
    if (peers.includes(this.handle)) throw new Error(tr('Cannot start a DM with yourself'));

    const remoteKPs: any[] = [];
    const collectDeviceKeyPackages = async (handle: string, isSelf: boolean): Promise<number> => {
      const user = await this.api.getE2EEUser(handle);
      const usable = user.devices.filter(
        (d) => !d.revoked && !!d.identity_key && (d.key_package_count > 0 || d.last_resort_available),
      );
      let added = 0;
      for (const dev of usable) {
        if (isSelf && dev.device_id === this.deviceId) continue;
        if (remoteKPs.length >= 32) break;
        try {
          const claim = await this.api.claimKeyPackages(handle, { device_id: dev.device_id, count: 1 });
          const kpRaw = claim.key_packages?.[0];
          if (!kpRaw) continue;
          const kp = decode(keyPackageDecoder, b64UrlToBytes(kpRaw));
          if (!kp) continue;
          remoteKPs.push(kp);
          added++;
        } catch {
          // Skip a device whose KeyPackage could not be claimed.
        }
      }
      return added;
    };

    const addedPeers: string[] = [];
    for (const peer of peers) {
      const added = await collectDeviceKeyPackages(peer, false);
      if (added === 0) throw new Error(tr('No E2EE-capable device found for {handle}', { handle: peer }));
      addedPeers.push(peer);
    }
    // Include this user's other active devices so they can decrypt future traffic too.
    const selfOtherDevicesAdded = await collectDeviceKeyPackages(this.handle, true);

    const selfKP = await this.generateKeyPackage(false);
    const selfPub = decode(keyPackageDecoder, b64UrlToBytes(selfKP.publicKey));
    const selfPriv = decode(privateKeyPackageDecoder, b64UrlToBytes(selfKP.privateKey));
    if (!selfPub || !selfPriv) throw new Error(tr('Failed to generate local KeyPackage'));

    const conversationId = newId('dm');
    let state: any = await createGroup({
      context: this.context,
      groupId: utf8(conversationId),
      keyPackage: selfPub,
      privateKeyPackage: selfPriv,
    });
    const addProposals = [];
    for (const remoteKP of remoteKPs) {
      addProposals.push(await processKeyPackage({ context: this.context, state, keyPackage: remoteKP }));
    }
    const commit = await createCommit({
      context: this.context,
      state,
      extraProposals: addProposals,
      ratchetTreeExtension: true,
    });
    commit.consumed.forEach(zeroOutUint8Array);
    state = commit.newState;
    if (!commit.welcome) throw new Error(tr('MLS commit did not produce a Welcome'));

    const welcomeBytes = encode(mlsMessageEncoder, commit.welcome);
    const myServer = parseServer(this.handle);
    const welcomeRecipients = Array.from(
      new Set([...addedPeers, ...(selfOtherDevicesAdded > 0 ? [this.handle] : [])]),
    );
    const ack = await this.api.sendEnvelope({
      conversation_id: conversationId,
      sequencer: myServer,
      sender_device_id: this.deviceId,
      recipients: welcomeRecipients,
      epoch: Number(state.groupContext.epoch),
      content_type: 'application/mls',
      ciphertext: bytesToB64Url(welcomeBytes),
    });
    const now = new Date().toISOString();
    const members = Array.from(new Set([...memberHandlesFromState(state), this.handle, ...addedPeers]));
    store.groups[conversationId] = {
      conversationId,
      sequencer: myServer,
      members,
      state: serializeState(state),
      epoch: Number(state.groupContext.epoch),
      lastSeq: ack.envelope_seq,
      peer: addedPeers[0],
      messages: [],
      createdAt: now,
      updatedAt: now,
    };
    if (!store.seenEnvelopeIds.includes(ack.envelope_id)) {
      store.seenEnvelopeIds.push(ack.envelope_id);
    }
    this.save();
    return conversationId;
  }

  async addMember(conversationId: string, peerRaw: string): Promise<void> {
    if (!this.initialized || !this.store || !this.context) throw new Error(tr('E2EE is not ready yet'));
    const store = this.store;
    const group = store.groups[conversationId];
    if (!group) throw new Error(tr('Conversation not found'));
    const peer = normalizeHandle(peerRaw);
    if (peer === this.handle) throw new Error(tr('Cannot add yourself'));
    if (group.members.includes(peer)) throw new Error(tr('{handle} is already a member', { handle: peer }));
    if (group.members.filter((m) => m !== this.handle).length >= 8) {
      throw new Error(tr('Group DMs support up to 8 other members'));
    }
    const kps = await this.claimDeviceKeyPackages(peer, false);
    if (kps.length === 0) throw new Error(tr('No E2EE-capable device found for {handle}', { handle: peer }));

    const state = deserializeState(group.state);
    const oldMembers = [...group.members];
    const proposals = [];
    for (const kp of kps) {
      proposals.push(await processKeyPackage({ context: this.context, state, keyPackage: kp }));
    }
    const commit = await createCommit({
      context: this.context,
      state,
      extraProposals: proposals,
      ratchetTreeExtension: true,
    });
    commit.consumed.forEach(zeroOutUint8Array);
    const newState: any = commit.newState;
    if (!commit.welcome) throw new Error(tr('MLS commit did not produce a Welcome'));

    const commitRecipients = oldMembers.filter((m) => m !== this.handle && m !== peer);
    if (hasOtherOwnDevice(newState, this.handle, this.deviceId) && !commitRecipients.includes(this.handle)) {
      commitRecipients.push(this.handle);
    }
    const commitAck = await this.api.sendEnvelope({
      conversation_id: conversationId,
      sequencer: group.sequencer,
      sender_device_id: this.deviceId,
      recipients: commitRecipients,
      epoch: Number(newState.groupContext.epoch),
      content_type: 'application/mls',
      ciphertext: bytesToB64Url(encode(mlsMessageEncoder, commit.commit)),
    });
    const now = new Date().toISOString();
    group.state = serializeState(newState);
    group.epoch = Number(newState.groupContext.epoch);
    this.syncMembersFromState(group, newState);
    if (!group.members.includes(peer)) group.members.push(peer);
    group.lastSeq = Math.max(group.lastSeq, commitAck.envelope_seq);
    group.updatedAt = now;
    if (!store.seenEnvelopeIds.includes(commitAck.envelope_id)) {
      store.seenEnvelopeIds.push(commitAck.envelope_id);
    }
    this.save();

    const welcomeAck = await this.api.sendEnvelope({
      conversation_id: conversationId,
      sequencer: group.sequencer,
      sender_device_id: this.deviceId,
      recipients: [peer],
      epoch: Number(newState.groupContext.epoch),
      content_type: 'application/mls',
      ciphertext: bytesToB64Url(encode(mlsMessageEncoder, commit.welcome)),
    });
    group.lastSeq = Math.max(group.lastSeq, welcomeAck.envelope_seq);
    if (!store.seenEnvelopeIds.includes(welcomeAck.envelope_id)) {
      store.seenEnvelopeIds.push(welcomeAck.envelope_id);
    }
    this.save();
  }

  private async commitRemoveLeaves(conversationId: string, leafIndices: number[]): Promise<void> {
    if (!this.initialized || !this.store || !this.context) throw new Error(tr('E2EE is not ready yet'));
    const store = this.store;
    const group = store.groups[conversationId];
    if (!group) throw new Error(tr('Conversation not found'));
    if (leafIndices.length === 0) return;
    const state = deserializeState(group.state);
    const proposals = leafIndices.map((leafIndex) => ({
      proposalType: defaultProposalTypes.remove,
      remove: { removed: leafIndex },
    }));
    const commit = await createCommit({
      context: this.context,
      state,
      extraProposals: proposals,
      ratchetTreeExtension: true,
    });
    commit.consumed.forEach(zeroOutUint8Array);
    const newState: any = commit.newState;
    const now = new Date().toISOString();
    group.state = serializeState(newState);
    group.epoch = Number(newState.groupContext.epoch);
    this.syncMembersFromState(group, newState);
    group.updatedAt = now;

    const recipients = memberHandlesFromState(newState).filter((m) => m !== this.handle);
    if (hasOtherOwnDevice(newState, this.handle, this.deviceId) && !recipients.includes(this.handle)) {
      recipients.push(this.handle);
    }
    if (recipients.length > 0) {
      const ack = await this.api.sendEnvelope({
        conversation_id: conversationId,
        sequencer: group.sequencer,
        sender_device_id: this.deviceId,
        recipients,
        epoch: Number(newState.groupContext.epoch),
        content_type: 'application/mls',
        ciphertext: bytesToB64Url(encode(mlsMessageEncoder, commit.commit)),
      });
      group.lastSeq = Math.max(group.lastSeq, ack.envelope_seq);
      if (!store.seenEnvelopeIds.includes(ack.envelope_id)) {
        store.seenEnvelopeIds.push(ack.envelope_id);
      }
    }
    this.save();
  }

  async removeMember(conversationId: string, peerRaw: string): Promise<void> {
    if (!this.initialized || !this.store || !this.context) throw new Error(tr('E2EE is not ready yet'));
    const group = this.store.groups[conversationId];
    if (!group) throw new Error(tr('Conversation not found'));
    const peer = normalizeHandle(peerRaw);
    if (peer === this.handle) throw new Error(tr('Cannot remove yourself'));
    if (!group.members.includes(peer)) throw new Error(tr('{handle} is not a member', { handle: peer }));
    const state = deserializeState(group.state);
    const leaves = leafEntriesFromState(state).filter((e) => e.handle === peer);
    if (leaves.length === 0) throw new Error(tr('{handle} is not a member', { handle: peer }));
    await this.commitRemoveLeaves(conversationId, leaves.map((l) => l.leafIndex));
  }

  async removeDeviceFromConversation(conversationId: string, handleRaw: string, deviceId: string): Promise<void> {
    if (!this.initialized || !this.store || !this.context) throw new Error(tr('E2EE is not ready yet'));
    const group = this.store.groups[conversationId];
    if (!group) throw new Error(tr('Conversation not found'));
    const handle = normalizeHandle(handleRaw);
    if (handle === this.handle && deviceId === this.deviceId) {
      throw new Error(tr('Cannot remove the current device'));
    }
    const state = deserializeState(group.state);
    const leaves = leafEntriesFromState(state).filter((e) => e.handle === handle && e.deviceId === deviceId);
    if (leaves.length === 0) return;
    await this.commitRemoveLeaves(conversationId, leaves.map((l) => l.leafIndex));
  }

  // Removes a revoked own device from every locally known MLS group.
  async removeOwnDeviceFromConversations(deviceId: string): Promise<number> {
    if (!this.initialized || !this.store || !this.context || deviceId === this.deviceId) return 0;
    let removed = 0;
    for (const group of Object.values(this.store.groups)) {
      try {
        const state = deserializeState(group.state);
        const leaves = leafEntriesFromState(state).filter(
          (e) => e.handle === this.handle && e.deviceId === deviceId,
        );
        if (leaves.length === 0) continue;
        await this.commitRemoveLeaves(group.conversationId, leaves.map((l) => l.leafIndex));
        removed += leaves.length;
      } catch {
        // Continue with other conversations; a failed commit can be retried.
      }
    }
    return removed;
  }

  queueText(conversationId: string, text: string, attachments?: DmAttachment[]): DmOutboxItem {
    if (!this.store) throw new Error(tr('E2EE is not ready yet'));
    const item: DmOutboxItem = {
      id: newId('dmq'),
      conversationId,
      text,
      ts: Date.now(),
      ...(attachments && attachments.length > 0 ? { attachments } : {}),
    };
    this.store.dmOutbox.push(item);
    this.save();
    return item;
  }

  async flushOutbox(): Promise<boolean> {
    if (!this.initialized || !this.store || !this.context) return false;
    if (typeof navigator !== 'undefined' && !navigator.onLine) return false;
    if (this.flushingOutbox) return false;
    const store = this.store;
    if (store.dmOutbox.length === 0) return false;
    this.flushingOutbox = true;
    let changed = false;
    try {
      for (const item of [...store.dmOutbox]) {
        if (!store.groups[item.conversationId]) {
          store.dmOutbox = store.dmOutbox.filter((x) => x.id !== item.id);
          changed = true;
          this.save();
          continue;
        }
        try {
          await this.sendText(item.conversationId, item.text, item.attachments);
          store.dmOutbox = store.dmOutbox.filter((x) => x.id !== item.id);
          changed = true;
          this.save();
        } catch (err) {
          if ((err as any)?.status === 0) break;
          // Permanent protocol error: drop the queued item rather than blocking the queue.
          store.dmOutbox = store.dmOutbox.filter((x) => x.id !== item.id);
          changed = true;
          this.save();
        }
      }
    } finally {
      this.flushingOutbox = false;
    }
    return changed;
  }

  setCallSignalHandler(fn: ((signal: DmCallSignal, conversationId: string, sender: string) => void) | null): void {
    this.callHandler = fn;
  }

  async sendCallSignal(conversationId: string, signal: DmCallSignal): Promise<void> {
    const run = this.callSignalQueue.then(() => this.sendCallSignalNow(conversationId, signal));
    this.callSignalQueue = run.catch(() => {});
    return run;
  }

  private async sendCallSignalNow(conversationId: string, signal: DmCallSignal): Promise<void> {
    if (!this.initialized || !this.store || !this.context) throw new Error('E2EE is not ready yet');
    const store = this.store;
    const group = store.groups[conversationId];
    if (!group) throw new Error(tr('Conversation not found'));
    const state = deserializeState(group.state);
    const plaintext = utf8(JSON.stringify({ type: 'call', call: signal, ts: Date.now() }));
    const res = await createApplicationMessage({ context: this.context, state, message: plaintext });
    res.consumed.forEach(zeroOutUint8Array);
    const wire = encode(mlsMessageEncoder, res.message);
    const recipients = group.members.filter((m) => m !== this.handle);
    if (hasOtherOwnDevice(state, this.handle, this.deviceId) && !recipients.includes(this.handle)) {
      recipients.push(this.handle);
    }
    if (recipients.length === 0) recipients.push(group.peer);
    const ack = await this.api.sendEnvelope({
      conversation_id: conversationId,
      sequencer: group.sequencer,
      sender_device_id: this.deviceId,
      recipients,
      epoch: Number(res.newState.groupContext.epoch),
      content_type: 'application/mls',
      ciphertext: bytesToB64Url(wire),
    });
    const now = new Date().toISOString();
    group.state = serializeState(res.newState);
    group.epoch = Number(res.newState.groupContext.epoch);
    this.syncMembersFromState(group, res.newState);
    group.lastSeq = Math.max(group.lastSeq, ack.envelope_seq);
    group.updatedAt = now;
    if (!store.seenEnvelopeIds.includes(ack.envelope_id)) {
      store.seenEnvelopeIds.push(ack.envelope_id);
    }
    this.save();
  }

  async sendText(conversationId: string, text: string, attachments?: DmAttachment[]): Promise<void> {
    if (!this.initialized || !this.store || !this.context) throw new Error('E2EE is not ready yet');
    const store = this.store;
    const group = store.groups[conversationId];
    if (!group) throw new Error(tr('Conversation not found'));
    if (!text.trim() && (!attachments || attachments.length === 0)) return;
    const state = deserializeState(group.state);
    const ts = Date.now();
    const payloadObj: Record<string, unknown> = { type: 'text', text, ts };
    if (attachments && attachments.length > 0) payloadObj.attachments = attachments.slice(0, 10);
    const plaintext = utf8(JSON.stringify(payloadObj));
    const res = await createApplicationMessage({ context: this.context, state, message: plaintext });
    res.consumed.forEach(zeroOutUint8Array);
    const wire = encode(mlsMessageEncoder, res.message);
    const recipients = group.members.filter((m) => m !== this.handle);
    if (hasOtherOwnDevice(state, this.handle, this.deviceId) && !recipients.includes(this.handle)) {
      recipients.push(this.handle);
    }
    if (recipients.length === 0) recipients.push(group.peer);
    const ack = await this.api.sendEnvelope({
      conversation_id: conversationId,
      sequencer: group.sequencer,
      sender_device_id: this.deviceId,
      recipients,
      epoch: Number(res.newState.groupContext.epoch),
      content_type: 'application/mls',
      ciphertext: bytesToB64Url(wire),
    });
    const now = new Date().toISOString();
    group.state = serializeState(res.newState);
    group.epoch = Number(res.newState.groupContext.epoch);
    this.syncMembersFromState(group, res.newState);
    group.lastSeq = Math.max(group.lastSeq, ack.envelope_seq);
    group.updatedAt = now;
    group.messages.push({
      id: ack.envelope_id,
      conversationId,
      sender: this.handle,
      text,
      ts,
      mine: true,
      ...(attachments && attachments.length > 0 ? { attachments: attachments.slice(0, 10) } : {}),
    });
    if (!store.seenEnvelopeIds.includes(ack.envelope_id)) {
      store.seenEnvelopeIds.push(ack.envelope_id);
    }
    this.save();
  }

  private async tryJoinWelcome(env: EncryptedEnvelope, welcome: any): Promise<boolean> {
    const store = this.store!;
    for (let i = 0; i < store.keyPackages.length; i++) {
      const kp = store.keyPackages[i];
      try {
        const pub = decode(keyPackageDecoder, b64UrlToBytes(kp.publicKey));
        const priv = decode(privateKeyPackageDecoder, b64UrlToBytes(kp.privateKey));
        if (!pub || !priv) continue;
        const state: any = await joinGroup({
          context: this.context,
          welcome,
          keyPackage: pub,
          privateKeys: priv,
        });
        if (!kp.lastResort) {
          store.keyPackages.splice(i, 1);
        }
        const now = new Date().toISOString();
        const members = Array.from(new Set([...memberHandlesFromState(state), env.sender, this.handle]));
        store.groups[env.conversation_id] = {
          conversationId: env.conversation_id,
          sequencer: env.sequencer,
          members,
          state: serializeState(state),
          epoch: Number(state.groupContext.epoch),
          lastSeq: env.envelope_seq,
          peer: env.sender,
          messages: [],
          createdAt: now,
          updatedAt: now,
        };
        this.save();
        return true;
      } catch {
        // try next key package
      }
    }
    return false;
  }

  private async processEnvelope(env: EncryptedEnvelope): Promise<boolean> {
    const store = this.store!;
    if (!store || !this.context) return false;
    const decoded: any = decode(mlsMessageDecoder, b64UrlToBytes(env.ciphertext));
    if (!decoded) return false;
    if (decoded.wireformat === wireformats.mls_welcome) {
      if (store.groups[env.conversation_id]) return false;
      return this.tryJoinWelcome(env, decoded.welcome);
    }
    if (
      decoded.wireformat !== wireformats.mls_private_message &&
      decoded.wireformat !== wireformats.mls_public_message
    ) {
      return false;
    }
    const group = store.groups[env.conversation_id];
    if (!group) return false;
    const state = deserializeState(group.state);
    const res = await processMessage({ context: this.context, state, message: decoded });
    res.consumed.forEach(zeroOutUint8Array);
    const now = new Date().toISOString();
    const nextState: any = res.newState;
    group.state = serializeState(nextState);
    group.epoch = Number(nextState.groupContext.epoch);
    this.syncMembersFromState(group, nextState);
    group.lastSeq = Math.max(group.lastSeq, env.envelope_seq);
    group.updatedAt = now;
    if (res.kind === 'applicationMessage') {
      let payload: any = null;
      try {
        payload = JSON.parse(fromUtf8(res.message));
      } catch {
        payload = null;
      }
      if (
        payload &&
        payload.type === 'call' &&
        payload.call &&
        typeof payload.call.call_id === 'string' &&
        typeof payload.call.action === 'string' &&
        ['offer', 'answer', 'ice', 'hangup', 'decline', 'busy'].includes(payload.call.action)
      ) {
        const signal: DmCallSignal = {
          call_id: payload.call.call_id.slice(0, 128),
          action: payload.call.action,
          ...(payload.call.media === 'audio' || payload.call.media === 'video' ? { media: payload.call.media } : {}),
          ...(typeof payload.call.sdp === 'string' ? { sdp: payload.call.sdp.slice(0, 65536) } : {}),
          ...(payload.call.candidate && typeof payload.call.candidate === 'object'
            ? { candidate: payload.call.candidate as RTCIceCandidateInit }
            : {}),
        };
        try {
          this.callHandler?.(signal, env.conversation_id, env.sender);
        } catch (err) {
          console.warn('linoa e2ee: call signal handler failed', err);
        }
      } else if (payload && payload.type === 'text' && typeof payload.text === 'string') {
        const attachments = sanitizeDmAttachments(payload.attachments);
        const msg: DmMessage = {
          id: env.envelope_id,
          conversationId: env.conversation_id,
          sender: env.sender,
          text: payload.text,
          ts: typeof payload.ts === 'number' ? payload.ts : Date.now(),
          mine: env.sender === this.handle,
          ...(attachments ? { attachments } : {}),
        };
        if (!group.messages.some((m) => m.id === msg.id)) {
          group.messages.push(msg);
        }
        group.updatedAt = now;
      }
    }
    this.save();
    return true;
  }

  async poll(): Promise<boolean> {
    if (!this.initialized || !this.store || !this.context) return false;
    if (this.polling) return false;
    this.polling = true;
    try {
      return await this.pollInner();
    } finally {
      this.polling = false;
    }
  }

  private async pollInner(): Promise<boolean> {
    const store = this.store!;
    let changed = false;
    const res = await this.api.pullEnvelopes(store.mailboxCursor || undefined);
    const envelopes = res.envelopes ?? [];
    const seen = new Set(store.seenEnvelopeIds);
    const ackIds: string[] = [];
    const sorted = [...envelopes].sort((a, b) => a.envelope_seq - b.envelope_seq);
    for (const env of sorted) {
      if (seen.has(env.envelope_id)) {
        if (!ackIds.includes(env.envelope_id)) ackIds.push(env.envelope_id);
        continue;
      }
      try {
        const did = await this.processEnvelope(env);
        if (did) changed = true;
      } catch (err) {
        console.warn('linoa e2ee: failed to process envelope', env.envelope_id, err);
      }
      seen.add(env.envelope_id);
      store.seenEnvelopeIds.push(env.envelope_id);
      ackIds.push(env.envelope_id);
    }
    if (store.seenEnvelopeIds.length > 500) {
      store.seenEnvelopeIds = store.seenEnvelopeIds.slice(-500);
    }
    if (res.next_cursor && res.next_cursor !== store.mailboxCursor) {
      store.mailboxCursor = res.next_cursor;
    }
    if (ackIds.length > 0) {
      try {
        await this.api.ackEnvelopes(ackIds);
      } catch {
        // will retry on next poll if the cursor still returns them
      }
    }
    this.save();
    return changed;
  }
}
