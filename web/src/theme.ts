import { useCallback, useEffect, useState } from 'react';

export type ThemeFamily = 'classic' | 'material' | 'cupertino';
export type ThemeId = 'auto' | 'dark' | 'light' | 'ocean' | 'aurora' | 'mist' | 'glacier' | 'nebula';

export type ThemeDefinition = {
  id: ThemeId;
  label: string;
  description: string;
  family: ThemeFamily;
  scheme: 'dark' | 'light' | 'auto';
  /** [canvas, card, accent] — used for the picker swatch only. */
  swatch: [string, string, string];
};

export const THEMES: ThemeDefinition[] = [
  { id: 'auto', label: '跟随系统', description: '随操作系统在深色与浅色之间切换', family: 'classic', scheme: 'auto', swatch: ['#0a0e15', '#f3f5f9', '#22d3ee'] },
  { id: 'dark', label: '深色', description: '默认 · 低亮度的控制台风格', family: 'classic', scheme: 'dark', swatch: ['#0a0e15', '#131a25', '#22d3ee'] },
  { id: 'light', label: '浅色', description: '高对比度的明亮界面', family: 'classic', scheme: 'light', swatch: ['#f3f5f9', '#ffffff', '#0284c7'] },
  { id: 'ocean', label: '深海', description: 'Material You · 深蓝色调', family: 'material', scheme: 'dark', swatch: ['#0f1419', '#253a52', '#9ecaff'] },
  { id: 'aurora', label: '极光', description: 'Material You · 青绿色调', family: 'material', scheme: 'dark', swatch: ['#0c1414', '#1d4741', '#5fdbc6'] },
  { id: 'mist', label: '晨雾', description: 'Material You · 浅色冷蓝', family: 'material', scheme: 'light', swatch: ['#eef3f7', '#c9e6ff', '#00658e'] },
  { id: 'glacier', label: '冰川', description: 'Apple 风格 · 浅色毛玻璃', family: 'cupertino', scheme: 'light', swatch: ['#dcecff', '#ffffff', '#007aff'] },
  { id: 'nebula', label: '星云', description: 'Apple 风格 · 深色靛蓝毛玻璃', family: 'cupertino', scheme: 'dark', swatch: ['#14123a', '#2a2a44', '#7d7aff'] },
];

const STORAGE_KEY = 'u2_theme';

export function isThemeId(value: unknown): value is ThemeId {
  return typeof value === 'string' && THEMES.some((t) => t.id === value);
}

export function themeDefinition(id: ThemeId): ThemeDefinition {
  return THEMES.find((t) => t.id === id) || THEMES[1];
}

function systemPrefersLight(): boolean {
  try {
    return typeof window !== 'undefined' && window.matchMedia?.('(prefers-color-scheme: light)').matches === true;
  } catch {
    return false;
  }
}

/** Resolves 'auto' to a concrete palette. */
export function resolveTheme(id: ThemeId): Exclude<ThemeId, 'auto'> {
  if (id !== 'auto') return id;
  return systemPrefersLight() ? 'light' : 'dark';
}

export function loadTheme(): ThemeId {
  try {
    const saved = localStorage.getItem(STORAGE_KEY);
    if (isThemeId(saved)) return saved;
  } catch {
    /* storage unavailable */
  }
  return 'dark';
}

export function applyTheme(id: ThemeId) {
  if (typeof document === 'undefined') return;
  const concrete = resolveTheme(id);
  const def = themeDefinition(concrete);
  const root = document.documentElement;
  root.dataset.theme = concrete;
  root.dataset.family = def.family;
  const meta = document.querySelector('meta[name="theme-color"]');
  if (meta) {
    const canvas = getComputedStyle(root).getPropertyValue('--bg-canvas').trim();
    if (canvas) meta.setAttribute('content', canvas);
  }
}

export function useTheme(): [ThemeId, (id: ThemeId) => void] {
  const [theme, setThemeState] = useState<ThemeId>(() => loadTheme());

  useEffect(() => {
    applyTheme(theme);
    try {
      localStorage.setItem(STORAGE_KEY, theme);
    } catch {
      /* storage unavailable */
    }
    if (theme !== 'auto' || typeof window === 'undefined' || !window.matchMedia) return;
    const mq = window.matchMedia('(prefers-color-scheme: light)');
    const onChange = () => applyTheme('auto');
    mq.addEventListener?.('change', onChange);
    return () => mq.removeEventListener?.('change', onChange);
  }, [theme]);

  const setTheme = useCallback((id: ThemeId) => setThemeState(id), []);
  return [theme, setTheme];
}
