/**
 * Theme plumbing shared by +layout and the Settings appearance toggle.
 *
 * The source of truth is localStorage['videoflow.theme'] which is one of
 * 'light' | 'dark' | 'system' (default 'dark', so the app keeps its current
 * look when nothing is set). app.html applies the saved value before first
 * paint to avoid a flash; this module keeps the <html> class in sync while the
 * app is running and lets any surface change the preference.
 *
 * Cross-component sync: writing the preference dispatches a window
 * 'videoflow:theme' event (same-tab) — the native 'storage' event only fires
 * in *other* tabs — so the Settings toggle, response code blocks, and the layout
 * stay in agreement without importing each other.
 */

export type Theme = 'light' | 'dark' | 'system';

export const THEME_KEY = 'videoflow.theme';
const THEME_EVENT = 'videoflow:theme';

/** Read the saved preference, defaulting to dark. SSR-safe (returns 'dark'). */
export function getTheme(): Theme {
  if (typeof localStorage === 'undefined') return 'dark';
  const v = localStorage.getItem(THEME_KEY);
  return v === 'light' || v === 'dark' || v === 'system' ? v : 'dark';
}

/** Resolve a preference to whether the dark class should be on <html>. */
function isDark(theme: Theme): boolean {
  if (theme === 'system') {
    return (
      typeof window !== 'undefined' &&
      window.matchMedia('(prefers-color-scheme: dark)').matches
    );
  }
  return theme === 'dark';
}

type Subscriber = (dark: boolean) => void;
const subscribers = new Set<Subscriber>();
let darkValue = true;

function notifyDark(theme: Theme = getTheme()) {
  darkValue = isDark(theme);
  for (const fn of subscribers) fn(darkValue);
}

/** Reactive dark-mode store backed by theme preferences and system media changes. */
export const darkTheme = {
  subscribe(fn: Subscriber): () => void {
    if (typeof window !== 'undefined') darkValue = isDark(getTheme());
    fn(darkValue);
    subscribers.add(fn);
    return () => {
      subscribers.delete(fn);
    };
  }
};

/** Toggle the <html> dark class (and attribute) to match a preference. */
export function applyTheme(theme: Theme = getTheme()): void {
  if (typeof document !== 'undefined') {
    document.documentElement.setAttribute('data-theme', theme);
    document.documentElement.classList.toggle('dark', isDark(theme));
  }
  notifyDark(theme);
}

/** Persist a preference, apply it, and notify same-tab listeners. */
export function setTheme(theme: Theme): void {
  if (typeof localStorage !== 'undefined') {
    try {
      localStorage.setItem(THEME_KEY, theme);
    } catch {
      /* Keep running cleanly when storage is unavailable. */
    }
  }
  applyTheme(theme);
  if (typeof window !== 'undefined') {
    window.dispatchEvent(new CustomEvent<Theme>(THEME_EVENT, { detail: theme }));
  }
}

/**
 * Keep <html> in sync with the preference for the lifetime of the page:
 * reacts to same-tab writes (setTheme), other-tab writes (storage) and — when
 * the preference is 'system' — OS scheme changes. Returns an unsubscribe.
 */
export function watchTheme(): () => void {
  if (typeof window === 'undefined') return () => {};
  applyTheme();

  const onPref = () => applyTheme();
  const onStorage = (e: StorageEvent) => {
    if (e.key === THEME_KEY) applyTheme();
  };
  const media = window.matchMedia('(prefers-color-scheme: dark)');
  const onMedia = () => {
    if (getTheme() === 'system') applyTheme('system');
  };

  window.addEventListener(THEME_EVENT, onPref);
  window.addEventListener('storage', onStorage);
  media.addEventListener('change', onMedia);

  return () => {
    window.removeEventListener(THEME_EVENT, onPref);
    window.removeEventListener('storage', onStorage);
    media.removeEventListener('change', onMedia);
  };
}
