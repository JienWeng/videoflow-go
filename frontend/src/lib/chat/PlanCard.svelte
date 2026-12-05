<script lang="ts">
  import { onDestroy, untrack } from 'svelte';
  import {
    applyChatPlan,
    del as apiDel,
    get,
    post as apiPost,
    put as apiPut,
    undoBatchRevision
  } from '$lib/api';
  import { errorMessage } from '$lib/errors';
  import { runBackgroundOp, type Op } from '$lib/ops';
  import type { Asset, Scene } from '$lib/api-types';
  import type { CompositionManifest, SavedComposition } from '$lib/composition/types';
  import { Button } from '$lib/components/ui/button';
  import { Badge } from '$lib/components/ui/badge';
  import * as Item from '$lib/components/ui/item';
  import Check from '@lucide/svelte/icons/check';
  import LoaderCircle from '@lucide/svelte/icons/loader-circle';
  import Play from '@lucide/svelte/icons/play';
  import RotateCcw from '@lucide/svelte/icons/rotate-ccw';
  import Trash2 from '@lucide/svelte/icons/trash-2';
  import X from '@lucide/svelte/icons/x';
  import { toast } from 'svelte-sonner';
  import {
    ACTION_LABELS,
    DESTRUCTIVE_ACTIONS,
    EDITOR_PANELS,
    videoOptionLabel,
    type OpHandle
  } from './action-helpers';
  import { latestEdit } from '$lib/composition/ai-edit';
  import { applyVoiceSound } from '$lib/studio/speech';
  import {
    actionCostClass,
    partitionPlanSteps,
    resolveStepVariables,
    shouldAutoRunPlan,
    type ChatMode
  } from './policy';
  import type { ChatActionStep, ChatIntent, ChatOptions, RunContext } from './types';

  type StepStatus = 'pending' | 'running' | 'done' | 'failed' | 'skipped';

  let {
    intent,
    options,
    mode = 'manual',
    autoRun = false,
    onautostart,
    onbusy,
    onran,
    onfocus,
    onop,
    onautopilot
  }: {
    intent: ChatIntent;
    options?: ChatOptions;
    mode?: ChatMode;
    autoRun?: boolean;
    onautostart?: () => void;
    onbusy?: (busy: boolean) => void;
    onran?: (result: unknown, ctx?: RunContext) => void | Promise<void>;
    onfocus?: (id: string) => void;
    onop?: (label: string, ctx: RunContext) => OpHandle | undefined;
    onautopilot?: (run: {
      script_id?: string;
      scene_ids?: string[];
      videos_only?: boolean;
      keyframes_only?: boolean;
      resync_export?: boolean;
    }) => void | Promise<void>;
  } = $props();

  let unmounted = false;
  onDestroy(() => {
    unmounted = true;
  });

  function intentToFallbackSteps(src: ChatIntent): ChatActionStep[] {
    if (Array.isArray(src.steps) && src.steps.length > 0) {
      return src.steps;
    }
    return [
      {
        action: src.action,
        summary: src.idea ?? src.instruction ?? ACTION_LABELS[src.action] ?? src.action,
        scene_id: src.scene_id,
        after_scene_id: src.after_scene_id,
        after_shot_id: src.after_shot_id,
        scene_ids: src.scene_ids,
        shot_id: src.shot_id,
        shot_ids: src.shot_ids,
        merge_ids: src.merge_ids,
        character_id: src.character_id,
        character_ids: src.character_ids,
        asset_id: src.asset_id,
        asset_type: src.asset_type,
        output_id: src.output_id,
        script_id: src.script_id,
        episode_number: src.episode_number,
        episode_title: src.episode_title,
        scene_count: src.scene_count,
        operation: src.operation,
        job_id: src.job_id,
        op_id: src.op_id,
        revision_id: src.revision_id,
        batch_id: src.batch_id,
        switch_to: src.switch_to,
        sound_mode: src.sound_mode,
        music: src.music,
        editor_panel: src.editor_panel,
        target_duration: src.target_duration,
        target_language: src.target_language,
        composition_revision: src.composition_revision,
        allow_speech_edits: src.allow_speech_edits,
        steering_note: src.steering_note,
        pause_after_stage: src.pause_after_stage,
        skip_scene_ids: src.skip_scene_ids,
        skip_steps: src.skip_steps,
        instruction: src.instruction ?? src.idea ?? undefined,
        edit_current: src.edit_current,
        character_changes: src.character_changes,
        asset_changes: src.asset_changes,
        asset_review: src.asset_review,
        scene_changes: src.scene_changes,
        production_changes: src.production_changes,
        shot_changes: src.shot_changes,
        spoken_lines_op: src.spoken_lines_op,
        voice_changes: src.voice_changes,
        style_changes: src.style_changes,
        settings_changes: src.settings_changes,
        brand_changes: src.brand_changes,
        shot_details: src.shot_details
      }
    ];
  }

  const steps = $derived(intentToFallbackSteps(intent));
  let checked = $state<boolean[]>(
    untrack(() => steps.map(s => actionCostClass(s.action) !== 'destructive'))
  );
  $effect(() => {
    const len = steps.length;
    if (checked.length !== len) {
      checked = steps.map(s => actionCostClass(s.action) !== 'destructive');
    }
  });

  let statuses = $state<StepStatus[]>(untrack(() => steps.map(() => 'pending')));
  let stepErrors = $state<Record<number, string>>({});
  let busy = $state(false);
  let ran = $state(false);
  let undoing = $state(false);
  let undone = $state(false);
  let batchRevisionIds = $state<string[]>([]);

  $effect(() => {
    const b = busy;
    untrack(() => onbusy?.(b));
  });

  const selectedCount = $derived(checked.filter(Boolean).length);
  const hasDestructiveSelected = $derived(
    steps.some((s, i) => checked[i] && DESTRUCTIVE_ACTIONS.has(s.action))
  );
  const anyUndoable = $derived(!undone && batchRevisionIds.length > 0);

  function proposalPath(path: string): string {
    return intent.director_proposal
      ? `${path}${path.includes('?') ? '&' : '?'}director_proposal=${encodeURIComponent(intent.director_proposal)}`
      : path;
  }
  const post = <T = unknown>(path: string, body?: unknown) => apiPost<T>(proposalPath(path), body);
  const del = <T = unknown>(path: string, body?: unknown) => apiDel<T>(proposalPath(path), body);
  const put = <T = unknown>(path: string, body: unknown) => apiPut<T>(proposalPath(path), body);

  function costBadge(action: string): { label: string; variant: 'secondary' | 'outline' | 'destructive' } {
    const cls = actionCostClass(action);
    if (cls === 'destructive') return { label: 'Destructive', variant: 'destructive' };
    if (cls === 'paid') return { label: 'Credits', variant: 'secondary' };
    if (cls === 'visual') return { label: 'Image credits', variant: 'outline' };
    return { label: 'Free', variant: 'outline' };
  }

  function stepSubtitle(step: ChatActionStep): string {
    if (step.summary && step.summary.trim() && step.summary.trim() !== ACTION_LABELS[step.action]) {
      return step.summary.trim();
    }
    const parts: string[] = [];
    if (step.scene_id) {
      const s = options?.scenes?.find(x => x.id === step.scene_id);
      parts.push(s?.title || step.scene_id);
    }
    if (step.character_id) {
      const c = options?.characters?.find(x => x.id === step.character_id);
      parts.push(c?.name || step.character_id);
    }
    if (step.output_id) {
      const o = options?.outputs?.find(x => x.id === step.output_id);
      parts.push(o ? videoOptionLabel(o) : step.output_id);
    }
    if (step.instruction) parts.push(step.instruction);
    if (step.steering_note) parts.push(step.steering_note);
    if (step.music) parts.push(`Music: ${step.music}`);
    if (step.target_language) parts.push(step.target_language);
    return parts.join(' · ');
  }

  function navHrefFor(step: ChatActionStep): string | null {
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

  async function resolveManifestForStep(step: ChatActionStep): Promise<{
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

  function runBg(
    path: string,
    body: unknown,
    label: string,
    ctx: RunContext
  ): Promise<Op> {
    return new Promise((resolve, reject) => {
      const handle = onop?.(label, ctx);
      void runBackgroundOp(proposalPath(path), body, {
        label,
        onStarted: opId => handle?.started?.(opId),
        onDone: async op => {
          await handle?.done(op);
          resolve(op);
        },
        onFail: op => {
          handle?.fail(op);
          reject(new Error(op.error || `${label} failed.`));
        }
      }).catch(reject);
    });
  }

  async function executeSingleStep(step: ChatActionStep): Promise<Record<string, unknown>> {
    const ctx: RunContext = {
      action: step.action,
      characterId: step.character_id ?? undefined,
      sceneId: step.scene_id ?? undefined,
      shotId: step.shot_id ?? undefined,
      assetId: step.asset_id,
      scriptId: step.script_id,
      outputId: step.output_id ?? undefined
    };
    const nav = navHrefFor(step);
    if (nav) {
      return { navigated: nav };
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
        return updated ?? {};
      }
      case 'auto_assign_voices': {
        const res = await post<Record<string, unknown>>('/voice/auto-assign', {
          enable_voice_first: false
        });
        return res ?? {};
      }
      case 'generate_character_bible': {
        if (!step.character_id) throw new Error('Character is required.');
        const res = await post<Record<string, unknown>>(
          `/characters/${encodeURIComponent(step.character_id)}/bible`,
          { notes: step.instruction ?? '' }
        );
        return res ?? {};
      }
      case 'conversationalize_scenes': {
        const sceneIds = step.scene_ids?.length
          ? step.scene_ids
          : step.scene_id
            ? [step.scene_id]
            : undefined;
        const op = await runBg(
          '/scenes/conversationalize',
          {
            ...(sceneIds ? { scene_ids: sceneIds } : {}),
            instruction: step.instruction ?? '',
            include_shots: true
          },
          'Conversationalize scenes',
          ctx
        );
        return (op.result_json as Record<string, unknown>) ?? {};
      }
      case 'regenerate_asset': {
        if (!step.asset_id) throw new Error('Asset is required.');
        const asset = await get<Asset>(`/assets/${encodeURIComponent(step.asset_id)}`);
        const op = await runBg(
          `/assets/${encodeURIComponent(step.asset_id)}/regenerate`,
          {
            expected_updated_at: asset.updated_at,
            replace_in_scenes: step.asset_review?.replace_in_scenes ?? true
          },
          'Regenerate asset',
          ctx
        );
        return (op.result_json as Record<string, unknown>) ?? {};
      }
      case 'recognise_asset': {
        if (!step.asset_id) throw new Error('Asset is required.');
        const res = await post<Record<string, unknown>>(
          `/assets/${encodeURIComponent(step.asset_id)}/recognise`,
          { description: step.instruction ?? '' }
        );
        return res ?? {};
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
        return res ?? {};
      }
      case 'generate_image': {
        const app = await get<{ default_aspect_ratio?: string }>('/settings/app').catch(() => null);
        const op = await runBg(
          '/assets/generate',
          {
            prompt: (step.instruction || step.summary || '').trim(),
            aspect_ratio: app?.default_aspect_ratio || '16:9',
            type: step.asset_type || 'location'
          },
          'Generate image',
          ctx
        );
        return (op.result_json as Record<string, unknown>) ?? {};
      }
      case 'generate_character_reference': {
        if (!step.character_id) throw new Error('Character is required.');
        const op = await runBg(
          `/characters/${encodeURIComponent(step.character_id)}/reference-sheets`,
          {},
          'Character reference',
          ctx
        );
        return (op.result_json as Record<string, unknown>) ?? { character_id: step.character_id };
      }
      case 'generate_character_references': {
        const op = await runBg(
          '/characters/reference-sheets',
          { character_ids: step.character_ids ?? [] },
          'Character pictures',
          ctx
        );
        return (op.result_json as Record<string, unknown>) ?? {};
      }
      case 'replace_real_people': {
        const op = await runBg(
          '/characters/stand-ins',
          { character_ids: step.character_ids ?? [] },
          'Replace real people',
          ctx
        );
        return (op.result_json as Record<string, unknown>) ?? {};
      }
      case 'tweak_asset': {
        if (!step.asset_id) throw new Error('Asset is required.');
        const op = await runBg(
          `/assets/${encodeURIComponent(step.asset_id)}/tweak`,
          { instruction: step.instruction ?? '' },
          'Tweak image',
          ctx
        );
        return (op.result_json as Record<string, unknown>) ?? { asset_id: step.asset_id };
      }
      case 'storyboard': {
        if (!step.scene_id) throw new Error('Scene is required.');
        const op = await runBg(
          `/scenes/${encodeURIComponent(step.scene_id)}/storyboard`,
          {
            ...(step.instruction ? { instruction: step.instruction } : {}),
            ...(typeof step.edit_current === 'boolean' ? { edit_current: step.edit_current } : {})
          },
          'Scene image',
          ctx
        );
        return (op.result_json as Record<string, unknown>) ?? { scene_id: step.scene_id };
      }
      case 'audit_storyboard': {
        if (!step.scene_id) throw new Error('Scene is required.');
        const op = await runBg(
          `/scenes/${encodeURIComponent(step.scene_id)}/storyboard/audit`,
          { repair: true },
          'Audit storyboard',
          ctx
        );
        return (op.result_json as Record<string, unknown>) ?? {};
      }
      case 'generate_shots': {
        if (!step.scene_id) throw new Error('Scene is required.');
        const op = await runBg(
          `/scenes/${encodeURIComponent(step.scene_id)}/shots/generate`,
          { auto_assets: true },
          'Generate shots',
          ctx
        );
        return (op.result_json as Record<string, unknown>) ?? { scene_id: step.scene_id };
      }
      case 'generate_scenes': {
        if (!step.scene_id) throw new Error('Scene is required.');
        const scene = await post<Scene>(`/scenes/${encodeURIComponent(step.scene_id)}/generate`, {});
        return { id: scene.id, scene_id: scene.id };
      }
      case 'generate_assets': {
        if (!step.scene_id) throw new Error('Scene is required.');
        const op = await runBg(
          `/scenes/${encodeURIComponent(step.scene_id)}/assets/generate`,
          { instruction: step.instruction ?? '', max_assets: 3 },
          'Generate assets',
          ctx
        );
        return (op.result_json as Record<string, unknown>) ?? {};
      }
      case 'insert_scenes': {
        const op = await runBg(
          '/scenes/insert',
          {
            ...(step.script_id ? { script_id: step.script_id } : {}),
            ...(step.after_scene_id ? { after_scene_id: step.after_scene_id } : {}),
            scene_count: step.scene_count ?? 1,
            instruction: step.instruction ?? ''
          },
          'Add scenes',
          ctx
        );
        const rj = (op.result_json as Record<string, unknown> & { scene_ids?: string[] }) ?? {};
        return { ...rj, ...(rj.scene_ids?.[0] ? { id: rj.scene_ids[0] } : {}) };
      }
      case 'refine_scene': {
        if (!step.scene_id) throw new Error('Scene is required.');
        const r = await post<{ scene: Scene }>(`/scenes/${encodeURIComponent(step.scene_id)}/refine`, {
          instruction: step.instruction ?? ''
        });
        return { id: r.scene?.id ?? step.scene_id, scene_id: step.scene_id };
      }
      case 'refine_shot': {
        if (!step.shot_id) throw new Error('Shot is required.');
        const r = await post<{ shot: { id: string } }>(`/shots/${encodeURIComponent(step.shot_id)}/refine`, {
          instruction: step.instruction ?? ''
        });
        return { id: r.shot?.id ?? step.shot_id };
      }
      case 'make_voice_tracks': {
        if (!step.scene_id) throw new Error('Scene is required.');
        const op = await runBg(
          `/scenes/${encodeURIComponent(step.scene_id)}/voice-tracks`,
          {},
          'Voice tracks',
          ctx
        );
        return (op.result_json as Record<string, unknown>) ?? {};
      }
      case 'render_scene': {
        if (!step.scene_id) throw new Error('Scene is required.');
        const op = await runBg(
          `/scenes/${encodeURIComponent(step.scene_id)}/render`,
          { use_scene_cast: true },
          'Render scene',
          ctx
        );
        return (op.result_json as Record<string, unknown>) ?? {};
      }
      case 'render_shot': {
        if (!step.scene_id || !step.shot_id) throw new Error('Scene and shot are required.');
        const started = await post<{ job_id: string }>('/render/from-shot', {
          scene_id: step.scene_id,
          shot_id: step.shot_id
        });
        return started ?? {};
      }
      case 'retry_render': {
        if (!step.output_id) throw new Error('Output take is required.');
        const started = await post<{ job_id: string }>(
          `/outputs/${encodeURIComponent(step.output_id)}/retry`
        );
        return started ?? {};
      }
      case 'finish_video':
      case 'render_scenes':
      case 'generate_storyboards':
      case 'resync_export': {
        await onautopilot?.({
          script_id: step.script_id,
          scene_ids: step.scene_ids,
          videos_only: step.action === 'render_scenes',
          keyframes_only: step.action === 'generate_storyboards',
          resync_export: step.action === 'resync_export'
        });
        return { started: true };
      }
      case 'edit_timeline': {
        const { manifest } = await resolveManifestForStep(step);
        const planned = await post<{ manifest: CompositionManifest }>('/director/composition-plan', {
          instruction: step.instruction ?? '',
          manifest,
          allow_speech_edits: !!step.allow_speech_edits
        });
        const saved = await apiPost<CompositionManifest>('/compositions', planned.manifest);
        return { revision: saved.revision };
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
        return { revision: saved.revision, caption_count: generated.captions?.length ?? 0 };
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
        return { revision: saved.revision, language: lang };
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
        return { revision: saved.revision, voiceover_count: newAudio.length };
      }
      case 'accept_ai_edit':
      case 'discard_ai_edit': {
        const rev = step.composition_revision || step.revision_id;
        if (!rev) throw new Error('Composition revision is required.');
        const res = await post<Record<string, unknown>>(
          `/compositions/${encodeURIComponent(rev)}/ai-edit`,
          { decision: step.action === 'accept_ai_edit' ? 'accept' : 'discard' }
        );
        return res ?? {};
      }
      case 'listen_composition': {
        const { revision } = await resolveManifestForStep(step);
        const op = await runBg(
          `/compositions/${encodeURIComponent(revision)}/listen`,
          {},
          'Listen to film',
          ctx
        );
        return (op.result_json as Record<string, unknown>) ?? { revision };
      }
      case 'export_composition': {
        const { revision } = await resolveManifestForStep(step);
        const op = await runBg(
          `/compositions/${encodeURIComponent(revision)}/run`,
          { operation: 'render', revision },
          'Export video',
          ctx
        );
        return (op.result_json as Record<string, unknown>) ?? { revision };
      }
      case 'ai_edit': {
        const sid = step.script_id || options?.episodes?.at(-1)?.script_id;
        if (!sid) throw new Error('Story script is required for AI edit.');
        const op = await runBg(
          `/scripts/${encodeURIComponent(sid)}/ai-edit`,
          {
            ...(step.composition_revision ? { revision: step.composition_revision } : {}),
            ...(step.instruction ? { instruction: step.instruction } : {}),
            ...(step.allow_speech_edits ? { allow_speech_edits: true } : {}),
            auto_accept: mode === 'full',
            export: mode === 'full'
          },
          'AI edit',
          ctx
        );
        return (op.result_json as Record<string, unknown>) ?? {};
      }
      case 'delete_character': {
        if (!step.character_id) throw new Error('Character is required.');
        await del(`/characters/${encodeURIComponent(step.character_id)}`);
        return { deleted: step.character_id };
      }
      case 'delete_scene': {
        if (!step.scene_id) throw new Error('Scene is required.');
        return await del<Record<string, unknown>>(`/scenes/${encodeURIComponent(step.scene_id)}`);
      }
      case 'delete_shot': {
        if (!step.shot_id) throw new Error('Shot is required.');
        await del(`/shots/${encodeURIComponent(step.shot_id)}`);
        return { deleted: step.shot_id };
      }
      case 'delete_asset': {
        if (!step.asset_id) throw new Error('Asset is required.');
        await del(`/assets/${encodeURIComponent(step.asset_id)}?force=1`);
        return { deleted: step.asset_id };
      }
      case 'delete_episode': {
        if (!step.script_id) throw new Error('Episode is required.');
        return await del<Record<string, unknown>>(
          `/scripts/${encodeURIComponent(step.script_id)}`
        );
      }
      case 'delete_output': {
        if (!step.output_id) throw new Error('Output take is required.');
        await del(`/outputs/${encodeURIComponent(step.output_id)}`);
        return { deleted: step.output_id };
      }
      default:
        throw new Error(`Unsupported step action: ${step.action}`);
    }
  }

  async function applySelected() {
    if (busy || selectedCount === 0) return;
    busy = true;
    stepErrors = {};
    statuses = steps.map((_, i) => (checked[i] ? 'pending' : 'skipped'));

    const chunks = partitionPlanSteps(steps, checked);
    const resolvedByIndex: Record<number, Record<string, unknown>> = {};
    let focusTarget: string | undefined;

    try {
      for (const chunk of chunks) {
        if (chunk.kind === 'batch') {
          for (const idx of chunk.indices) statuses[idx] = 'running';
          const localMap: Record<number, number> = {};
          chunk.indices.forEach((origIdx, localIdx) => {
            localMap[origIdx] = localIdx;
          });
          const payloadSteps = chunk.steps.map(st =>
            resolveStepVariables(st, resolvedByIndex, localMap)
          );
          try {
            const resp = await applyChatPlan({
              label: intent.reply?.slice(0, 80) || `${payloadSteps.length} chat edit(s)`,
              steps: payloadSteps as Record<string, unknown>[]
            });
            if (resp.batch_revision_id) {
              batchRevisionIds = [...batchRevisionIds, resp.batch_revision_id];
            }
            chunk.indices.forEach((origIdx, localIdx) => {
              const r = (resp.results?.[localIdx] ?? {}) as Record<string, unknown>;
              resolvedByIndex[origIdx] = r;
              statuses[origIdx] = 'done';
              if (typeof r.id === 'string' && r.id) focusTarget = r.id;
              else if (typeof r.scene_id === 'string' && r.scene_id) focusTarget = r.scene_id;
            });
          } catch (err) {
            const msg = errorMessage(err);
            for (const idx of chunk.indices) {
              statuses[idx] = 'failed';
              stepErrors[idx] = msg;
            }
            throw err;
          }
        } else {
          const idx = chunk.index;
          statuses[idx] = 'running';
          const resolvedStep = resolveStepVariables(chunk.step, resolvedByIndex);
          try {
            const r = await executeSingleStep(resolvedStep);
            resolvedByIndex[idx] = r;
            statuses[idx] = 'done';
            if (typeof r.id === 'string' && r.id) focusTarget = r.id;
            else if (typeof r.scene_id === 'string' && r.scene_id) focusTarget = r.scene_id;
          } catch (err) {
            const msg = errorMessage(err);
            statuses[idx] = 'failed';
            stepErrors[idx] = msg;
            throw err;
          }
        }
      }
      if (!unmounted) {
        ran = true;
        toast.success(
          steps.length === 1
            ? `${ACTION_LABELS[steps[0].action] ?? 'Action'} done`
            : `Applied ${selectedCount} plan ${selectedCount === 1 ? 'step' : 'steps'}`
        );
      }
      await onran?.({ applied: true, results: resolvedByIndex }, { action: steps[0]?.action ?? intent.action });
      if (focusTarget) onfocus?.(focusTarget);
    } catch (e) {
      toast.error(errorMessage(e));
    } finally {
      if (!unmounted) busy = false;
    }
  }

  async function undoPlan() {
    if (undoing || !anyUndoable) return;
    undoing = true;
    try {
      let reverted = 0;
      for (const revId of [...batchRevisionIds].reverse()) {
        const r = await undoBatchRevision(revId);
        reverted += r.reverted ?? 0;
      }
      undone = true;
      toast.success(
        reverted > 0
          ? `Undid ${reverted} ${reverted === 1 ? 'change' : 'changes'}`
          : 'Reverted plan changes'
      );
      await onran?.({ undone: true }, { action: 'undo_edit' });
    } catch (e) {
      toast.error(`Undo failed: ${errorMessage(e)}`);
    } finally {
      undoing = false;
    }
  }

  let autoStarted = false;
  $effect(() => {
    if (autoStarted || busy || ran) return;
    if (!autoRun || !shouldAutoRunPlan(steps, mode, false)) return;
    autoStarted = true;
    onautostart?.();
    untrack(() => void applySelected());
  });
</script>

<Item.Root variant="outline" class="mt-2 w-full items-start">
  <Item.Content class="min-w-0 space-y-2.5">
    <div class="flex flex-wrap items-center justify-between gap-2">
      <div>
        <Item.Title>{steps.length > 1 ? `Plan (${steps.length} steps)` : ACTION_LABELS[steps[0]?.action] ?? 'Action'}</Item.Title>
        <Item.Description>
          {#if steps.length > 1}
            Review and apply the steps below in order.
          {:else}
            {steps[0]?.summary || 'Review and confirm this action.'}
          {/if}
        </Item.Description>
      </div>
      {#if anyUndoable}
        <Button
          size="sm"
          variant="outline"
          class="h-7 rounded-full px-3 text-xs"
          disabled={undoing || busy}
          onclick={() => void undoPlan()}
        >
          <RotateCcw class="size-3.5 mr-1" />
          {undoing ? 'Undoing…' : 'Undo'}
        </Button>
      {:else if undone}
        <Badge variant="secondary" class="text-[11px]">Undone</Badge>
      {/if}
    </div>

    <ul class="space-y-1.5">
      {#each steps as step, i (i)}
        {@const badge = costBadge(step.action)}
        {@const status = statuses[i] ?? 'pending'}
        {@const subtitle = stepSubtitle(step)}
        {@const navHref = navHrefFor(step)}
        <li class="rounded-md border border-border/80 bg-muted/20 px-2.5 py-2 text-xs">
          <div class="flex items-start gap-2">
            {#if !navHref}
              <input
                type="checkbox"
                class="mt-0.5 size-3.5 shrink-0 accent-primary"
                disabled={busy || ran}
                bind:checked={checked[i]}
                aria-label={`Include step ${i + 1}: ${ACTION_LABELS[step.action] ?? step.action}`}
              />
            {/if}
            <div class="min-w-0 flex-1 space-y-0.5">
              <div class="flex flex-wrap items-center gap-1.5">
                <span class="font-medium text-foreground">
                  {steps.length > 1 ? `${i + 1}. ` : ''}{ACTION_LABELS[step.action] ?? step.action.replaceAll('_', ' ')}
                </span>
                <Badge variant={badge.variant} class="h-4 px-1.5 text-[10px]">{badge.label}</Badge>
                {#if status === 'running'}
                  <LoaderCircle class="size-3.5 animate-spin text-primary" />
                {:else if status === 'done'}
                  <Check class="size-3.5 text-emerald-500" />
                {:else if status === 'failed'}
                  <X class="size-3.5 text-destructive" />
                {/if}
              </div>
              {#if subtitle}
                <p class="text-[11px] text-muted-foreground break-words">{subtitle}</p>
              {/if}
              {#if stepErrors[i]}
                <p role="alert" class="text-[11px] text-destructive">{stepErrors[i]}</p>
              {/if}
              {#if navHref}
                <div class="pt-1">
                  <Button size="sm" variant="outline" class="h-7 rounded-full px-3 text-xs" href={navHref}>
                    {ACTION_LABELS[step.action] ?? 'Open'}
                  </Button>
                </div>
              {/if}
            </div>
          </div>
        </li>
      {/each}
    </ul>

    {#if !steps.every(s => !!navHrefFor(s)) && !ran}
      <div class="flex flex-wrap items-center gap-2 pt-0.5">
        <Button
          size="sm"
          variant={hasDestructiveSelected ? 'destructive' : 'default'}
          class="rounded-full px-4"
          disabled={busy || selectedCount === 0}
          onclick={() => void applySelected()}
        >
          {#if busy}
            <LoaderCircle class="size-3.5 mr-1 animate-spin" />
          {:else if hasDestructiveSelected}
            <Trash2 class="size-3.5 mr-1" />
          {:else}
            <Play class="size-3.5 mr-1" />
          {/if}
          {#if busy}
            Applying…
          {:else if steps.length === 1}
            {hasDestructiveSelected ? 'Confirm delete' : ACTION_LABELS[steps[0].action] ?? 'Run'}
          {:else}
            Apply {selectedCount} {selectedCount === 1 ? 'step' : 'steps'}
          {/if}
        </Button>
      </div>
    {/if}
  </Item.Content>
</Item.Root>
