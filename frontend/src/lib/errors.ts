// Shared helpers for turning caught errors into text and actionable links the UI can show.

const NO_DETAIL = 'Something went wrong (no detail provided).';

export type ErrorAction = { label: string; href: string };

/**
 * The message carried by a caught value: an Error's message, a string as-is,
 * or `fallback` when there is nothing usable.
 */
export function errorMessage(e: unknown, fallback = NO_DETAIL): string {
  if (typeof e === 'string') return e || fallback;
  if (e && typeof e === 'object' && 'message' in e && typeof e.message === 'string') return e.message || fallback;
  return fallback;
}

/**
 * Map a raw provider/transport error onto a short, human-friendly line.
 * Falls back to the original text (capped) when nothing matches, so a real
 * message is never hidden; only the noisy ones are softened.
 */
export function friendlyError(e: unknown, fallback = NO_DETAIL): string {
  const text = errorMessage(e, '').trim();
  if (!text) return fallback;
  const t = text.toLowerCase();
  const has = (...needles: string[]) => needles.some(n => t.includes(n));
  if (has('timeout', 'timed out')) return 'The provider took too long to respond — try again.';
  if (has('rate limit', 'too many requests') || /\b429\b/.test(t))
    return 'Rate limited by the provider — wait a moment and retry.';
  if (
    has('out of credit', 'out of balance', 'no balance left', 'quota exceeded', 'insufficient balance') ||
    /\b402\b/.test(t) ||
    (has('insufficient') && has('balance', 'credit', 'quota'))
  ) {
    return 'The provider account is out of credit/quota — check balance or billing in Settings.';
  }
  if (has('unauthorized', 'api key', 'forbidden', 'did not accept this key') || /\b(401|403)\b/.test(t))
    return 'Provider rejected the API key — check AI connections in Settings.';
  if (has('content') && has('policy', 'moderation', 'blocked', 'safety'))
    return 'The prompt was blocked by the provider content filter.';
  if (has('download failed')) return 'The finished video could not be downloaded — try again.';
  if (has('ffmpeg', 'no frames')) return 'Could not process the video file — try checking or re-rendering the scene clip.';
  if (has('connection', 'network', 'econn', 'failed to fetch'))
    return 'Network error reaching the provider — check the connection.';
  if (has('internal server error', 'bad gateway') || /\b(500|502|503|504)\b/.test(t))
    return 'The provider had a server error — try again shortly.';
  // Unknown: surface the original, capped so compact lists stay tidy.
  return text.length > 160 ? text.slice(0, 157) + '…' : text;
}

/**
 * Return an actionable Settings/recovery link when an error points to a fixable
 * configuration, billing, AI session, or interrupted-request state.
 */
export function errorAction(e: unknown): ErrorAction | null {
  if (e && typeof e === 'object') {
    const rec = e as { code?: unknown; recovery_url?: unknown };
    if (rec.code === 'interrupted_request') {
      return {
        label: 'Review interrupted request',
        href: typeof rec.recovery_url === 'string' && rec.recovery_url ? rec.recovery_url : '/settings#advanced'
      };
    }
  }
  const t = errorMessage(e, '').toLowerCase();
  if (!t) return null;
  if (t.includes('signed out') || t.includes('no local session') || t.includes('ai session')) {
    return { label: 'Open AI setup', href: '/settings#ai' };
  }
  if (
    t.includes('api key') ||
    t.includes('not configured') ||
    t.includes('no balance') ||
    t.includes('out of credit') ||
    t.includes('quota exceeded') ||
    t.includes('insufficient') ||
    t.includes('did not accept this key') ||
    /\b(401|402|403)\b/.test(t)
  ) {
    return { label: 'Open Settings', href: '/settings#providers' };
  }
  if (t.includes('interrupted') && t.includes('activity')) {
    return { label: 'Review interrupted requests', href: '/settings#advanced' };
  }
  return null;
}
