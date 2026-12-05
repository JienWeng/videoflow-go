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
  generate_character_bible: 'Generate character bible',
  assign_voice: 'Assign voice',
  auto_assign_voices: 'Auto-assign voices',
  update_voice_preferences: 'Update voice preferences',
  manage_scene_cast: 'Update scene cast',
  manage_asset_link: 'Update asset link',
  generate_script: 'Create story & references',
  insert_scenes: 'Add scenes',
  create_scene: 'Add scene',
  update_scene: 'Update scene',
  update_scene_production: 'Update video & transitions',
  split_scene: 'Split scene',
  merge_scenes: 'Merge scenes',
  duplicate_scene: 'Duplicate scene',
  rename_episode: 'Rename episode',
  conversationalize_scenes: 'Conversationalize dialogue',
  create_shot: 'Add shot',
  update_shot: 'Update shot',
  split_shot: 'Split shot',
  merge_shots: 'Merge shots',
  duplicate_shot: 'Duplicate shot',
  delete_shot: 'Delete shot',
  reorder_shots: 'Reorder shots',
  reorder_scenes: 'Reorder scenes',
  update_spoken_lines: 'Update spoken lines',
  fit_script_duration: 'Fit dialogue to duration',
  tweak_asset: 'Tweak image',
  update_asset: 'Save asset details',
  review_asset: 'Update asset review',
  regenerate_asset: 'Regenerate asset',
  recognise_asset: 'Inspect asset with AI',
  delete_asset: 'Delete asset',
  select_storyboard: 'Select scene photo',
  delete_episode: 'Delete episode',
  delete_output: 'Delete take',
  select_take: 'Select alternate take',
  run_selfcheck: 'Run visual/audio check',
  accept_selfcheck: 'Accept check item',
  undo_edit: 'Undo recent edit',
  cancel_op: 'Stop running operation',
  cancel_render_job: 'Cancel render job',
  steer_op: 'Steer running operation',
  update_settings: 'Update project settings',
  update_style: 'Update project style',
  update_brand: 'Update studio brand',
  generate_image: 'Generate image',
  generate_character_reference: 'Generate character reference',
  generate_character_references: 'Make pictures for all characters',
  replace_real_people: 'Replace real people with fictional characters',
  approve_clips: 'Approve all finished clips',
  make_voice_tracks: 'Make voice tracks',
  generate_scenes: 'Expand scene',
  generate_shots: 'Generate shots',
  storyboard: 'Make scene image',
  generate_storyboards: 'Make all scene photos',
  set_scene_background: 'Apply background',
  audit_storyboard: 'Run visual audit',
  render_scene: 'Render scene',
  render_scenes: 'Render episode scenes',
  finish_video: 'Finish episode video',
  resync_export: 'Resync & re-export video',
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
  ai_edit: 'AI edit',
  edit_timeline: 'Update timeline edit',
  generate_captions: 'Generate captions from script',
  localize_captions: 'Translate captions',
  generate_voiceover: 'Generate voiceover tracks',
  accept_ai_edit: 'Accept AI edit proposal',
  discard_ai_edit: 'Discard AI edit proposal',
  listen_composition: 'Listen to composition',
  export_composition: 'Export composition',
  set_music: 'Update episode music',
  clear_failed_videos: 'Clear failed renders',
  set_sound_mode: 'Set sound mode',
  open_editor: 'Open video editor',
  open_voices: 'Open voices',
  watch_videos: 'Open videos',
  open_settings: 'Open settings',
  check_video: 'Check video status',
  stop_waiting: 'Stop waiting for render',
  switch_video_service: 'Switch video service'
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
  'update_character',
  'manage_scene_cast',
  'manage_asset_link',
  'create_scene',
  'update_scene',
  'update_scene_production',
  'split_scene',
  'merge_scenes',
  'duplicate_scene',
  'rename_episode',
  'conversationalize_scenes',
  'generate_character_bible',
  'assign_voice',
  'auto_assign_voices',
  'update_voice_preferences',
  'create_shot',
  'update_shot',
  'split_shot',
  'merge_shots',
  'duplicate_shot',
  'reorder_shots',
  'reorder_scenes',
  'update_spoken_lines',
  'fit_script_duration',
  'update_asset',
  'review_asset',
  'select_storyboard',
  'select_take',
  'accept_selfcheck',
  'undo_edit',
  'cancel_op',
  'cancel_render_job',
  'steer_op',
  'update_settings',
  'update_style',
  'update_brand',
  'set_music',
  'clear_failed_videos',
  'approve_clips',
  'refine_scene',
  'refine_shot',
  'generate_shots',
  'generate_scenes',
  'plan_assets',
  'fit_script',
  'set_scene_background',
  'edit_timeline',
  'generate_captions',
  'localize_captions',
  'accept_ai_edit',
  'discard_ai_edit',
  'listen_composition',
  'ai_edit'
]);
// Opening picture prep steps run automatically in Auto (Review images) mode, pausing before video.
export const AUTO_PREP = new Set([
  'generate_character_references',
  'generate_character_reference',
  'replace_real_people',
  'storyboard',
  'generate_storyboards',
  'tweak_asset',
  'regenerate_asset',
  'generate_assets',
  'audit_storyboard',
  'recognise_asset',
  'run_selfcheck',
  'style_ingest',
  'generate_image'
]);
// Free steps the user asked for in words: they start by themselves in every mode.
export const AUTO_ASKED = new Set(['approve_clips']);
// Paid steps that start by themselves only in Full auto.
export const AUTO_FULL = new Set([
  'render_scene',
  'render_scenes',
  'render_shot',
  'retry_render',
  'finish_video',
  'resync_export',
  'repair_clip_speech',
  'make_voice_tracks',
  'generate_voiceover',
  'export_composition'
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
