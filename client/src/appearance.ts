export type ThemeName = 'dark' | 'amoled' | 'light';
export type AccentName = 'mint' | 'violet' | 'amber' | 'rose' | 'blue';
export type DensityName = 'comfortable' | 'compact';

export interface Appearance {
  theme: ThemeName;
  accent: AccentName;
  density: DensityName;
}

const KEY = 'linoa.appearance.v1';

const DEFAULT_APPEARANCE: Appearance = {
  theme: 'dark',
  accent: 'mint',
  density: 'comfortable',
};

export function loadAppearance(): Appearance {
  try {
    const raw = localStorage.getItem(KEY);
    if (!raw) return { ...DEFAULT_APPEARANCE };
    const parsed = JSON.parse(raw) as Partial<Appearance>;
    return {
      theme: parsed.theme === 'amoled' ? 'amoled' : parsed.theme === 'light' ? 'light' : 'dark',
      accent:
        parsed.accent === 'violet' || parsed.accent === 'amber' || parsed.accent === 'rose' || parsed.accent === 'blue'
          ? parsed.accent
          : 'mint',
      density: parsed.density === 'compact' ? 'compact' : 'comfortable',
    };
  } catch {
    return { ...DEFAULT_APPEARANCE };
  }
}

const THEME_COLORS: Record<ThemeName, string> = {
  dark: '#07080a',
  amoled: '#000000',
  light: '#f4f5f7',
};

export function applyAppearance(a: Appearance): void {
  if (typeof document === 'undefined') return;
  const root = document.documentElement;
  root.dataset.theme = a.theme;
  root.dataset.accent = a.accent;
  root.dataset.density = a.density;
  const meta = document.querySelector('meta[name="theme-color"]');
  if (meta) meta.setAttribute('content', THEME_COLORS[a.theme]);
}

export function saveAppearance(a: Appearance): void {
  try {
    localStorage.setItem(KEY, JSON.stringify(a));
  } catch {
    // ignore storage errors
  }
  applyAppearance(a);
}

export function applyStoredAppearance(): void {
  applyAppearance(loadAppearance());
}
