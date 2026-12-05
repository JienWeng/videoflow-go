export interface DecisionOption {
  label: string;
  value: string;
}

export interface ChatDecision {
  mode: 'act' | 'ask' | 'inform';
  assumptions: string[];
  question: string;
  options: DecisionOption[];
  key?: string;
  overruled?: string;
}

export interface DecisionAnswer {
  key?: string;
  question: string;
  label: string;
  value: string;
}

const MODES = new Set(['act', 'ask', 'inform']);

export function normalizeDecision(raw: unknown): ChatDecision {
  const d = raw && typeof raw === 'object' ? (raw as Record<string, unknown>) : {};
  const rawMode = typeof d.mode === 'string' && MODES.has(d.mode) ? (d.mode as ChatDecision['mode']) : 'inform';
  const assumptions = Array.isArray(d.assumptions)
    ? d.assumptions.filter((a): a is string => typeof a === 'string' && !!a.trim()).map(a => a.trim())
    : [];
  const question = rawMode === 'ask' && typeof d.question === 'string' ? d.question.trim() : '';
  const options: DecisionOption[] =
    rawMode === 'ask' && Array.isArray(d.options)
      ? d.options
          .filter(
            (o): o is { label: string; value?: unknown } =>
              !!o && typeof o === 'object' && typeof (o as { label?: unknown }).label === 'string' && !!(o as { label: string }).label.trim()
          )
          .map(o => ({
            label: o.label.trim(),
            value: typeof o.value === 'string' && o.value.trim() ? o.value.trim() : o.label.trim()
          }))
      : [];
  return {
    mode: rawMode === 'ask' && !question ? 'inform' : rawMode,
    assumptions,
    question,
    options,
    ...(typeof d.key === 'string' && d.key ? { key: d.key } : {}),
    ...(typeof d.overruled === 'string' && d.overruled ? { overruled: d.overruled } : {})
  };
}

export function assumptionLine(raw: unknown): string {
  const { assumptions } = normalizeDecision(raw);
  return assumptions.length ? `Assumed: ${assumptions.join(' · ')}` : '';
}

export function isAsking(raw: unknown): boolean {
  return normalizeDecision(raw).mode === 'ask';
}

export function answerChips(raw: unknown): { label: string; send: string; answer: DecisionAnswer }[] {
  const d = normalizeDecision(raw);
  if (d.mode !== 'ask') return [];
  return d.options.map(o => ({
    label: o.label,
    send: o.value,
    answer: { ...(d.key ? { key: d.key } : {}), question: d.question, label: o.label, value: o.value }
  }));
}

export function rejectionKey(
  intent:
    | {
        action?: string;
        scene_id?: string | null;
        character_id?: string | null;
        shot_id?: string | null;
        asset_id?: string | null;
        output_id?: string | null;
        script_id?: string | null;
        scene_ids?: string[];
      }
    | undefined
    | null
): string {
  const action = typeof intent?.action === 'string' ? intent.action : '';
  if (!/^[a-z][a-z0-9_]*$/.test(action) || action === 'unknown') return '';
  const target =
    intent?.scene_id ||
    intent?.character_id ||
    intent?.shot_id ||
    intent?.asset_id ||
    intent?.output_id ||
    intent?.script_id ||
    (intent?.scene_ids?.length === 1 ? intent.scene_ids[0] : '') ||
    'project';
  const safe = String(target).replace(/[^A-Za-z0-9_.-]/g, '_').slice(0, 60);
  return `rejected:${action}:${safe || 'project'}`;
}

const LABELS: Record<string, string> = {
  language: 'Language',
  style_id: 'Visual style',
  aspect_ratio: 'Format',
  target_duration: 'Length',
  platform: 'Platform',
  music: 'Music',
  conversation_mode: 'Voices or narration',
  tone: 'Tone',
  audience: 'Audience',
  resolution: 'Resolution',
  notes: 'Note',
  reviewed: 'Reviewed'
};
const PREFIXES: Record<string, string> = {
  voice: 'Voice',
  voice_sample: 'Voice sample',
  rejected: 'Turned down',
  choice: 'Chose',
  character: 'Character',
  scene: 'Scene',
  notes: 'Note'
};

export function decisionLabel(key: string, named: { id: string; name?: string; title?: string }[] = []): string {
  if (LABELS[key]) return LABELS[key];
  const [prefix, ...rest] = key.split(':');
  const head = PREFIXES[prefix];
  if (!head) return key.replace(/_/g, ' ');
  if (prefix === 'choice') return `${head}: ${rest.join(' ').replace(/_/g, ' ')}`;
  if (prefix === 'rejected') {
    const [action = '', target = ''] = rest;
    const item = named.find(n => n.id === target);
    return `${head}: ${action.replace(/_/g, ' ')}${item ? ` for ${item.name ?? item.title}` : ''}`;
  }
  const item = named.find(n => n.id === rest.join(':'));
  return `${head}${item ? ` · ${item.name ?? item.title}` : ''}`;
}
