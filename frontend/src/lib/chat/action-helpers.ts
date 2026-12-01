import type { Op } from '$lib/ops';
import type { ChatOptions } from './types';

export interface IdeaOption {
  title: string;
  premise: string;
  hook: string;
  why_it_works: string;
}

export interface IdeaOptions {
  options: IdeaOption[];
  recommended_index: number;
  reasoning: string;
}

/** Settles the chat's in-conversation progress row for a background op. */
export interface OpHandle {
  started?: (opId: string) => unknown;
  done: (op: Op) => unknown;
  fail: (op: Op) => unknown;
}

export const EDITOR_PANELS: Record<string, { label: string; help: string; panel: string }> = {
  voice: {
    label: 'Open Voice from script',
    help: 'In Edit video → Audio, Voice from script speaks your scene lines with saved character voices or a narrator voice. Only new lines use speech credits.',
    panel: 'audio'
  },
  music: {
    label: 'Open Audio in the editor',
    help: 'Add music from your Library or upload a track in Edit video → Audio, then set its volume and fades.',
    panel: 'audio'
  },
  captions: {
    label: 'Open Captions in the editor',
    help: 'Edit video → Text makes captions from the script, timed to the sound of each clip, and can translate them.',
    panel: 'text'
  },
  export: { label: 'Open Export', help: 'Export renders your edit to an MP4 you can download.', panel: 'export' },
  edit: {
    label: 'Open Edit video',
    help: 'Trim, reorder and combine scene videos on the timeline. Nothing is generated.',
    panel: ''
  }
};

export const ACTION_LABELS: Record<string, string> = {
  create_character: 'Add character',
  update_character: 'Save changes',
  delete_character: 'Delete character',
  manage_scene_cast: 'Update scene cast',
  manage_asset_link: 'Update asset link',
  generate_script: 'Create story & references',
  insert_scenes: 'Add scenes',
  create_shot: 'Add shot',
  delete_shot: 'Delete shot',
  reorder_shots: 'Reorder shots',
  reorder_scenes: 'Reorder scenes',
  tweak_asset: 'Tweak image',
  update_asset: 'Save asset details',
  delete_asset: 'Delete asset',
  delete_episode: 'Delete episode',
  delete_output: 'Delete take',
  generate_image: 'Generate image',
  generate_character_reference: 'Generate character reference',
  generate_character_references: 'Make pictures for all characters',
  replace_real_people: 'Replace real people with fictional characters',
  approve_clips: 'Approve all finished clips',
  make_voice_tracks: 'Make voice tracks',
  generate_scenes: 'Expand scene',
  generate_shots: 'Generate shots',
  storyboard: 'Make scene image',
  set_scene_background: 'Apply background',
  audit_storyboard: 'Run visual audit',
  render_scene: 'Render scene',
  render_shot: 'Render shot',
  retry_render: 'Fix & re-render',
  generate_assets: 'Generate assets',
  refine_scene: 'AI refine scene',
  refine_shot: 'AI refine shot',
  delete_scene: 'Delete scene',
  style_ingest: 'Ingest style from story',
  plan_assets: 'Suggest assets',
  fit_script: 'Fit script to clips',
  repair_clip_speech: 'Write shorter lines',
  ai_edit: 'AI edit'
};

export const DESTRUCTIVE_ACTIONS = new Set([
  'delete_scene',
  'delete_character',
  'delete_shot',
  'delete_asset',
  'delete_episode',
  'delete_output'
]);

// Free steps the assistant carries out itself in Auto (Review images) mode.
export const AUTO_FREE = new Set([
  'insert_scenes',
  'create_character',
  'manage_scene_cast',
  'manage_asset_link',
  'create_shot',
  'reorder_shots',
  'reorder_scenes',
  'update_asset',
  'refine_scene',
  'refine_shot',
  'generate_shots',
  'plan_assets',
  'set_scene_background'
]);
// Opening picture prep steps run automatically in Auto (Review images) mode, pausing before video.
export const AUTO_PREP = new Set(['generate_character_references', 'generate_character_reference', 'storyboard', 'tweak_asset']);
// Free steps the user asked for in words: they start by themselves in every mode.
export const AUTO_ASKED = new Set(['approve_clips']);
// Paid steps that start by themselves only in Full auto.
export const AUTO_FULL = new Set([
  'replace_real_people',
  'approve_clips',
  'make_voice_tracks',
  'generate_character_references',
  'generate_character_reference',
  'generate_scenes',
  'storyboard',
  'tweak_asset',
  'audit_storyboard',
  'generate_assets',
  'render_scene',
  'render_shot',
  'retry_render',
  'generate_image',
  'style_ingest',
  'fit_script',
  'repair_clip_speech'
]);

export const SCENE_SELECT_ACTIONS = [
  'generate_scenes',
  'generate_shots',
  'create_shot',
  'delete_shot',
  'reorder_shots',
  'audit_storyboard',
  'storyboard',
  'render_scene',
  'render_shot',
  'generate_assets',
  'refine_scene',
  'refine_shot',
  'delete_scene',
  'plan_assets',
  'fit_script',
  'make_voice_tracks'
] as const;

export const needsShot = (action: string) => action === 'render_shot' || action === 'refine_shot' || action === 'delete_shot';

export function videoOptionLabel(o: ChatOptions['outputs'][number]): string {
  const file = o.video?.split('/').pop();
  return file ?? o.id;
}

export function composeDevelopedIdea(rawIdea: string, options: IdeaOptions | null, selectedIndex: number): string {
  const o = options?.options[selectedIndex];
  if (!o) return rawIdea.trim();
  return [`${o.title} — ${o.premise}`, o.hook].filter(Boolean).join(' ').trim();
}
