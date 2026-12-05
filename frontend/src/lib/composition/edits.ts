/** Pure non-destructive timeline edits; source media is never rewritten. */
export const defaults = () => ({
  fit: 'contain' as 'contain' | 'cover',
  scale: 1,
  x: 50,
  y: 50,
  brightness: 1,
  contrast: 1,
  saturation: 1,
  opacity: 1
});

export interface EditableClip {
  id: string;
  start: number;
  duration: number;
  trim?: number;
  speed?: number;
  adjustments?: Partial<{
    fit: string;
    scale: number;
    x: number;
    y: number;
    brightness: number;
    contrast: number;
    saturation: number;
    opacity: number;
  }> | null;
  overlay?: { x: number; y: number; width: number; height: number } | null;
  [key: string]: unknown;
}

export function splitClip<T extends EditableClip>(clip: T, time: number, id: string): [T, T] {
  if (!Number.isFinite(time) || time <= clip.start + 0.001 || time >= clip.start + clip.duration - 0.001) {
    throw Error('Place the playhead inside the selected clip to split.');
  }
  const offset = time - clip.start;
  const mediaOffset = offset * (clip.speed || 1);
  return [
    { ...structuredClone(clip), duration: offset },
    { ...structuredClone(clip), id, start: time, trim: (clip.trim ?? 0) + mediaOffset, duration: clip.duration - offset }
  ];
}

export function duplicateClip<T extends EditableClip>(clip: T, id: string): T {
  return { ...structuredClone(clip), id, start: clip.start + clip.duration };
}

export function clipStyle(clip: EditableClip): string {
  const a = { ...defaults(), ...clip.adjustments };
  const b = clip.overlay;
  const placement = b ? `left:${b.x}%;top:${b.y}%;right:auto;bottom:auto;width:${b.width}%;height:${b.height}%;` : '';
  return `${placement}object-fit:${a.fit === 'cover' ? 'cover' : 'contain'};object-position:${a.x}% ${a.y}%;transform:scale(${a.scale});transform-origin:${a.x}% ${a.y}%;filter:brightness(${a.brightness}) contrast(${a.contrast}) saturate(${a.saturation});opacity:${a.opacity}`;
}

/** Drag a clip's left edge: later start, skip into the source, shorter clip. */
export function trimStart<T extends EditableClip>(clip: T, start: number, fps: number): T {
  const min = 1 / fps;
  const end = clip.start + clip.duration;
  const next = Math.max(
    Math.max(0, clip.start - (clip.trim ?? 0) / (clip.speed || 1)),
    Math.min(end - min, Math.round(start * fps) / fps)
  );
  const delta = next - clip.start;
  return {
    ...clip,
    start: next,
    trim: Math.max(0, (clip.trim ?? 0) + delta * (clip.speed || 1)),
    duration: end - next
  };
}

/** Drag a clip's right edge; `limit` is the remaining source length when known. */
export function trimEnd<T extends EditableClip>(clip: T, end: number, fps: number, limit?: number): T {
  const min = 1 / fps;
  let duration = Math.max(min, Math.round((end - clip.start) * fps) / fps);
  if (limit && limit > 0) duration = Math.min(duration, limit);
  return { ...clip, duration };
}

/** Composition length that fits every clip, audio track and caption. */
export function contentEnd(draft: {
  clips: { start: number; duration: number }[];
  audio: { start: number; duration: number }[];
  captions?: { end: number }[];
}): number {
  return Math.max(
    0.1,
    ...[...draft.clips, ...draft.audio].map(c => c.start + c.duration),
    ...(draft.captions ?? []).map(c => c.end)
  );
}
