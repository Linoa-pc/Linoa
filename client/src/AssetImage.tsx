import { useEffect, useState } from 'react';
import type { Api } from './api';
import type { CommunityAssets, CustomAsset } from './types';

export interface AssetRenderContext {
  api: Api;
  communityId: string;
  assets: CommunityAssets;
}

export function resolveAssetByName(ctx: AssetRenderContext | null | undefined, name: string): CustomAsset | null {
  if (!ctx) return null;
  const key = name.toLowerCase();
  return (
    ctx.assets.emojis.find((a) => a.name === key) ?? ctx.assets.stickers.find((a) => a.name === key) ?? null
  );
}

const assetUrlCache = new Map<string, Promise<string | null>>();

function loadAssetUrl(api: Api, communityId: string, asset: CustomAsset): Promise<string | null> {
  const key = `${api.baseUrl}|${communityId}|${asset.asset_id}|${asset.image.sha256}`;
  const existing = assetUrlCache.get(key);
  if (existing) return existing;
  const pending = api
    .fetchCommunityAssetImage(communityId, asset.asset_id)
    .then((blob) => URL.createObjectURL(blob))
    .catch(() => {
      assetUrlCache.delete(key);
      return null;
    });
  assetUrlCache.set(key, pending);
  return pending;
}

export function AssetImage({
  api,
  communityId,
  asset,
  variant = 'inline',
}: {
  api: Api;
  communityId: string;
  asset: CustomAsset;
  variant?: 'inline' | 'message-sticker' | 'preview';
}) {
  const [url, setUrl] = useState<string | null>(null);
  const [failed, setFailed] = useState(false);
  const shortcode = `:${asset.name}:`;

  useEffect(() => {
    let cancelled = false;
    setUrl(null);
    setFailed(false);
    void loadAssetUrl(api, communityId, asset).then((next) => {
      if (cancelled) return;
      if (next) setUrl(next);
      else setFailed(true);
    });
    return () => {
      cancelled = true;
    };
  }, [api, communityId, asset.asset_id, asset.image.sha256]);

  if (!url || failed) {
    return <span className={`custom-asset-fallback asset-${variant}`}>{shortcode}</span>;
  }
  return (
    <img
      className={`custom-asset asset-${variant} asset-${asset.kind}`}
      src={url}
      alt={shortcode}
      title={shortcode}
      draggable={false}
    />
  );
}
