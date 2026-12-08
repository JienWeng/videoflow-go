export interface CreativeBrief {
  idea: string;
  instruction: string;
  storytelling_id: string;
  style_preset_id: string;
  style_fingerprint: string;
  tone: string;
  audience: string;
  platform: string;
  aspect_ratio: string;
  resolution: string;
  language: string;
  conversation_mode: string;
  music: string;
  target_duration: number;
  scene_count: number;
}

export function normalizeBrief(value: CreativeBrief | Record<string, unknown> = {}, idea = ''): CreativeBrief {
  const raw = value as Record<string, unknown>;
  const text = (key: string) => (typeof raw?.[key] === 'string' ? (raw[key] as string) : '');
  return {
    storytelling_id: text('storytelling_id'),
    idea: text('idea') || idea,
    instruction: text('instruction'),
    style_preset_id: text('style_preset_id'),
    style_fingerprint: text('style_fingerprint'),
    tone: text('tone'),
    audience: text('audience'),
    platform: text('platform'),
    aspect_ratio: text('aspect_ratio'),
    resolution: text('resolution'),
    language: text('language'),
    conversation_mode: text('conversation_mode') || 'dialogue',
    music: text('music'),
    target_duration: Number.isInteger(raw?.target_duration) ? (raw.target_duration as number) : 0,
    scene_count: Number.isInteger(raw?.scene_count) ? (raw.scene_count as number) : 0
  };
}

export function missingBriefFields(value: CreativeBrief): string[] {
  const missing: string[] = [];
  const fields: Record<string, string> = {
    idea: 'Story idea',
    style_preset_id: 'Visual style',
    style_fingerprint: 'Current style selection',
    tone: 'Tone',
    audience: 'Audience',
    platform: 'Platform',
    aspect_ratio: 'Format',
    resolution: 'Size',
    language: 'Language',
    conversation_mode: 'Dialogue mode'
  };
  const record = value as unknown as Record<string, unknown>;
  for (const [key, label] of Object.entries(fields)) {
    if (!String(record[key] ?? '').trim()) missing.push(label);
  }
  if (!['9:16', '16:9', '1:1', '4:5', '3:4', '4:3', '21:9'].includes(value.aspect_ratio)) missing.push('Supported format');
  if (!['auto', '480p', '720p', '1080p', '4k'].includes(value.resolution)) missing.push('Supported video size');
  if (!['dialogue', 'narration', 'silent'].includes(value.conversation_mode)) missing.push('Speech choice');
  if (!Number.isInteger(value.scene_count) || value.scene_count < 1 || value.scene_count > 20) {
    missing.push('Scene count (1–20)');
  }
  if (
    !Number.isInteger(value.target_duration) ||
    value.target_duration < Math.max(1, value.scene_count) ||
    value.target_duration > 600
  ) {
    missing.push('Total duration (at least one second per scene, up to 600 seconds)');
  }
  return missing;
}

export function confirmedBriefRequest(value: CreativeBrief, confirmed: boolean) {
  const missing = missingBriefFields(value);
  if (!confirmed || missing.length) {
    throw Error(missing.length ? 'Complete the creative brief: ' + missing.join(', ') : 'Confirm the creative brief before creating');
  }
  return { ...value, brief_version: 1, brief_confirmed: true };
}
