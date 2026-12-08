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
  fade_in?: number;
  fade_out?: number;
  transition?: string;
  transition_duration?: number;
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

function clampClipTiming<T extends EditableClip>(c: T): T {
  const dur = Math.max(0.01, c.duration);
  let fadeIn = Math.max(0, Number(c.fade_in ?? 0));
  let fadeOut = Math.max(0, Number(c.fade_out ?? 0));
  if (fadeIn + fadeOut > dur) {
    const scale = dur / (fadeIn + fadeOut);
    fadeIn = Math.floor(fadeIn * scale * 1000) / 1000;
    fadeOut = Math.floor(fadeOut * scale * 1000) / 1000;
  }
  const out = { ...c } as T;
  if ('fade_in' in c) out.fade_in = fadeIn;
  if ('fade_out' in c) out.fade_out = fadeOut;
  if (typeof c.transition_duration === 'number' && c.transition_duration > dur) {
    out.transition_duration = Math.max(0.1, Math.min(dur, c.transition_duration));
    if (out.transition_duration > dur) {
      out.transition = '';
      out.transition_duration = 0;
    }
  }
  return out;
}

export function splitClip<T extends EditableClip>(clip: T, time: number, id: string): [T, T] {
  if (!Number.isFinite(time) || time <= clip.start + 0.001 || time >= clip.start + clip.duration - 0.001) {
    throw Error('Place the playhead inside the selected clip to split.');
  }
  const offset = time - clip.start;
  const mediaOffset = offset * (clip.speed || 1);
  const left = { ...structuredClone(clip), duration: offset } as T;
  if ('fade_out' in left) left.fade_out = 0;
  const right = { ...structuredClone(clip), id, start: time, trim: (clip.trim ?? 0) + mediaOffset, duration: clip.duration - offset } as T;
  if ('fade_in' in right) right.fade_in = 0;
  if ('transition' in right) right.transition = '';
  if ('transition_duration' in right) right.transition_duration = 0;
  return [clampClipTiming(left), clampClipTiming(right)];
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
  return clampClipTiming({
    ...clip,
    start: next,
    trim: Math.max(0, (clip.trim ?? 0) + delta * (clip.speed || 1)),
    duration: end - next
  });
}

/** Drag a clip's right edge; `limit` is the remaining source length when known. */
export function trimEnd<T extends EditableClip>(clip: T, end: number, fps: number, limit?: number): T {
  const min = 1 / fps;
  let duration = Math.max(min, Math.round((end - clip.start) * fps) / fps);
  if (limit && limit > 0) duration = Math.min(duration, limit);
  return clampClipTiming({ ...clip, duration });
}

/** Composition length that fits every clip, audio track, text layer and caption. */
export function contentEnd(draft: {
  clips: { start: number; duration: number }[];
  audio?: { start: number; duration: number }[];
  captions?: { end: number }[];
  texts?: { end: number }[];
}): number {
  return Math.max(
    0.1,
    ...[...draft.clips, ...(draft.audio ?? [])].map(c => c.start + c.duration),
    ...(draft.captions ?? []).map(c => c.end),
    ...(draft.texts ?? []).map(t => t.end)
  );
}
