export interface SpokenLine {
  id: string;
  character_id: string;
  language: string;
  text: string;
  visible: boolean;
  shot_id?: string;
  start_hint?: number;
}

export function sceneSpokenLines(
  scene: { scene_json?: Record<string, unknown> | null } | null | undefined
): SpokenLine[] {
  const raw = scene?.scene_json?.spoken_lines;
  if (!Array.isArray(raw)) return [];
  return raw
    .filter((line): line is Record<string, unknown> => !!line && typeof line === 'object')
    .map(line => ({
      id: String(line.id ?? ''),
      character_id: String(line.character_id ?? ''),
      language: String(line.language ?? ''),
      text: String(line.text ?? ''),
      visible: !!line.visible,
      ...(line.shot_id ? { shot_id: String(line.shot_id) } : {}),
      ...(typeof line.start_hint === 'number' && Number.isFinite(line.start_hint)
        ? { start_hint: line.start_hint }
        : {})
    }));
}

export function secondsText(value: number): string {
  const v = Math.round((Number(value) || 0) * 10) / 10;
  return `${Number.isInteger(v) ? v : v.toFixed(1)} s`;
}

export function fitBar(
  used: number,
  seconds: number,
  verdict?: string
): { percent: number; tone: 'ok' | 'tight' | 'too_long' | 'empty'; label: string } {
  const percent = seconds > 0 ? Math.min(100, Math.round((used / seconds) * 100)) : used > 0 ? 100 : 0;
  let tone: 'ok' | 'tight' | 'too_long' | 'empty' = 'ok';
  if (!used) tone = 'empty';
  else if (verdict === 'too_long' || (!verdict && used > seconds)) tone = 'too_long';
  else if (verdict === 'tight' || (!verdict && used > seconds * 0.9)) tone = 'tight';
  return { percent, tone, label: `${secondsText(used)} of ${secondsText(seconds)}` };
}

export function budgetText(budget: { unit: string; low: number; high: number } | null | undefined): string {
  if (!budget || !budget.high) return '';
  const low = Math.max(1, budget.low);
  return low >= budget.high ? `about ${budget.high} ${budget.unit}` : `${low}–${budget.high} ${budget.unit}`;
}

export function speakerLabel(
  line: { character_id?: string | null },
  characters: readonly { id: string; name?: string }[]
): string {
  if (!line.character_id) return 'Narrator';
  return characters.find(c => c.id === line.character_id)?.name || 'Unknown character';
}

export function spokenSummary(
  lines: readonly SpokenLine[],
  characters: readonly { id: string; name?: string }[]
): string {
  if (!lines.length) return '';
  const first = `${speakerLabel(lines[0], characters)}: ${lines[0].text}`;
  return lines.length === 1 ? first : `${lines.length} lines · ${first}`;
}

export function moveLine<T>(lines: readonly T[], index: number, dir: -1 | 1): T[] {
  const next = [...lines];
  const to = index + dir;
  if (index < 0 || index >= next.length || to < 0 || to >= next.length) return next;
  [next[index], next[to]] = [next[to], next[index]];
  return next;
}
