import { useCallback, useEffect, useRef, useState } from 'react';
import { Api, ApiError } from './api';
import { AssetImage } from './AssetImage';
import { useI18n } from './i18n';
import type { Community, CommunityAssets, CustomAsset } from './types';

const MAX_ASSET_BYTES = 512 * 1024;
const ASSET_NAME_RE = /^[a-z0-9_]{2,32}$/;
const ALLOWED_IMAGE_TYPES = ['image/png', 'image/jpeg', 'image/webp', 'image/gif'];

export function CommunityAssetsSection({
  api,
  community,
  canManage,
  showToast,
  onChanged,
}: {
  api: Api;
  community: Community;
  canManage: boolean;
  showToast: (msg: string) => void;
  onChanged?: () => void;
}) {
  const { t: tr } = useI18n();
  const [assets, setAssets] = useState<CommunityAssets>({ emojis: [], stickers: [] });
  const [loaded, setLoaded] = useState(false);
  const [tab, setTab] = useState<'emoji' | 'sticker'>('emoji');
  const [name, setName] = useState('');
  const [file, setFile] = useState<File | null>(null);
  const [busy, setBusy] = useState(false);
  const [deletingId, setDeletingId] = useState<string | null>(null);
  const fileInputRef = useRef<HTMLInputElement | null>(null);

  const reload = useCallback(async () => {
    try {
      const res = await api.listCommunityAssets(community.community_id);
      setAssets({ emojis: res.emojis ?? [], stickers: res.stickers ?? [] });
    } catch (err) {
      if (err instanceof ApiError) showToast(err.message);
    } finally {
      setLoaded(true);
    }
  }, [api, community.community_id, showToast]);

  useEffect(() => {
    setLoaded(false);
    void reload();
  }, [reload]);

  async function create() {
    if (!canManage || busy) return;
    const normalized = name.trim().toLowerCase();
    if (!ASSET_NAME_RE.test(normalized)) {
      showToast(tr('Name must be 2–32 lowercase letters, digits, or underscores'));
      return;
    }
    if (!file) {
      showToast(tr('Choose an image file first'));
      return;
    }
    if (!ALLOWED_IMAGE_TYPES.includes(file.type)) {
      showToast(tr('Image must be PNG, JPEG, WebP, or GIF'));
      return;
    }
    if (file.size > MAX_ASSET_BYTES) {
      showToast(tr('Image must be 512 KiB or smaller'));
      return;
    }
    setBusy(true);
    try {
      const ref = await api.uploadAttachment(file);
      await api.createCommunityAsset(community.community_id, {
        kind: tab,
        name: normalized,
        attachment_id: ref.attachment_id,
      });
      setName('');
      setFile(null);
      if (fileInputRef.current) fileInputRef.current.value = '';
      await reload();
      onChanged?.();
      showToast(
        tab === 'emoji'
          ? tr('Custom emoji :{name}: created', { name: normalized })
          : tr('Sticker :{name}: created', { name: normalized }),
      );
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to create custom asset'));
    } finally {
      setBusy(false);
    }
  }

  async function remove(asset: CustomAsset) {
    if (!canManage || deletingId) return;
    if (!window.confirm(tr('Delete {name}? Messages using it will show the shortcode instead.', { name: `:${asset.name}:` }))) {
      return;
    }
    setDeletingId(asset.asset_id);
    try {
      await api.deleteCommunityAsset(community.community_id, asset.asset_id);
      setAssets((cur) => ({
        emojis: cur.emojis.filter((a) => a.asset_id !== asset.asset_id),
        stickers: cur.stickers.filter((a) => a.asset_id !== asset.asset_id),
      }));
      onChanged?.();
      showToast(tr('Custom asset deleted'));
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : tr('Failed to delete custom asset'));
    } finally {
      setDeletingId(null);
    }
  }

  const list = tab === 'emoji' ? assets.emojis : assets.stickers;

  return (
    <section className="settings-section">
      <h3>{tr('Custom emoji & stickers')}</h3>
      <p className="field-hint">
        {tr('Members can use custom emoji anywhere in a message and send stickers from the composer. Type :name: to include an emoji.')}
      </p>

      <div className="asset-tabs" role="tablist">
        <button
          type="button"
          role="tab"
          aria-selected={tab === 'emoji'}
          className={tab === 'emoji' ? 'active' : ''}
          onClick={() => setTab('emoji')}
        >
          {tr('Custom emoji')} ({assets.emojis.length})
        </button>
        <button
          type="button"
          role="tab"
          aria-selected={tab === 'sticker'}
          className={tab === 'sticker' ? 'active' : ''}
          onClick={() => setTab('sticker')}
        >
          {tr('Stickers')} ({assets.stickers.length})
        </button>
      </div>

      {!loaded && <p className="field-hint">{tr('Loading…')}</p>}
      {loaded && list.length === 0 && (
        <p className="field-hint">{tab === 'emoji' ? tr('No custom emoji yet.') : tr('No stickers yet.')}</p>
      )}
      {loaded && list.length > 0 && (
        <div className="asset-grid">
          {list.map((asset) => (
            <div className="asset-card" key={asset.asset_id}>
              <div className={`asset-card-preview asset-card-preview-${asset.kind}`}>
                <AssetImage api={api} communityId={community.community_id} asset={asset} variant="preview" />
              </div>
              <div className="asset-card-meta">
                <span className="asset-card-name">:{asset.name}:</span>
                <span className="asset-card-author">{asset.created_by}</span>
              </div>
              {canManage && (
                <button
                  type="button"
                  className="secondary small asset-delete-btn"
                  disabled={deletingId === asset.asset_id}
                  title={tr('Delete custom asset')}
                  onClick={() => remove(asset)}
                >
                  {deletingId === asset.asset_id ? '…' : tr('Delete')}
                </button>
              )}
            </div>
          ))}
        </div>
      )}

      {canManage && (
        <div className="asset-create-form">
          <label>
            {tab === 'emoji' ? tr('Emoji name') : tr('Sticker name')}
            <input
              value={name}
              onChange={(e) => setName(e.target.value.toLowerCase())}
              onKeyDown={(e) => {
                if (e.key === 'Enter') {
                  e.preventDefault();
                  void create();
                }
              }}
              placeholder={tr('e.g. party')}
              maxLength={32}
              pattern="[a-z0-9_]{2,32}"
            />
          </label>
          <input
            ref={fileInputRef}
            type="file"
            accept={ALLOWED_IMAGE_TYPES.join(',')}
            style={{ display: 'none' }}
            onChange={(e) => setFile(e.target.files?.[0] ?? null)}
          />
          <button type="button" className="secondary small" disabled={busy} onClick={() => fileInputRef.current?.click()}>
            {file ? file.name : tr('Choose image')}
          </button>
          <button
            type="button"
            className="primary small"
            disabled={busy || !name.trim() || !file}
            onClick={() => void create()}
          >
            {busy ? tr('Uploading…') : tab === 'emoji' ? tr('Add emoji') : tr('Add sticker')}
          </button>
        </div>
      )}
      {canManage && (
        <p className="field-hint">
          {tr('Use :name: in a message. Lowercase letters, digits, and underscores (2–32 characters). PNG, JPEG, WebP, or GIF up to 512 KiB.')}
        </p>
      )}
    </section>
  );
}
