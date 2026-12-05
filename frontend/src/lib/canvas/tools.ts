import { editHref, editOutputHref, editSceneHref, editSourceHref, editStoryHref } from '../editor/links.ts';

/** Canonical editing destinations shared by every canvas node. */
export function nodeTools(kind: string, id: string, data: Record<string, unknown> = {}): { label: string; href: string }[] {
  const q = encodeURIComponent(id);
  const scene = typeof data.scene_id === 'string' && data.scene_id ? encodeURIComponent(data.scene_id) : '';
  if (kind === 'character') {
    return [
      { label: 'Open character', href: `/characters/${q}` },
      { label: 'Voice', href: `/voices?character_id=${q}` }
    ];
  }
  if (kind === 'scene') {
    return [
      { label: 'Open scene in Story', href: `/?view=story&scene_id=${q}` },
      { label: 'Edit scene video', href: editSceneHref(id) }
    ];
  }
  if (kind === 'shot') return scene ? [{ label: 'Open shot in Story', href: `/?view=story&scene_id=${scene}&shot_id=${q}` }] : [];
  if (kind === 'asset') {
    return [
      { label: 'Open asset library', href: `/library?tab=media&asset_id=${q}` },
      ...(/\.(png|jpe?g|webp|mp4|webm|mov|wav|mp3|m4a|ogg)$/i.test(String(data.file_path ?? ''))
        ? [{ label: 'Use in video editor', href: editSourceHref(id) }]
        : [])
    ];
  }
  if (kind === 'output') {
    return [
      { label: 'Edit video', href: editOutputHref(id) },
      { label: 'Open Videos', href: '/render' }
    ];
  }
  if (kind === 'final_video') {
    return [
      {
        label: 'Edit this video',
        href: typeof data.script_id === 'string' && data.script_id ? editStoryHref(data.script_id) : editHref
      },
      { label: 'Open Videos', href: '/render' }
    ];
  }
  if (kind === 'render_job') {
    return [
      { label: 'Open Videos', href: '/render' },
      ...(scene ? [{ label: 'Open scene in Story', href: `/?view=story&scene_id=${scene}` }] : [])
    ];
  }
  return [];
}
