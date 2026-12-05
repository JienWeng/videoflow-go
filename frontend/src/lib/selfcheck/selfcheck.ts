import { DIRECTOR_ENGINE_NAMES } from '../director/session-state.ts';

export interface SelfCheckIssue {
  code: string;
  severity: 'low' | 'medium' | 'high';
  detail: string;
}

export interface HeardLine {
  text: string;
  heard: string;
  similarity: number;
  start: number | null;
  end: number | null;
  status: 'ok' | 'changed' | 'missing' | 'cut_off';
}

export interface SpeechCheck {
  lines: HeardLine[];
  heardLanguage: string;
  expectedLanguage: string;
  cost: number;
}

export interface SelfCheck {
  verdict: 'pass' | 'fix' | 'fail';
  score: number;
  issues: SelfCheckIssue[];
  suggestion: string;
  change: string;
  note: string;
  unavailable: boolean;
  accepted: boolean;
  attempt: number;
  checkedAt: string;
  engine: string;
  /** The speech check's lines as heard (kind clip_audio only). */
  audio: SpeechCheck | null;
}

const LINE_STATUSES = new Set<HeardLine['status']>(['ok', 'changed', 'missing', 'cut_off']);

export function checkKey(kind: string): 'self_check' | 'audio_check' {
  return kind === 'clip_audio' ? 'audio_check' : 'self_check';
}

export function checkName(kind: string): string {
  return kind === 'clip_audio' ? 'Speech check' : 'Self-check';
}

export function engineName(engine: string): string {
  return (
    ({ ...DIRECTOR_ENGINE_NAMES, openai: 'OpenAI', gemini: 'Google Gemini' } as Record<string, string>)[engine] ?? engine
  );
}

const seconds = (v: unknown): number | null => (typeof v === 'number' && Number.isFinite(v) ? v : null);

function readAudio(audio: unknown): SpeechCheck | null {
  if (!audio || typeof audio !== 'object' || !Array.isArray((audio as { lines?: unknown }).lines)) return null;
  const raw = audio as { lines: unknown[]; heard_language?: unknown; expected_language?: unknown; cost?: unknown };
  return {
    lines: raw.lines
      .filter((l): l is Record<string, unknown> => !!l && typeof l === 'object' && typeof (l as { text?: unknown }).text === 'string')
      .map(l => ({
        text: l.text as string,
        heard: typeof l.heard === 'string' ? l.heard : '',
        similarity: Number.isFinite(l.similarity) ? Math.max(0, Math.min(1, l.similarity as number)) : 0,
        start: seconds(l.start),
        end: seconds(l.end),
        status: LINE_STATUSES.has(l.status as HeardLine['status']) ? (l.status as HeardLine['status']) : 'missing'
      })),
    heardLanguage: typeof raw.heard_language === 'string' ? raw.heard_language : '',
    expectedLanguage: typeof raw.expected_language === 'string' ? raw.expected_language : '',
    cost: seconds(raw.cost) ?? 0
  };
}

export function heardLines(c: SelfCheck | null): string[] {
  if (!c?.audio) return [];
  return c.audio.lines.map((l, i) => {
    const at = l.start !== null && l.end !== null ? ` at ${l.start.toFixed(1)}–${l.end.toFixed(1)} s` : '';
    const alike = `${Math.round(l.similarity * 100)}% as written`;
    switch (l.status) {
      case 'ok':
        return `Line ${i + 1}: said${at} (${alike}).`;
      case 'changed':
        return `Line ${i + 1}: heard “${l.heard}”${at} instead of “${l.text}” (${alike}).`;
      case 'cut_off':
        return l.heard
          ? `Line ${i + 1}: cut off${at}, heard “${l.heard}”.`
          : `Line ${i + 1}: never reached before the clip ended.`;
      default:
        return `Line ${i + 1}: not heard (“${l.text}”).`;
    }
  });
}

const VERDICTS = new Set<SelfCheck['verdict']>(['pass', 'fix', 'fail']);
const SEVERITIES = new Set<SelfCheckIssue['severity']>(['low', 'medium', 'high']);

export function readSelfCheck(raw: unknown, key = 'self_check'): SelfCheck | null {
  const holder = raw && typeof raw === 'object' ? (raw as Record<string, unknown>) : null;
  const r = (holder && holder[key] && typeof holder[key] === 'object' ? holder[key] : holder) as Record<
    string,
    unknown
  > | null;
  const result = r && typeof r.result === 'object' && r.result ? (r.result as Record<string, unknown>) : null;
  if (!result || !VERDICTS.has(result.verdict as SelfCheck['verdict'])) return null;
  const issues: SelfCheckIssue[] = Array.isArray(result.issues)
    ? result.issues
        .filter(
          (i): i is Record<string, unknown> =>
            !!i && typeof i === 'object' && typeof (i as { detail?: unknown }).detail === 'string' && !!(i as { detail: string }).detail.trim()
        )
        .map(i => ({
          code: typeof i.code === 'string' ? i.code : '',
          severity: SEVERITIES.has(i.severity as SelfCheckIssue['severity'])
            ? (i.severity as SelfCheckIssue['severity'])
            : 'low',
          detail: (i.detail as string).trim()
        }))
    : [];
  const score = Number.isFinite(result.score) ? Math.max(0, Math.min(100, Math.round(result.score as number))) : 0;
  const retry = result.retry as Record<string, unknown> | undefined;
  return {
    verdict: result.verdict as SelfCheck['verdict'],
    score,
    issues,
    suggestion: typeof result.suggestion === 'string' ? result.suggestion.trim() : '',
    change: typeof retry?.change === 'string' ? retry.change.trim() : '',
    note: typeof result.note === 'string' ? result.note.trim() : '',
    unavailable: result.unavailable === true,
    accepted: typeof r?.accepted_at === 'string' && r.accepted_at !== '',
    attempt: Number.isInteger(r?.attempt) ? (r?.attempt as number) : 1,
    checkedAt: typeof r?.checked_at === 'string' ? r.checked_at : '',
    engine: typeof r?.engine === 'string' ? r.engine : '',
    audio: readAudio(result.audio)
  };
}

export function needsAttention(c: SelfCheck | null): boolean {
  return !!c && !c.unavailable && !c.accepted && c.verdict !== 'pass';
}

export function selfCheckBadge(c: SelfCheck | null): { label: string; tone: 'ok' | 'warn' | 'bad' | 'muted' } {
  if (!c) return { label: 'Not checked', tone: 'muted' };
  if (c.unavailable) return { label: 'Check unavailable', tone: 'muted' };
  if (c.verdict === 'pass') return { label: `Checked · ${c.score}`, tone: 'ok' };
  if (c.accepted) return { label: 'Kept despite check', tone: 'muted' };
  return c.verdict === 'fix' ? { label: 'Needs a fix', tone: 'warn' } : { label: 'Check failed', tone: 'bad' };
}

export function findingLines(c: SelfCheck | null): string[] {
  if (!c) return [];
  const rank = { high: 0, medium: 1, low: 2 };
  return [...c.issues]
    .sort((a, b) => rank[a.severity] - rank[b.severity])
    .map(i => (i.severity === 'high' ? `${i.detail}` : `${i.detail} (${i.severity})`));
}

export function selfCheckKindFor(assetType: string | undefined | null): '' | 'character_sheet' | 'scene_picture' {
  if (assetType === 'character_reference') return 'character_sheet';
  if (assetType === 'storyboard') return 'scene_picture';
  return '';
}
