import { del as apiDel, get, post as apiPost, put as apiPut } from '$lib/api';
import { latestEdit } from '$lib/composition/ai-edit';
import type { CompositionManifest, SavedComposition } from '$lib/composition/types';
import type { Asset } from '$lib/api-types';
import type { Op } from '$lib/ops';
import { applyVoiceSound } from '$lib/studio/speech';
import { EDITOR_PANELS } from './action-helpers';
import type { ChatMode } from './policy';
import type { ChatActionStep, ChatOptions, RunContext } from './types';

export interface StepRunner {
  proposal?: string;
  mode: ChatMode;
  options?: ChatOptions;
  runBg: (path: string, body: unknown, label: string, ctx: RunContext) => Promise<Op>;
  onautopilot?: (run: {
    script_id?: string;
    scene_ids?: string[];
    videos_only?: boolean;
    keyframes_only?: boolean;
    resync_export?: boolean;
  }) => void | Promise<void>;
}

export type StepExecutionExtras = {
  aspectRatio?: string;
  assetType?: string;
  expectedImageCalls?: number;
  repairStoryboard?: boolean;
  editCurrent?: boolean;
  sourceAssetId?: string;
  keepEpisodeScenes?: boolean;
  renderConfirm?: {
    new_version?: boolean;
    confirmed_plan_id?: string;
    confirmed_calls?: number;
    confirmed_seconds?: number;
    confirmed_storyboard_calls?: number;
  };
};

export type StepExecutionResult = Record<string, unknown> & {
  handled: boolean;
  focusId?: string;
  message?: string;
};

export function proposalPath(path: string, proposal?: string): string {
  return proposal
    ? `${path}${path.includes('?') ? '&' : '?'}director_proposal=${encodeURIComponent(proposal)}`
    : path;
}

export function navHrefFor(step: ChatActionStep): string | null {
  switch (step.action) {
    case 'open_voices':
      return step.character_id
        ? `/voices?character_id=${encodeURIComponent(step.character_id)}`
        : '/voices';
    case 'watch_videos':
      return '/render';
    case 'open_settings':
      return '/settings';
    case 'open_editor': {
      const panel = step.editor_panel
        ? (EDITOR_PANELS[step.editor_panel]?.panel ?? step.editor_panel)
        : '';
      const params = new URLSearchParams({ view: 'edit' });
      if (step.scene_id) params.set('scene_id', step.scene_id);
      if (panel) params.set('panel', panel);
      return `/?${params.toString()}`;
    }
    default:
      return null;
  }
}

export async function resolveManifestForStep(step: ChatActionStep): Promise<{
  revision: string;
  manifest: CompositionManifest;
}> {
  if (step.composition_revision) {
    const m = await get<CompositionManifest>(
      `/compositions/${encodeURIComponent(step.composition_revision)}`
    );
    return { revision: m.revision ?? step.composition_revision, manifest: m };
  }
  const saved = await get<SavedComposition[]>('/compositions').catch(() => [] as SavedComposition[]);
  const latest = latestEdit(saved) ?? saved[0];
  if (latest) {
    const m = await get<CompositionManifest>(`/compositions/${encodeURIComponent(latest.revision)}`);
    return { revision: m.revision ?? latest.revision, manifest: m };
  }
  if (step.script_id) {
    const draft = await get<CompositionManifest>(
      `/scripts/${encodeURIComponent(step.script_id)}/composition-draft`
    );
    const created = await apiPost<CompositionManifest>('/compositions', draft);
    return { revision: created.revision ?? '', manifest: created };
  }
  if (step.scene_id) {
    const draft = await get<CompositionManifest>(
      `/scenes/${encodeURIComponent(step.scene_id)}/composition-draft`
    );
    const created = await apiPost<CompositionManifest>('/compositions', draft);
    return { revision: created.revision ?? '', manifest: created };
  }
  throw new Error('No saved edit or story composition found yet. Open Edit video first.');
}

export function stepRunContext(step: ChatActionStep): RunContext {
  return {
    action: step.action,
    characterId: step.character_id ?? undefined,
    sceneId: step.scene_id ?? undefined,
    shotId: step.shot_id ?? undefined,
    assetId: step.asset_id,
    scriptId: step.script_id,
    outputId: step.output_id ?? undefined
  };
}

