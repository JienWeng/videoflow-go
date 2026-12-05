import type { ChatActionStep } from './types.ts';

export type ChatMode = 'manual' | 'auto' | 'full';
export type ActionCostClass = 'free' | 'visual' | 'paid' | 'destructive';

/** Every canonical chat action accepted by internal/api/chat.go canonicalChatAction. */
export const CANONICAL_CHAT_ACTIONS = new Set<string>([
  'open_editor',
  'open_voices',
  'watch_videos',
  'open_settings',
  'finish_video',
  'resync_export',
  'render_scenes',
  'check_video',
  'stop_waiting',
  'switch_video_service',
  'clear_failed_videos',
  'set_music',
  'replace_real_people',
  'set_sound_mode',
  'make_voice_tracks',
  'approve_clips',
  'update_character',
  'create_character',
  'delete_character',
  'generate_character_bible',
  'assign_voice',
  'auto_assign_voices',
  'update_voice_preferences',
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
  'create_shot',
  'update_shot',
  'split_shot',
  'merge_shots',
  'duplicate_shot',
  'delete_shot',
  'reorder_shots',
  'reorder_scenes',
  'update_spoken_lines',
  'fit_script_duration',
  'tweak_asset',
  'update_asset',
  'review_asset',
  'regenerate_asset',
  'recognise_asset',
  'delete_asset',
  'select_storyboard',
  'delete_episode',
  'delete_output',
  'select_take',
  'run_selfcheck',
  'accept_selfcheck',
  'undo_edit',
  'cancel_op',
  'cancel_render_job',
  'steer_op',
  'update_settings',
  'update_style',
  'edit_timeline',
  'generate_captions',
  'localize_captions',
  'generate_voiceover',
  'accept_ai_edit',
  'discard_ai_edit',
  'listen_composition',
  'export_composition',
  'update_brand',
  'generate_image',
  'generate_character_reference',
  'generate_character_references',
  'generate_script',
  'insert_scenes',
  'generate_scenes',
  'generate_shots',
  'audit_storyboard',
  'storyboard',
  'render_scene',
  'render_shot',
  'retry_render',
  'generate_assets',
  'refine_scene',
  'refine_shot',
  'delete_scene',
  'style_ingest',
  'plan_assets',
  'fit_script',
  'set_scene_background',
  'generate_storyboards',
  'repair_clip_speech',
  'ai_edit'
]);

/** Free DB / control actions executed atomically by POST /chat/apply-plan (executeFreePlanStep). */
export const BATCHABLE_FREE_ACTIONS = new Set<string>([
  'create_character',
  'update_character',
  'manage_scene_cast',
  'create_scene',
  'update_scene',
  'update_scene_production',
  'split_scene',
  'merge_scenes',
  'duplicate_scene',
  'rename_episode',
  'create_shot',
  'update_shot',
  'split_shot',
  'merge_shots',
  'duplicate_shot',
  'reorder_shots',
  'reorder_scenes',
  'update_spoken_lines',
  'fit_script_duration',
  'manage_asset_link',
  'set_scene_background',
  'select_storyboard',
  'update_asset',
  'review_asset',
  'update_style',
  'assign_voice',
  'update_voice_preferences',
  'select_take',
  'accept_selfcheck',
  'update_settings',
  'approve_clips',
  'undo_edit',
  'cancel_op',
  'cancel_render_job',
  'steer_op',
  'set_music',
  'clear_failed_videos'
]);

/** Extended single-step actions rendered by PlanCard alongside compound `steps[]` plans. */
export const EXTENDED_PLAN_ACTIONS = new Set<string>([
  'open_voices',
  'watch_videos',
  'open_settings',
  'resync_export',
  'generate_character_bible',
  'assign_voice',
  'auto_assign_voices',
  'update_voice_preferences',
  'create_scene',
  'update_scene',
  'update_scene_production',
  'split_scene',
  'merge_scenes',
  'duplicate_scene',
  'rename_episode',
  'conversationalize_scenes',
  'update_shot',
  'split_shot',
  'merge_shots',
  'duplicate_shot',
  'update_spoken_lines',
  'fit_script_duration',
  'review_asset',
  'regenerate_asset',
  'recognise_asset',
  'select_storyboard',
  'select_take',
  'run_selfcheck',
  'accept_selfcheck',
  'undo_edit',
  'cancel_op',
  'cancel_render_job',
  'steer_op',
  'update_settings',
  'update_style',
  'edit_timeline',
  'generate_captions',
  'localize_captions',
  'generate_voiceover',
  'accept_ai_edit',
  'discard_ai_edit',
  'listen_composition',
  'export_composition',
  'update_brand'
]);

export const DESTRUCTIVE_ACTION_SET = new Set<string>([
  'delete_scene',
  'delete_character',
  'delete_shot',
  'delete_asset',
  'delete_episode',
  'delete_output'
]);

export const PAID_ACTION_SET = new Set<string>([
  'render_scene',
  'render_scenes',
  'render_shot',
  'retry_render',
  'finish_video',
  'resync_export',
  'repair_clip_speech',
  'make_voice_tracks',
  'generate_voiceover',
  'generate_script'
]);

export const VISUAL_ACTION_SET = new Set<string>([
  'generate_image',
  'generate_character_reference',
  'generate_character_references',
  'replace_real_people',
  'storyboard',
  'generate_storyboards',
  'tweak_asset',
  'regenerate_asset',
  'generate_assets',
  'audit_storyboard',
  'recognise_asset',
  'run_selfcheck',
  'style_ingest'
]);

