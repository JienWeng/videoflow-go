/** Format a dollar amount consistently across studio and cost views. */
export function usd(
  value: number,
  opts?: { digits?: number; underCent?: boolean; trimTrailingZero?: boolean }
): string {
  if (opts?.underCent && value > 0 && value < 0.01) return 'under $0.01';
  const s = '$' + value.toFixed(opts?.digits ?? 2);
  return opts?.trimTrailingZero ? s.replace(/0$/, '') : s;
}

/** Format seconds on the timeline as M:SS(.d...). */
export function fmtTimestamp(seconds: number, decimals = 2): string {
  const safe = Number.isFinite(seconds) && seconds > 0 ? seconds : 0;
  return `${Math.floor(safe / 60)}:${(safe % 60).toFixed(decimals).padStart(decimals + 3, '0')}`;
}

/** Human-friendly relative timestamp (e.g., "12s ago", "3h ago", "2d ago"). */
export function relativeTime(iso: string | null | undefined, nowMs = Date.now()): string {
  if (!iso) return '';
  const t = new Date(iso.endsWith('Z') ? iso : iso + 'Z').getTime();
  if (Number.isNaN(t)) return '';
  const s = Math.max(0, Math.round((nowMs - t) / 1000));
  if (s < 60) return `${s}s ago`;
  const m = Math.floor(s / 60);
  if (m < 60) return `${m}m ago`;
  const h = Math.floor(m / 60);
  if (h < 24) return `${h}h ago`;
  return `${Math.round(h / 24)}d ago`;
}
