/** HTTP client for the Go backend. */

// Follow the page's hostname (localhost vs 127.0.0.1 are different origins —
// using the same host keeps CORS consistent however the app was opened).
export const API_BASE =
  (import.meta as { env?: Record<string, string> }).env?.VITE_API_BASE ??
  (typeof window !== 'undefined'
    ? ['5173', '4173'].includes(window.location.port)
      ? `http://${window.location.hostname}:8000`
      : `${window.location.origin}/api`
    : 'http://localhost:8000');

import type { MissingPrerequisite } from './api-types';

export class APIError extends Error {
  status: number;
  code?: string;
  log?: string;
  missing?: MissingPrerequisite[];
  recovery_url?: string;
  project_id?: string;
  constructor(
    status: number,
    message: string,
    code?: string,
    extra?: { log?: string; missing?: MissingPrerequisite[]; recovery_url?: string; project_id?: string }
  ) {
    super(`${status}: ${message}`);
    this.name = 'APIError';
    this.status = status;
    this.code = code;
    this.log = extra?.log;
    this.missing = extra?.missing;
    this.recovery_url = extra?.recovery_url;
    this.project_id = extra?.project_id;
  }
}

async function handle<T>(resp: Response): Promise<T> {
  if (!resp.ok) {
    const text = await resp.text();
    let detail: unknown = text || resp.statusText;
    let code: string | undefined;
    let log: string | undefined;
    let missing: MissingPrerequisite[] | undefined;
    let recovery_url: string | undefined;
    let project_id: string | undefined;
    // The web server answers with an HTML page while the app restarts; say that plainly.
    if ([502, 503, 504].includes(resp.status) && /^\s*</.test(text))
      detail = 'VideoFlow is restarting. Wait a few seconds and try again; nothing was lost.';
    else
      try {
        const body = JSON.parse(text);
        detail = body.detail ?? body.error ?? JSON.stringify(body);
        code = typeof body.code === 'string' ? body.code : undefined;
        log = typeof body.log === 'string' ? body.log : undefined;
        missing = Array.isArray(body.missing) ? (body.missing as MissingPrerequisite[]) : undefined;
        recovery_url = typeof body.recovery_url === 'string' ? body.recovery_url : undefined;
        project_id = typeof body.project_id === 'string' ? body.project_id : undefined;
      } catch {
        /* plain-text backend error is already useful */
      }
    throw new APIError(resp.status, formatDetail(detail), code, { log, missing, recovery_url, project_id });
  }
  return resp.json() as Promise<T>;
}

function formatDetail(detail: unknown): string {
  if (Array.isArray(detail)) {
    return detail
      .map((item: { loc?: unknown; msg?: unknown } | null) => {
        const loc = Array.isArray(item?.loc)
          ? item.loc
              .filter((part: unknown) => part !== 'body')
              .map(String)
              .join('.')
          : '';
        const message = typeof item?.msg === 'string' ? item.msg : JSON.stringify(item);
        return loc ? `${loc}: ${message}` : message;
      })
      .join('; ');
  }
  if (detail && typeof detail === 'object') return JSON.stringify(detail);
  return String(detail);
}

function request<T>(method: string, path: string, body?: unknown): Promise<T> {
  return fetch(`${API_BASE}${path}`, {
    method,
    ...(body === undefined ? {} : { headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) })
  }).then(r => handle<T>(r));
}

const inFlightGet = new Map<string, Promise<unknown>>();

function cloneValue<T>(value: T): T {
  if (typeof structuredClone === 'function') {
    try {
      return structuredClone(value);
    } catch {
      /* fallback below */
    }
  }
  return value === undefined ? value : (JSON.parse(JSON.stringify(value)) as T);
}

/** Response bodies are typed by the caller: `get<Scene[]>('/scenes')`.
 * Concurrent identical GET calls share one in-flight request while cloning
 * results so separate components never alias mutable state.
 */
export function get<T = unknown>(path: string): Promise<T> {
  const existing = inFlightGet.get(path);
  if (existing) {
    return existing.then(val => cloneValue(val as T));
  }
  const req = request<T>('GET', path).finally(() => {
    inFlightGet.delete(path);
  });
  inFlightGet.set(path, req);
  return req.then(val => cloneValue(val));
}

// Keep the same request key after a lost response, including page reloads.
async function localPost<T>(path: string, body?: unknown): Promise<T> {
  const payload = body === undefined ? undefined : JSON.stringify(body);
  const bytes = new TextEncoder().encode(path + ':' + (payload ?? ''));
  let fingerprint: string;
  if (crypto.subtle) {
    const hash = await crypto.subtle.digest('SHA-256', bytes);
    fingerprint = Array.from(new Uint8Array(hash), b => b.toString(16).padStart(2, '0')).join('');
  } else {
    let hash = 14695981039346656037n;
    for (const b of bytes) hash = BigInt.asUintN(64, (hash ^ BigInt(b)) * 1099511628211n);
    fingerprint = hash.toString(16);
  }
  const slot = 'VideoFlow.pending.' + fingerprint;
  const newKey = () => {
    const bytes = crypto.getRandomValues(new Uint8Array(16));
    return Array.from(bytes, b => b.toString(16).padStart(2, '0')).join('');
  };
  let key: string;
  try {
    key = sessionStorage.getItem(slot) || newKey();
    sessionStorage.setItem(slot, key);
  } catch {
    key = newKey();
  }
  const response = await fetch(`${API_BASE}${path}`, {
    method: 'POST',
    headers: { ...(payload === undefined ? {} : { 'Content-Type': 'application/json' }), 'Idempotency-Key': key },
    body: payload
  });
  try {
    sessionStorage.removeItem(slot);
  } catch {
    /* storage may be unavailable */
  }
  return handle<T>(response);
}
export const post = <T = unknown>(path: string, body?: unknown): Promise<T> => localPost<T>(path, body);

export const put = <T = unknown>(path: string, body: unknown): Promise<T> => request<T>('PUT', path, body);

export const patch = <T = unknown>(path: string, body: unknown): Promise<T> => request<T>('PATCH', path, body);

export const del = <T = unknown>(path: string, body?: unknown): Promise<T> => request<T>('DELETE', path, body);

export const upload = <T = unknown>(path: string, form: FormData): Promise<T> =>
  fetch(`${API_BASE}${path}`, { method: 'POST', body: form }).then(r => handle<T>(r));

/** Map a stored file_path (absolute or relative) onto the /storage mount. */
export function mediaUrl(filePath: string | null | undefined): string | null {
  if (!filePath) return null;
  const i = filePath.indexOf('storage/');
  if (i < 0) return null;
  return `${API_BASE}/${filePath.slice(i)}`;
}

/** Thumbnail URL for stored images or videos, served as a cached resized JPEG. */
export function thumbUrl(filePath: string | null | undefined, width = 320): string | null {
  const base = mediaUrl(filePath);
  if (!base) return null;
  if (isImage(filePath) || isVideo(filePath)) {
    const sep = base.includes('?') ? '&' : '?';
    return `${base}${sep}w=${width}`;
  }
  return base;
}

export const isImage = (p: string | null | undefined) => !!p && /\.(png|jpe?g|webp|gif)$/i.test(p);
export const isVideo = (p: string | null | undefined) => !!p && /\.(mp4|webm|mov)$/i.test(p);
export const isAudio = (p: string | null | undefined) => !!p && /\.(mp3|m4a|aac|wav|ogg|flac|opus)$/i.test(p);
