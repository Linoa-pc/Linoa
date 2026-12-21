import React from 'react';
import ReactDOM from 'react-dom/client';
import App from './App';
import { applyStoredAppearance } from './appearance';
import '@fontsource-variable/inter';
import '@fontsource-variable/bricolage-grotesque';
import './styles.css';

applyStoredAppearance();

ReactDOM.createRoot(document.getElementById('root')!).render(
  <React.StrictMode>
    <App />
  </React.StrictMode>,
);

// Register the PWA service worker in production builds only (Vite dev server
// should not cache modules behind the developer's back).
if (import.meta.env.PROD && 'serviceWorker' in navigator) {
  window.addEventListener('load', () => {
    navigator.serviceWorker.register('/sw.js', { updateViaCache: 'none' }).catch((err) => {
      console.warn('Linoa: service worker registration failed', err);
    });
  });
}
