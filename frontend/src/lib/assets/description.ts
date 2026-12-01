export interface DescriptionCharacter {
  name: string;
  id: string;
  description: string;
  appearance: string;
  personality: string;
  visual_rules: string;
  voice_rules: string;
  sample_dialogue: string;
}

export interface AssetDescription {
  summary: string;
  style: string;
  language: string;
  mode: string;
  direction: string;
  characters: DescriptionCharacter[];
}

const labels = { style: 'Visual style', language: 'Spoken language', mode: 'Mode', direction: 'Direction' } as const;
const characterLabels = {
  description: 'Description',
  appearance: 'Appearance',
  personality: 'Personality',
  visual_rules: 'Visual rules',
  voice_rules: 'Voice rules',
  sample_dialogue: 'Sample dialogue'
} as const;

const clean = (value: string): string => {
  const text = value.trim();
  if (['[]', '[].', '.'].includes(text)) return '';
  return text.endsWith('..') && !text.endsWith('...') ? text.slice(0, -1) : text;
};

/** Parse both existing generated prompts and the canonical editable description.
 * Unrecognised prose is retained; no HTML/Markdown is evaluated.
 */
export function parseDescription(source: string | null | undefined): AssetDescription {
  const result: AssetDescription = { summary: '', style: '', language: '', mode: '', direction: '', characters: [] };
  const sections: Record<'summary' | 'style' | 'language' | 'mode' | 'direction', string[]> = {
    summary: [],
    style: [],
    language: [],
    mode: [],
    direction: []
  };
  let current: keyof typeof sections = 'summary';
  let character: { name: string; id: string; lines: string[] } | null = null;
  function finish() {
    if (!character) return;
    const body = character.lines.join('\n');
    const fields = {
      description: '',
      appearance: '',
      personality: '',
      visual_rules: '',
      voice_rules: '',
      sample_dialogue: ''
    };
    let key: keyof typeof fields = 'description';
    let offset = 0;
    for (const match of body.matchAll(/\b(Description|Appearance|Personality|Visual rules|Voice rules|Sample dialogue):\s*/g)) {
      const idx = match.index ?? 0;
      fields[key] += (fields[key] ? '\n' : '') + body.slice(offset, idx);
      key = match[1].toLowerCase().replaceAll(' ', '_') as keyof typeof fields;
      offset = idx + match[0].length;
    }
    fields[key] += (fields[key] ? '\n' : '') + body.slice(offset);
    for (const k of Object.keys(fields) as (keyof typeof fields)[]) fields[k] = clean(fields[k]);
    result.characters.push({ name: character.name, id: character.id, ...fields });
    character = null;
  }
  for (const line of (source ?? '').replaceAll('\r\n', '\n').split('\n')) {
    const actor = line.match(/^Character\s+(.+?)(?:\s+\(([^)]+)\))?:\s*(.*)$/);
    if (actor) {
      finish();
      character = { name: actor[1].trim(), id: actor[2] ?? '', lines: [actor[3]] };
      continue;
    }
    const field = line.match(/^(Visual style|Spoken language|Mode|Direction):\s*(.*)$/i);
    if (field) {
      finish();
      current =
        (Object.entries(labels).find(([, label]) => label.toLowerCase() === field[1].toLowerCase())?.[0] as
          | keyof typeof sections
          | undefined) ?? 'summary';
      sections[current].push(field[2]);
      continue;
    }
    if (character) character.lines.push(line);
    else sections[current].push(line);
  }
  finish();
  for (const key of Object.keys(sections) as (keyof typeof sections)[]) {
    result[key] = sections[key].join('\n').trim();
  }
  return result;
}

/** Canonical labelled text preserves compatibility with generation and existing asset APIs. */
export function formatDescription(value: AssetDescription): string {
  const parts = [value.summary.trim()];
  for (const [key, label] of Object.entries(labels) as [keyof typeof labels, string][]) {
    const text = value[key].trim();
    if (text) parts.push(`${label}: ${text}`);
  }
  for (const c of value.characters) {
    const lines = [`Character ${c.name}${c.id ? ` (${c.id})` : ''}:`];
    for (const [key, label] of Object.entries(characterLabels) as [keyof typeof characterLabels, string][]) {
      const text = c[key].trim();
      if (text) lines.push(`${label}: ${text}`);
    }
    parts.push(lines.join('\n'));
  }
  return parts.filter(Boolean).join('\n\n');
}
