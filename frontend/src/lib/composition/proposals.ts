/** Summarize editable differences without mutating either manifest. */
export function editChanges(
  before: Record<string, unknown>,
  after: Record<string, unknown>
): string[] {
  const changes: string[] = [];
  for (const field of ['width', 'height', 'fps', 'duration', 'caption_style']) {
    if (before[field] !== after[field]) changes.push(`${field}: ${before[field]} → ${after[field]}`);
  }
  for (const track of ['clips', 'audio', 'captions', 'texts']) {
    const beforeItems = (before[track] ?? []) as { id: string; [key: string]: unknown }[];
    const afterItems = (after[track] ?? []) as { id: string; [key: string]: unknown }[];
    const old = new Map(beforeItems.map(item => [item.id, item]));
    for (const item of afterItems) {
      const original = old.get(item.id);
      if (!original) changes.push(`Add ${track}: ${item.id}`);
      else {
        const fields = [
          'asset_id',
          'start',
          'end',
          'trim',
          'duration',
          'speed',
          'transition',
          'transition_duration',
          'volume',
          'muted',
          'fade_in',
          'fade_out',
          'text',
          'size',
          'color',
          'background',
          'font',
          'position',
          'adjustments',
          'overlay'
        ];
        const changed = fields.filter(key => JSON.stringify(original[key]) !== JSON.stringify(item[key]));
        if (changed.length) {
          changes.push(
            `${track} ${item.id}: ${changed
              .map(
                key =>
                  `${key} ${String(original[key] ?? 'default').slice(0, 60)} → ${String(item[key] ?? 'default').slice(0, 60)}`
              )
              .join('; ')}`
          );
        }
      }
      old.delete(item.id);
    }
    for (const id of old.keys()) changes.push(`Remove ${track}: ${id}`);
    if (
      beforeItems.length === afterItems.length &&
      JSON.stringify(beforeItems.map(item => item.id)) !== JSON.stringify(afterItems.map(item => item.id))
    ) {
      changes.push(`${track}: layer order changed`);
    }
  }
  return changes;
}

export function applyEditProposal<M>(current: unknown, proposal: { base: string; manifest: M }): M {
  if (JSON.stringify(current) !== proposal.base) {
    throw Error('The edit changed after this proposal. Ask for a new proposal.');
  }
  return JSON.parse(JSON.stringify(proposal.manifest)) as M;
}

/** Move within bounds and snap to frame/neighbor edges. */
export function moveClip<
  D extends {
    fps: number;
    duration: number;
    [track: string]: unknown;
  }
>(draft: D, track: string, id: string, start: number, snapEdges = true): D {
  const list = draft[track] as { id: string; start: number; duration: number }[];
  const clip = list.find(c => c.id === id);
  if (!clip) throw Error('Choose a clip');
  const edges = [0, ...list.filter(c => c.id !== id).flatMap(c => [c.start, c.start + c.duration])];
  let next = Math.round(start * draft.fps) / draft.fps;
  const snap = edges.find(edge => Math.abs(edge - next) <= 0.15);
  if (snapEdges && snap !== undefined) next = snap;
  next = Math.max(0, Math.min(draft.duration - clip.duration, next));
  return { ...draft, [track]: list.map(c => (c.id === id ? { ...c, start: next } : c)) };
}