/**
 * Shared execution handler for standard chat actions across PlanCard and ActionCard.
 * Returns `{ handled: false }` for ActionCard-only interactive forms/flows.
 */
export async function executeSharedChatStep(
  step: ChatActionStep,
  runner: StepRunner,
  extras: StepExecutionExtras = {}
): Promise<StepExecutionResult> {
  const ctx = stepRunContext(step);
  const post = <T = unknown>(path: string, body?: unknown) =>
    apiPost<T>(proposalPath(path, runner.proposal), body);
  const del = <T = unknown>(path: string, body?: unknown) =>
    apiDel<T>(proposalPath(path, runner.proposal), body);
  const put = <T = unknown>(path: string, body: unknown) =>
    apiPut<T>(proposalPath(path, runner.proposal), body);

  const nav = navHrefFor(step);
  if (nav) {
    return { handled: true, navigated: nav };
  }

  switch (step.action) {
    case 'update_brand': {
      const current = await get<Record<string, unknown>>('/studio/brand');
      const next = {
        ...current,
        ...(step.brand_changes ?? {}),
        revision: current.revision
      };
      const updated = await put<Record<string, unknown>>('/studio/brand', next);
      return { handled: true, ...(updated ?? {}) };
    }
    case 'auto_assign_voices': {
      const res = await post<Record<string, unknown>>('/voice/auto-assign', {
        enable_voice_first: false
      });
      return { handled: true, ...(res ?? {}) };
    }
    case 'generate_character_bible': {
      if (!step.character_id) throw new Error('Character is required.');
      const res = await post<Record<string, unknown>>(
        `/characters/${encodeURIComponent(step.character_id)}/bible`,
        { notes: step.instruction ?? '' }
      );
      return { handled: true, ...(res ?? {}) };
    }
    case 'conversationalize_scenes': {
      const sceneIds = step.scene_ids?.length
        ? step.scene_ids
        : step.scene_id
          ? [step.scene_id]
          : undefined;
      const op = await runner.runBg(
        '/scenes/conversationalize',
        {
          ...(sceneIds ? { scene_ids: sceneIds } : {}),
          instruction: step.instruction ?? '',
          include_shots: true
        },
        'Conversationalize scenes',
        ctx
      );
      return { handled: true, ...((op.result_json as Record<string, unknown>) ?? {}) };
    }
    case 'regenerate_asset': {
      if (!step.asset_id) throw new Error('Asset is required.');
      const asset = await get<Asset>(`/assets/${encodeURIComponent(step.asset_id)}`);
      const op = await runner.runBg(
        `/assets/${encodeURIComponent(step.asset_id)}/regenerate`,
        {
          expected_updated_at: asset.updated_at,
          replace_in_scenes: step.asset_review?.replace_in_scenes ?? true
        },
        'Regenerate asset',
        ctx
      );
      return { handled: true, ...((op.result_json as Record<string, unknown>) ?? {}) };
    }
    case 'recognise_asset': {
      if (!step.asset_id) throw new Error('Asset is required.');
      const res = await post<Record<string, unknown>>(
        `/assets/${encodeURIComponent(step.asset_id)}/recognise`,
        { description: step.instruction ?? '' }
      );
      return { handled: true, ...(res ?? {}) };
    }
    case 'run_selfcheck': {
      const targetId = step.output_id || step.asset_id;
      if (!targetId) throw new Error('Select a clip or image to check.');
      let kind = 'clip';
      if (!step.output_id && step.asset_id) {
        const asset = await get<Asset>(`/assets/${encodeURIComponent(step.asset_id)}`);
        if (asset.type === 'character_reference') kind = 'character_sheet';
        else if (asset.type === 'prop' || asset.type === 'location' || asset.type === 'background') {
          kind = 'reference_asset';
        } else {
          kind = 'scene_picture';
        }
      }
      const res = await post<Record<string, unknown>>('/selfcheck', {
        kind,
        id: targetId,
        force: true
      });
      return { handled: true, ...(res ?? {}) };
    }
    case 'generate_image': {
      const aspect =
        extras.aspectRatio ||
        (await get<{ default_aspect_ratio?: string }>('/settings/app').catch(() => null))?.default_aspect_ratio ||
        '16:9';
      const op = await runner.runBg(
        '/assets/generate',
        {
          prompt: (step.instruction || step.summary || '').trim(),
          aspect_ratio: aspect,
          type: extras.assetType || step.asset_type || 'location'
        },
        'Generate image',
        ctx
      );
      const rj = (op.result_json as Record<string, unknown>) ?? {};
      return { handled: true, ...rj, focusId: op.result_json?.asset_ids?.[0] };
    }
    case 'generate_character_reference': {
      if (!step.character_id) throw new Error('Character is required.');
      const op = await runner.runBg(
        `/characters/${encodeURIComponent(step.character_id)}/reference-sheets`,
        {},
        'Character reference',
        ctx
      );
      return {
        handled: true,
        ...((op.result_json as Record<string, unknown>) ?? { character_id: step.character_id }),
        focusId: step.character_id
      };
    }
    case 'generate_character_references': {
      const op = await runner.runBg(
        '/characters/reference-sheets',
        {
          character_ids: step.character_ids ?? [],
          ...(extras.expectedImageCalls !== undefined ? { expected_image_calls: extras.expectedImageCalls } : {})
        },
        'Character pictures',
        ctx
      );
      return {
        handled: true,
        ...((op.result_json as Record<string, unknown>) ?? {}),
        focusId: step.character_ids?.[0]
      };
    }
    case 'replace_real_people': {
      const op = await runner.runBg(
        '/characters/stand-ins',
        { character_ids: step.character_ids ?? [] },
        'Replace real people',
        ctx
      );
      return {
        handled: true,
        ...((op.result_json as Record<string, unknown>) ?? {}),
        focusId: step.character_ids?.[0]
      };
    }
    case 'tweak_asset': {
      if (!step.asset_id) throw new Error('Asset is required.');
      const op = await runner.runBg(
        `/assets/${encodeURIComponent(step.asset_id)}/tweak`,
        { instruction: step.instruction ?? '' },
        'Tweak image',
        ctx
      );
      return {
        handled: true,
        ...((op.result_json as Record<string, unknown>) ?? { asset_id: step.asset_id }),
        focusId: step.asset_id
      };
    }
    case 'storyboard': {
      if (!step.scene_id) throw new Error('Scene is required.');
      const instruction = (step.instruction ?? '').trim();
      const editCurrent = extras.editCurrent ?? step.edit_current;
      const body =
        instruction || typeof editCurrent === 'boolean' || extras.sourceAssetId
          ? {
              ...(instruction ? { instruction } : {}),
              ...(typeof editCurrent === 'boolean' ? { edit_current: editCurrent } : {}),
              ...(extras.sourceAssetId ? { source_asset_id: extras.sourceAssetId } : {})
            }
          : undefined;
      const op = await runner.runBg(
        `/scenes/${encodeURIComponent(step.scene_id)}/storyboard`,
        body,
        editCurrent ? 'Tweak scene image' : 'Scene image',
        ctx
      );
      return {
        handled: true,
        ...((op.result_json as Record<string, unknown>) ?? { scene_id: step.scene_id }),
        focusId: op.result_json?.asset_id ?? op.scene_id ?? step.scene_id
      };
    }
    case 'audit_storyboard': {
      if (!step.scene_id) throw new Error('Scene is required.');
      const op = await runner.runBg(
        `/scenes/${encodeURIComponent(step.scene_id)}/storyboard/audit`,
        { repair: extras.repairStoryboard ?? true },
        'Audit storyboard',
        ctx
      );
      return {
        handled: true,
        ...((op.result_json as Record<string, unknown>) ?? {}),
        focusId: op.result_json?.asset_id ?? step.scene_id
      };
    }
    case 'generate_shots': {
      if (!step.scene_id) throw new Error('Scene is required.');
      const op = await runner.runBg(
        `/scenes/${encodeURIComponent(step.scene_id)}/shots/generate`,
        {},
        'Generate shots',
        ctx
      );
      return {
        handled: true,
        ...((op.result_json as Record<string, unknown>) ?? { scene_id: step.scene_id }),
        focusId: op.result_json?.scene_id ?? op.scene_id ?? step.scene_id
      };
    }
    case 'generate_scenes': {
      if (!step.scene_id) throw new Error('Scene is required.');
      const res = await post<{ scene_id?: string; id?: string }>(
        `/scenes/${encodeURIComponent(step.scene_id)}/shots/generate`,
        {}
      );
      const id = res?.scene_id ?? res?.id ?? step.scene_id;
      return { handled: true, id, scene_id: id, focusId: id, message: 'Scene shots generated' };
    }
    case 'generate_assets': {
      if (!step.scene_id) throw new Error('Scene is required.');
      const op = await runner.runBg(
        `/scenes/${encodeURIComponent(step.scene_id)}/assets/generate`,
        { instruction: step.instruction ?? '', max_assets: 3 },
        'Generate assets',
        ctx
      );
      return {
        handled: true,
        ...((op.result_json as Record<string, unknown>) ?? {}),
        focusId: op.result_json?.asset_ids?.[0]
      };
    }
    case 'insert_scenes': {
      const count = Math.max(1, Math.min(6, Math.round(Number(step.scene_count) || 1)));
      const op = await runner.runBg(
        '/scenes/insert',
        {
          ...(step.script_id ? { script_id: step.script_id } : {}),
          ...(step.after_scene_id ? { after_scene_id: step.after_scene_id } : {}),
          scene_count: count,
          instruction: step.instruction ?? '',
          ...(step.target_duration ? { target_duration: step.target_duration } : {})
        },
        count === 1 ? 'Adding scene' : `Adding ${count} scenes`,
        ctx
      );
      const rj = (op.result_json as Record<string, unknown> & { scene_ids?: string[] }) ?? {};
      const firstId = rj.scene_ids?.[0];
      return { handled: true, ...rj, ...(firstId ? { id: firstId, focusId: firstId } : {}) };
    }
    case 'refine_scene': {
      if (!step.scene_id) throw new Error('Scene is required.');
      const r = await post<{ scene?: { id?: string }; note?: string }>(
        `/scenes/${encodeURIComponent(step.scene_id)}/refine`,
        { instruction: step.instruction ?? '' }
      );
      return {
        handled: true,
        ...r,
        id: r?.scene?.id ?? step.scene_id,
        scene_id: step.scene_id,
        focusId: step.scene_id,
        message: r?.note || 'Scene refined'
      };
    }
    case 'refine_shot': {
      if (!step.shot_id) throw new Error('Shot is required.');
      const r = await post<{ shot?: { id?: string }; note?: string }>(
        `/shots/${encodeURIComponent(step.shot_id)}/refine`,
        { instruction: step.instruction ?? '' }
      );
      return {
        handled: true,
        ...r,
        id: r?.shot?.id ?? step.shot_id,
        focusId: step.shot_id,
        message: r?.note || 'Shot refined'
      };
    }
    case 'make_voice_tracks': {
      if (!step.scene_id) throw new Error('Scene is required.');
      const op = await runner.runBg(
        `/scenes/${encodeURIComponent(step.scene_id)}/voice-tracks`,
        {},
        'Voice tracks',
        ctx
      );
      return { handled: true, ...((op.result_json as Record<string, unknown>) ?? {}), focusId: step.scene_id };
    }
    case 'render_scene': {
      if (!step.scene_id) throw new Error('Scene is required.');
      const op = await runner.runBg(
        `/scenes/${encodeURIComponent(step.scene_id)}/render`,
        { use_scene_cast: true, ...(extras.renderConfirm ?? {}) },
        'Render scene',
        ctx
      );
      return {
        handled: true,
        ...((op.result_json as Record<string, unknown>) ?? {}),
        focusId: op.result_json?.job_id
      };
    }
    case 'render_shot': {
      if (!step.scene_id || !step.shot_id) throw new Error('Scene and shot are required.');
      const started = await post<{ job_id: string }>('/render/from-shot', {
        scene_id: step.scene_id,
        shot_id: step.shot_id
      });
      return {
        handled: true,
        ...(started ?? {}),
        focusId: started?.job_id,
        message: started?.job_id ? `Render started — job ${started.job_id}` : 'Render started'
      };
    }
    case 'retry_render': {
      if (!step.output_id) throw new Error('Output take is required.');
      const started = await post<{ job_id: string }>(`/outputs/${encodeURIComponent(step.output_id)}/retry`);
      return {
        handled: true,
        ...(started ?? {}),
        focusId: started?.job_id,
        message: started?.job_id ? `Corrective re-render started — job ${started.job_id}` : 'Re-render started'
      };
    }
    case 'finish_video':
    case 'render_scenes':
    case 'generate_storyboards':
    case 'resync_export': {
      await runner.onautopilot?.({
        script_id: step.script_id,
        scene_ids: step.scene_ids,
        videos_only: step.action === 'render_scenes',
        keyframes_only: step.action === 'generate_storyboards',
        resync_export: step.action === 'resync_export'
      });
      return { handled: true, started: true };
    }
    case 'set_scene_background': {
      const targetIds = step.scene_ids?.length ? step.scene_ids : step.scene_id ? [step.scene_id] : [];
      if (!step.asset_id || !targetIds.length) throw new Error('Asset and scene are required.');
      const updated = await post<{ asset_id: string; updated_scene_ids?: string[] }>('/scenes/batch-background', {
        asset_id: step.asset_id,
        scene_ids: targetIds,
        replace_existing: true
      });
      const n = updated?.updated_scene_ids?.length ?? targetIds.length;
      return {
        handled: true,
        ...(updated ?? {}),
        focusId: updated?.updated_scene_ids?.[0] ?? targetIds[0],
        message: `Background applied to ${n} ${n === 1 ? 'scene' : 'scenes'}`
      };
    }
    case 'edit_timeline': {
      const { manifest } = await resolveManifestForStep(step);
      const planned = await post<{ manifest: CompositionManifest }>('/director/composition-plan', {
        instruction: step.instruction ?? '',
        manifest,
        allow_speech_edits: !!step.allow_speech_edits
      });
      const saved = await apiPost<CompositionManifest>('/compositions', planned.manifest);
      return { handled: true, revision: saved.revision };
    }
    case 'generate_captions': {
      const { manifest } = await resolveManifestForStep(step);
      const generated = await post<{ captions?: CompositionManifest['captions'] }>(
        '/compositions/captions/from-script',
        { clips: manifest.clips, audio: manifest.audio }
      );
      const saved = await apiPost<CompositionManifest>('/compositions', {
        ...manifest,
        captions: generated.captions ?? manifest.captions
      });
      return { handled: true, revision: saved.revision, caption_count: generated.captions?.length ?? 0 };
    }
    case 'localize_captions': {
      const { manifest } = await resolveManifestForStep(step);
      const captions = manifest.captions?.length
        ? manifest.captions
        : (
            await post<{ captions?: CompositionManifest['captions'] }>(
              '/compositions/captions/from-script',
              { clips: manifest.clips, audio: manifest.audio }
            )
          ).captions ?? [];
      if (!captions.length) throw new Error('No captions to translate.');
      const lang = step.target_language || 'English';
      const loc = await post<{ captions: CompositionManifest['captions']; language: string }>(
        '/compositions/localize',
        { language: lang, captions }
      );
      const variants = [
        ...(manifest.caption_variants ?? []).filter(v => v.language !== lang),
        { language: lang, captions: loc.captions }
      ];
      const saved = await apiPost<CompositionManifest>('/compositions', {
        ...manifest,
        captions: loc.captions,
        caption_variants: variants
      });
      return { handled: true, revision: saved.revision, language: lang };
    }
    case 'generate_voiceover': {
      const { manifest } = await resolveManifestForStep(step);
      const res = await post<{
        items?: Array<{ asset_id: string; start: number; duration: number; original_duration?: number }>;
        mode?: 'keep' | 'replace';
        native_clip_ids?: string[];
        mute_clip_ids?: string[];
      }>('/compositions/voiceover', { clips: manifest.clips, mode: 'replace', speed_up: true });
      const existingAudio = manifest.audio.filter(a => !String(a.asset_id).startsWith('voiceover_'));
      const newAudio = (res.items ?? []).map((item, idx) => ({
        id: `voice-${Date.now()}-${idx}`,
        asset_id: item.asset_id,
        start: item.start,
        trim: 0,
        duration: item.duration,
        original_duration: item.original_duration ?? item.duration,
        speed: 1,
        has_audio: true,
        volume: 1
      }));
      const voiced = applyVoiceSound(manifest.clips, [...existingAudio, ...newAudio], {
        mode: res.mode ?? 'replace',
        native: res.native_clip_ids ?? [],
        mute: res.mute_clip_ids ?? [],
        lowerMusic: true
      });
      const saved = await apiPost<CompositionManifest>('/compositions', {
        ...manifest,
        clips: voiced.clips,
        audio: voiced.audio
      });
      return { handled: true, revision: saved.revision, voiceover_count: newAudio.length };
    }
    case 'accept_ai_edit':
    case 'discard_ai_edit': {
      const rev = step.composition_revision || step.revision_id;
      if (!rev) throw new Error('Composition revision is required.');
      const res = await post<Record<string, unknown>>(`/compositions/${encodeURIComponent(rev)}/ai-edit`, {
        decision: step.action === 'accept_ai_edit' ? 'accept' : 'discard'
      });
      return { handled: true, ...(res ?? {}) };
    }
    case 'listen_composition': {
      const { revision } = await resolveManifestForStep(step);
      const op = await runner.runBg(`/compositions/${encodeURIComponent(revision)}/listen`, {}, 'Listen to film', ctx);
      return { handled: true, ...((op.result_json as Record<string, unknown>) ?? { revision }) };
    }
    case 'export_composition': {
      const { revision } = await resolveManifestForStep(step);
      const op = await runner.runBg(
        `/compositions/${encodeURIComponent(revision)}/run`,
        { operation: 'render', revision },
        'Export video',
        ctx
      );
      return { handled: true, ...((op.result_json as Record<string, unknown>) ?? { revision }) };
    }
    case 'ai_edit': {
      const sid = step.script_id || runner.options?.episodes?.at(-1)?.script_id;
      if (!sid) throw new Error('Story script is required for AI edit.');
      const op = await runner.runBg(
        `/scripts/${encodeURIComponent(sid)}/ai-edit`,
        {
          ...(step.composition_revision ? { revision: step.composition_revision } : {}),
          ...(step.instruction ? { instruction: step.instruction } : {}),
          ...(step.allow_speech_edits ? { allow_speech_edits: true } : {}),
          auto_accept: runner.mode === 'full',
          export: runner.mode === 'full'
        },
        'AI edit',
        ctx
      );
      return { handled: true, ...((op.result_json as Record<string, unknown>) ?? {}) };
    }
    case 'delete_character': {
      if (!step.character_id) throw new Error('Character is required.');
      await del(`/characters/${encodeURIComponent(step.character_id)}`);
      return { handled: true, deleted: step.character_id, message: 'Character deleted' };
    }
    case 'delete_scene': {
      if (!step.scene_id) throw new Error('Scene is required.');
      const deleted = await del<{ shots_deleted?: number }>(`/scenes/${encodeURIComponent(step.scene_id)}`);
      return {
        handled: true,
        ...(deleted ?? {}),
        message: `Scene deleted — ${deleted?.shots_deleted ?? 0} shots removed`
      };
    }
    case 'delete_shot': {
      if (!step.shot_id) throw new Error('Shot is required.');
      await del(`/shots/${encodeURIComponent(step.shot_id)}`);
      return {
        handled: true,
        deleted: step.shot_id,
        ...(step.scene_id ? { scene_id: step.scene_id } : {}),
        focusId: step.scene_id ?? undefined,
        message: 'Shot deleted'
      };
    }
    case 'delete_asset': {
      if (!step.asset_id) throw new Error('Asset is required.');
      await del(`/assets/${encodeURIComponent(step.asset_id)}?force=1`);
      return { handled: true, deleted: step.asset_id, message: 'Asset deleted' };
    }
    case 'delete_episode': {
      if (!step.script_id) throw new Error('Episode is required.');
      const keep = extras.keepEpisodeScenes ? '?keep_scenes=1' : '';
      const deleted = await del<{ deleted_scenes?: number }>(`/scripts/${encodeURIComponent(step.script_id)}${keep}`);
      return {
        handled: true,
        ...(deleted ?? {}),
        message: `Episode deleted${extras.keepEpisodeScenes ? ' (scenes kept)' : ` (${deleted?.deleted_scenes ?? 0} scenes removed)`}`
      };
    }
    case 'delete_output': {
      if (!step.output_id) throw new Error('Output take is required.');
      await del(`/outputs/${encodeURIComponent(step.output_id)}`);
      return { handled: true, deleted: step.output_id, message: 'Video take deleted' };
    }
    default:
      return { handled: false };
  }
}
