import { defineConfig, type Plugin } from 'vite';
import react from '@vitejs/plugin-react';
import { existsSync, readdirSync, readFileSync, writeFileSync } from 'node:fs';
import { resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

// Injects the hashed production assets into the service worker copied from
// public/sw.js so the app shell is fully precached and works offline.
function pwaPrecache(): Plugin {
  return {
    name: 'linoa-pwa-precache',
    apply: 'build',
    closeBundle() {
      const root = fileURLToPath(new URL('.', import.meta.url));
      const dist = resolve(root, 'dist');
      const assetsDir = resolve(dist, 'assets');
      const swPath = resolve(dist, 'sw.js');
      if (!existsSync(assetsDir) || !existsSync(swPath)) return;
      const assets = readdirSync(assetsDir)
        .filter((name) => /\.(js|css|woff2)$/.test(name))
        .sort()
        .map((name) => `/assets/${name}`);
      const buildId = Date.now().toString(36);
      const sw = readFileSync(swPath, 'utf8')
        .replace('__BUILD_ID__', buildId)
        .replace('"__PRECACHE_ASSETS__"', JSON.stringify(assets));
      writeFileSync(swPath, sw);
    },
  };
}

export default defineConfig({
  plugins: [react(), pwaPrecache()],
  server: {
    port: 5173,
    strictPort: true,
  },
});