export const NAVIGATION_OR_CHECK_ACTIONS = new Set<string>([
  'open_editor',
  'open_voices',
  'watch_videos',
  'open_settings',
  'check_video',
  'stop_waiting',
  'switch_video_service'
]);

/** Classify an action into its cost tier, mirroring internal/api/chat_plan.go chatActionCostClass. */
export function actionCostClass(action: string): ActionCostClass {
  if (DESTRUCTIVE_ACTION_SET.has(action)) return 'destructive';
  if (PAID_ACTION_SET.has(action)) return 'paid';
  if (VISUAL_ACTION_SET.has(action)) return 'visual';
  return 'free';
}

/**
 * Determine whether an action runs automatically on card mount:
 * - asking / unknown / navigation / generate_script / update_character: always pause for confirmation.
 * - destructive: ALWAYS pause in all modes.
 * - manual: pause (no auto-execution).
 * - auto: auto-run free + visual prep; pause on paid, destructive, fit_script, and provider-switching set_sound_mode.
 * - full: auto-run free + visual + paid; pause only on destructive, generate_script, update_character, or provider-switching set_sound_mode.
 */
export function shouldAutoRunAction(
  action: string,
  mode: ChatMode,
  asking = false,
  opts?: { videoSwitch?: boolean }
): boolean {
  if (asking || !action || action === 'unknown' || action === 'generate_script' || action === 'update_character') {
    return false;
  }
  if (action === 'set_sound_mode' && opts?.videoSwitch) return false;
  if (NAVIGATION_OR_CHECK_ACTIONS.has(action)) return false;
  const cls = actionCostClass(action);
  if (cls === 'destructive') return false;
  if (mode === 'manual') return false;
  if (mode === 'auto') {
    if (action === 'fit_script') return false;
    return cls === 'free' || cls === 'visual';
  }
  return cls === 'free' || cls === 'visual' || cls === 'paid';
}

/** True when a multi-step plan should execute automatically under the active mode. */
export function shouldAutoRunPlan(steps: Array<{ action: string }>, mode: ChatMode, asking = false): boolean {
  if (asking || !steps.length) return false;
  return steps.every(step => shouldAutoRunAction(step.action, mode, false));
}

export type PlanExecutionChunk<T extends { action: string } = ChatActionStep> =
  | { kind: 'batch'; indices: number[]; steps: T[] }
  | { kind: 'single'; index: number; step: T };

/** Group contiguous BATCHABLE_FREE_ACTIONS steps so POST /chat/apply-plan executes them atomically with 1-click Undo. */
export function partitionPlanSteps<T extends { action: string }>(
  steps: T[],
  selectedMask?: boolean[]
): PlanExecutionChunk<T>[] {
  const chunks: PlanExecutionChunk<T>[] = [];
  let currentBatch: { indices: number[]; steps: T[] } | null = null;
  for (let i = 0; i < steps.length; i++) {
    if (selectedMask && selectedMask[i] === false) continue;
    const step = steps[i];
    if (BATCHABLE_FREE_ACTIONS.has(step.action)) {
      if (!currentBatch) currentBatch = { indices: [], steps: [] };
      currentBatch.indices.push(i);
      currentBatch.steps.push(step);
    } else {
      if (currentBatch) {
        chunks.push({ kind: 'batch', ...currentBatch });
        currentBatch = null;
      }
      chunks.push({ kind: 'single', index: i, step });
    }
  }
  if (currentBatch) chunks.push({ kind: 'batch', ...currentBatch });
  return chunks;
}

const STEP_VAR_RE = /^\$step_(\d+)\.([a-zA-Z0-9_]+)$/;

/**
 * Recursively resolve `$step_N.field` references inside a step object against prior
 * step results, or remap in-batch `$step_N.field` references to `$step_<localIdx>.field`.
 */
export function resolveStepVariables<T>(
  value: T,
  resolvedByIndex: Record<number, Record<string, unknown>>,
  localBatchMap?: Record<number, number>
): T {
  if (typeof value === 'string') {
    const trimmed = value.trim();
    const match = STEP_VAR_RE.exec(trimmed);
    if (!match) return value;
    const origIdx = Number(match[1]);
    const field = match[2];
    const prior = resolvedByIndex[origIdx];
    if (prior && prior[field] !== undefined && prior[field] !== null) {
      return String(prior[field]) as unknown as T;
    }
    if (localBatchMap && origIdx in localBatchMap) {
      return `$step_${localBatchMap[origIdx]}.${field}` as unknown as T;
    }
    return value;
  }
  if (Array.isArray(value)) {
    return value.map(item => resolveStepVariables(item, resolvedByIndex, localBatchMap)) as unknown as T;
  }
  if (value && typeof value === 'object') {
    const out: Record<string, unknown> = {};
    for (const [k, v] of Object.entries(value)) {
      out[k] = resolveStepVariables(v, resolvedByIndex, localBatchMap);
    }
    return out as T;
  }
  return value;
}

/** Pure FIFO helper to dequeue the next pending user message after an active turn completes. */
export function nextQueuedMessage<T>(queue: T[]): { next: T | undefined; rest: T[] } {
  if (!queue.length) return { next: undefined, rest: [] };
  const [next, ...rest] = queue;
  return { next, rest };
}
