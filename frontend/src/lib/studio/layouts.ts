export interface LayoutPreset {
  name: string;
  width: number;
  height: number;
  title: string;
  position: 'top' | 'center' | 'bottom';
}

export const layouts: LayoutPreset[] = [
  { name: 'Clean story', width: 1920, height: 1080, title: 'Your story', position: 'center' },
  { name: 'Vertical short', width: 1080, height: 1920, title: 'A small story', position: 'top' },
  { name: 'Product spotlight', width: 1080, height: 1080, title: 'Meet the difference', position: 'bottom' },
  { name: 'Lesson opener', width: 1920, height: 1080, title: 'What you will learn', position: 'center' }
];

export function readLayout(value: unknown): LayoutPreset {
  const v = value as { format?: unknown; version?: unknown; layout?: Record<string, unknown> } | null | undefined;
  if (v?.format !== 'videoflow-layout' || v.version !== 1) {
    throw Error('Use a VideoFlow layout JSON file (version 1).');
  }
  const p = v.layout;
  if (
    !p ||
    typeof p.name !== 'string' ||
    !p.name.trim() ||
    p.name.length > 80 ||
    !Number.isInteger(p.width) ||
    !Number.isInteger(p.height) ||
    (p.width as number) < 16 ||
    (p.width as number) > 3840 ||
    (p.height as number) < 16 ||
    (p.height as number) > 3840 ||
    typeof p.title !== 'string' ||
    p.title.length > 500 ||
    !['top', 'center', 'bottom'].includes(String(p.position))
  ) {
    throw Error('Layout contains invalid dimensions or title settings');
  }
  return {
    name: p.name,
    width: p.width as number,
    height: p.height as number,
    title: p.title,
    position: p.position as LayoutPreset['position']
  };
}

export function useLayout<D extends { duration: number; texts?: unknown[]; [key: string]: unknown }>(
  draft: D,
  layout: LayoutPreset,
  brand?: { text?: string; primary?: string; font?: string } | null
) {
  const title = {
    id: 'title-' + crypto.randomUUID(),
    text: layout.title || 'Your title',
    start: 0,
    end: Math.min(3, draft.duration),
    size: 48,
    color: brand?.text || '#FFFFFF',
    background: brand?.primary || '#111827',
    font: brand?.font || 'sans-serif',
    position: layout.position
  };
  return { ...draft, width: layout.width, height: layout.height, texts: [...(draft.texts ?? []), title] };
}
