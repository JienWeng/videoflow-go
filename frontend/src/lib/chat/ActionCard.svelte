<script lang="ts">
  import { errorMessage } from '$lib/errors';
  import { editHref } from '$lib/editor/links';
  import AIEditPanel from '$lib/studio/AIEditPanel.svelte';
  import CreativeBriefEditor from '$lib/brief/CreativeBriefEditor.svelte';
  import { normalizeBrief, missingBriefFields, confirmedBriefRequest } from '$lib/brief/brief';
  let newRenderVersion = $state(false);
  let unmounted = false;
  onDestroy(() => {
    unmounted = true;
  });
  import ProductionControls from '$lib/production/ProductionControls.svelte';
  let renderPlanId = $state(''),
    renderQuote = $state({ calls: 0, seconds: 0, storyboards: 0 });
  import { onDestroy, untrack } from 'svelte';
  import { del as apiDel, get, mediaUrl, patch as apiPatch, post as apiPost, put as apiPut } from '$lib/api';
  import ScriptFitReview from '$lib/scenes/ScriptFitReview.svelte';
  import FullAutoCost from '$lib/costs/FullAutoCost.svelte';
  import VoiceTrackPlayer from './VoiceTrackPlayer.svelte';
  import { normalizeChatIntent } from './intent';
  import { formatSceneOptionLabel } from './resume';
  import {
    ACTION_LABELS,
    AUTO_ASKED,
    DESTRUCTIVE_ACTIONS,
    EDITOR_PANELS,
    SCENE_SELECT_ACTIONS,
    composeDevelopedIdea,
    needsShot,
    videoOptionLabel,
    type IdeaOptions,
    type OpHandle
  } from './action-helpers';
  import { shouldAutoRunAction, type ChatMode } from './policy';
  import { runBackgroundOp, type Op } from '$lib/ops';
  import type {
    Asset,
    AssetPlan,
    Character,
    CharacterSheetPlan,
    PlannedAsset,
    ProjectStylePreset,
    Scene,
    SceneReferenceState,
    ScriptFit,
    Shot,
    SpeechRepair,
    StyleFields
  } from '$lib/api-types';
  import type { ChatIntent, ChatOptions, RunContext, VoiceTrack } from './types';

  import { Badge } from '$lib/components/ui/badge';
  import { Button } from '$lib/components/ui/button';
  import * as Item from '$lib/components/ui/item';
  import { Textarea } from '$lib/components/ui/textarea';
  import Lightbulb from '@lucide/svelte/icons/lightbulb';
  import LoaderCircle from '@lucide/svelte/icons/loader-circle';
  import Play from '@lucide/svelte/icons/play';
  import Trash2 from '@lucide/svelte/icons/trash-2';
  import Save from '@lucide/svelte/icons/save';
  import SquarePen from '@lucide/svelte/icons/square-pen';
  import ArrowLeft from '@lucide/svelte/icons/arrow-left';
  import ArrowUp from '@lucide/svelte/icons/arrow-up';
  import ArrowDown from '@lucide/svelte/icons/arrow-down';
  import IconTip from './IconTip.svelte';
  import { toast } from 'svelte-sonner';

  let {
    intent: rawIntent,
    options,
    onran,
    onfocus,
    onop,
    onsuggest,
    onbriefchange,
    onreference,
    onbusy,
    auto = false,
    full = false,
    onautostart
  }: {
    /** Auto mode: run this step right away when it is free and ready. */
    auto?: boolean;
    /** Full auto: also start the paid steps in AUTO_FULL by themselves. */
    full?: boolean;
    onautostart?: () => void;
    onbusy?: (busy: boolean) => void;
    intent: ChatIntent;
    options: ChatOptions;
    onran?: (result: unknown, ctx?: RunContext) => void | Promise<void>;
    onfocus?: (id: string) => void;
    /** Called when a background op launches; returns done/fail callbacks. */
    onop?: (label: string, ctx: RunContext) => OpHandle | undefined;
    onsuggest?: (text: string) => void;
    onbriefchange?: (brief: ReturnType<typeof normalizeBrief>) => void;
    onreference?: (preset: ProjectStylePreset, style: StyleFields) => void;
  } = $props();

  let intent = $derived(normalizeChatIntent(rawIntent));
  function proposalPath(path: string): string {
    return intent.director_proposal
      ? `${path}${path.includes('?') ? '&' : '?'}director_proposal=${encodeURIComponent(intent.director_proposal)}`
      : path;
  }
  const post = <T = unknown>(path: string, body?: unknown) => apiPost<T>(proposalPath(path), body);
  const del = <T = unknown>(path: string, body?: unknown) => apiDel<T>(proposalPath(path), body);
  const patch = <T = unknown>(path: string, body: unknown) => apiPatch<T>(proposalPath(path), body);
  const put = <T = unknown>(path: string, body?: unknown) => apiPut<T>(proposalPath(path), body);

  // Each card gets one fixed intent, so plain init from props is fine.
  let busy = $state(false);
  $effect(() => {
    const b = busy;
    untrack(() => onbusy?.(b));
  });
  let sceneSetupBlocking = $state(true);
  // Full auto waits to render a scene by itself until its speech fits its clips.
  let speechHold = $state(true);
  // svelte-ignore state_referenced_locally
  let idea = $state(intent.idea ?? '');
  let creationBrief = $state(untrack(() => normalizeBrief(intent.creation_brief, intent.idea ?? '')));
  let briefConfirmed = $state(false);
  function editBrief(brief: ReturnType<typeof normalizeBrief>) {
    creationBrief = brief;
    briefConfirmed = false;
    onbriefchange?.(JSON.parse(JSON.stringify(brief)));
  }
  // svelte-ignore state_referenced_locally
  let characterId = $state(intent.character_id ?? '');
  // update_character: the assistant's rewritten fields, editable before saving.
  const changeFields = [
    { key: 'name', label: 'Name' },
    { key: 'appearance', label: 'Appearance' },
    { key: 'description', label: 'Description' },
    { key: 'personality', label: 'Personality' }
  ] as const;
  let characterDraft = $state<Record<string, string>>(
    untrack(() => {
      const out: Record<string, string> = {};
      for (const f of changeFields) {
        const val = intent.character_changes?.[f.key];
        if (typeof val === 'string') out[f.key] = val;
      }
      return out;
    })
  );
  let remakeReference = $state(true);
  const changedCharacter = $derived(options.characters.find(c => c.id === characterId));
  let newCharName = $state(
    untrack(() => (typeof intent.character_changes?.name === 'string' ? intent.character_changes.name : '').trim())
  );
  let newCharAppearance = $state(
    untrack(() => (typeof intent.character_changes?.appearance === 'string' ? intent.character_changes.appearance : ''))
  );
  let newCharDescription = $state(
    untrack(() => (typeof intent.character_changes?.description === 'string' ? intent.character_changes.description : ''))
  );
  let newCharPersonality = $state(
    untrack(() => (typeof intent.character_changes?.personality === 'string' ? intent.character_changes.personality : ''))
  );
  let makeNewCharRef = $state(false);
  let linkOperation = $state(
    untrack(() => intent.operation || (intent.action === 'manage_asset_link' ? 'attach' : 'add'))
  );
  let assetId = $state(untrack(() => intent.asset_id ?? ''));
  const selectedAssetOption = $derived((options.assets ?? []).find(a => a.id === assetId));
  const imageAssets = $derived((options.assets ?? []).filter(a => a.is_image !== false));
  const selectedCharacterOption = $derived(options.characters.find(c => c.id === characterId));
  const batchSceneIds = $derived(intent.scene_ids?.length ? intent.scene_ids : []);
  const batchCharIds = $derived(intent.character_ids?.length ? intent.character_ids : []);
  let shotDuration = $state(
    untrack(() => {
      const d = Number(intent.shot_details?.duration);
      return Number.isFinite(d) && d > 0 ? Math.max(1, Math.min(12, Math.round(d))) : 4;
    })
  );
  let shotCamera = $state(untrack(() => intent.shot_details?.camera ?? ''));
  let shotMovement = $state(untrack(() => intent.shot_details?.movement ?? ''));
  let scriptId = $state(
    untrack(() => intent.script_id ?? (options.episodes?.length === 1 ? options.episodes[0].script_id : ''))
  );
  let deleteEpisodeScenes = $state(true);
  const selectedEpisode = $derived((options.episodes ?? []).find(e => e.script_id === scriptId));
  let assetDraftName = $state(
    untrack(() => intent.asset_changes?.name ?? (options.assets ?? []).find(a => a.id === (intent.asset_id ?? ''))?.name ?? '')
  );
  let assetDraftType = $state(
    untrack(() => {
      const t = intent.asset_changes?.type;
      if (t) return t;
      const cur = (options.assets ?? []).find(a => a.id === (intent.asset_id ?? ''))?.type;
      return cur === 'background' ? 'location' : cur || '';
    })
  );
  let assetDraftDescription = $state(
    untrack(
      () =>
        intent.asset_changes?.description ??
        (options.assets ?? []).find(a => a.id === (intent.asset_id ?? ''))?.description ??
        ''
    )
  );
  function syncAssetDraft(id: string) {
    const opt = (options.assets ?? []).find(a => a.id === id);
    if (!opt) return;
    assetDraftName = opt.name ?? '';
    assetDraftType = opt.type === 'background' ? 'location' : opt.type;
    assetDraftDescription = opt.description ?? '';
  }
  let storyFormat = $state(untrack(() => (intent.action === 'generate_image' ? '1:1' : '9:16')));
  let imageType = $state(untrack(() => intent.asset_type ?? 'other'));
  // svelte-ignore state_referenced_locally
  let castIds: string[] = $state(
    Array.isArray(intent.cast_ids) && intent.cast_ids.length
      ? [...intent.cast_ids]
      : intent.character_id
        ? [intent.character_id]
        : []
  );
  // svelte-ignore state_referenced_locally
  let sceneId = $state(intent.scene_id ?? '');
  // svelte-ignore state_referenced_locally
  let insertAfter = $state(
    untrack(() => intent.after_scene_id ?? (intent.action === 'insert_scenes' ? (intent.scene_id ?? '') : ''))
  );
  // svelte-ignore state_referenced_locally
  let insertCount = $state(untrack(() => Math.max(1, Math.min(6, Number(intent.scene_count) || 1))));
  const selectedScene = $derived(options.scenes.find(s => s.id === sceneId));
  // svelte-ignore state_referenced_locally
  let shotId = $state(intent.shot_id ?? '');
  // svelte-ignore state_referenced_locally
  let outputId = $state(intent.output_id ?? '');
  let shots = $state<{ id: string; shot_order: number; prompt: string }[]>([]);
  let orderedShots = $state<{ id: string; shot_order: number; prompt: string }[]>(
    untrack(() => (intent.action === 'reorder_shots' && intent.shots?.length ? [...intent.shots] : []))
  );
  let orderedScenes = $state<{ id: string; title: string; duration?: number }[]>(
    untrack(() => {
      if (intent.action !== 'reorder_scenes') return [];
      if (intent.scenes?.length) return [...intent.scenes];
      return options.scenes.map(s => ({ id: s.id, title: s.title || s.id, duration: s.duration }));
    })
  );
  function moveItem<T>(list: T[], index: number, delta: number): T[] {
    const next = index + delta;
    if (next < 0 || next >= list.length) return list;
    const copy = [...list];
    const [item] = copy.splice(index, 1);
    copy.splice(next, 0, item);
    return copy;
  }
  let maxAssets = $state(4);
  let autoAssets = $state(true);
  let plannedAssets = $state<PlannedAsset[] | null>(null);
  // fit_script: the scene's lines before and after, shown until the owner saves them.
  let scriptFit = $state<ScriptFit | null>(null);
  // repair_clip_speech: the flagged clip's lines before and after and the price of the
  // new clip; the clip is made again only on the second click (Full auto: by itself).
  let speechRepair = $state<SpeechRepair | null>(null);
  let repairStarted = $state(false);
  const repairChanges = $derived.by(() => {
    if (!speechRepair) return [];
    const after = new Map(speechRepair.after.map(l => [l.id, l.text]));
    return speechRepair.before
      .filter(l => speechRepair?.line_ids.includes(l.id))
      .map(l => ({ id: l.id, before: l.text, after: after.get(l.id) ?? '' }));
  });
  const repairQuote = $derived.by(() => {
    const q = speechRepair?.quote;
    if (!q) return '';
    if (q.blocked) return `It can't be made again right now: ${q.blocked}`;
    const clips = q.calls === 1 ? '1 clip' : `${q.calls} clips`;
    return `Making “${speechRepair?.scene_title}” again: ${clips}, ${q.seconds} s of new video${q.storyboards ? ' and a new storyboard (image credits)' : ''}. Uses video credits.`;
  });
  // Ideation phase for generate_script: null = phase 1 (raw idea),
  // set = phase 2 (pick one of the developed concepts).
  let ideaOptions = $state<IdeaOptions | null>(null);
  let selectedIdea = $state(0);
  let developing = $state(false);

  let repairStoryboard = $state(false);
  const editorTarget = $derived(EDITOR_PANELS[intent.editor_panel as string] ?? EDITOR_PANELS.edit);

  // generate_character_references: who is drawn, and whether the picture service can do it now.
  const sheetCharacters = $derived(intent.characters ?? []);
  let sheetProblem = $state('');
  let sheetChecking = $state(false);
  let sheetError = $state('');
  async function loadSheetPlan(ids: string) {
    if (!ids) return;
    sheetChecking = true;
    sheetError = '';
    try {
      const plan = await get<CharacterSheetPlan>(`/characters/reference-sheets?character_ids=${encodeURIComponent(ids)}`);
      sheetProblem = plan.ready ? '' : (plan.problem ?? '');
    } catch (e) {
      sheetError = errorMessage(e);
      sheetProblem = '';
    } finally {
      sheetChecking = false;
    }
  }
  $effect(() => {
    if (intent.action !== 'generate_character_references' || !intent.character_ids?.length) return;
    const ids = intent.character_ids.join(',');
    untrack(() => void loadSheetPlan(ids));
  });

  // make_voice_tracks: the scene's dialogue tracks, read for free when the card opens.
  // storyboard: live preview of current scene image and tweak vs regenerate option.
  let boardRefState = $state<SceneReferenceState | null>(null);
  let editCurrent = $state(untrack(() => intent.edit_current ?? Boolean(intent.has_storyboard && intent.idea?.trim())));
  $effect(() => {
    if (intent.action !== 'storyboard' || !sceneId) {
      boardRefState = null;
      return;
    }
    const id = sceneId;
    untrack(() => {
      get<SceneReferenceState>(`/scenes/${encodeURIComponent(id)}/references`)
        .then(state => (boardRefState = state))
        .catch(() => (boardRefState = null));
    });
  });
  const currentBoardAsset = $derived.by(() => {
    const list = boardRefState?.storyboards ?? [];
    if (!list.length) return null;
    return (
      list.find(a => a.id === boardRefState?.active_storyboard_id) ??
      list.find(a => a.metadata_json?.consistency_review !== 'rejected') ??
      null
    );
  });
  const currentBoardUrl = $derived(
    currentBoardAsset?.file_path
      ? mediaUrl(currentBoardAsset.file_path)
      : sceneId === intent.scene_id && intent.current_storyboard_url
        ? mediaUrl(intent.current_storyboard_url)
        : ''
  );
  const hasExistingBoard = $derived(!!currentBoardUrl || (sceneId === intent.scene_id && !!intent.has_storyboard));
  const isTweakMode = $derived(hasExistingBoard && editCurrent);

  let voiceTracks = $state<VoiceTrack[]>([]);
  // approve_clips: what Approve all did.
  let approvalResult = $state('');
  $effect(() => {
    if (intent.action !== 'make_voice_tracks' || !sceneId) return;
    const id = sceneId;
    untrack(() => {
      get<{ tracks: VoiceTrack[] }>(`/scenes/${encodeURIComponent(id)}/voice-tracks`)
        .then(r => {
          if (!unmounted) voiceTracks = r.tracks ?? [];
        })
        .catch(() => {
          if (!unmounted) voiceTracks = [];
        }); // the button's own request reports any problem
    });
  });

  let shotsLoading = $state(false);
  let shotsError = $state('');
  async function loadShots() {
    shotId = intent.shot_id && sceneId === intent.scene_id ? intent.shot_id : '';
    shots = [];
    shotsError = '';
    if (!sceneId) return;
    shotsLoading = true;
    try {
      shots = await get(`/scenes/${sceneId}/shots`);
      if (shotId && !shots.some(s => s.id === shotId)) shotId = '';
      if (intent.action === 'reorder_shots' && (sceneId !== intent.scene_id || !orderedShots.length)) {
        orderedShots = shots.map(s => ({ id: s.id, shot_order: s.shot_order, prompt: s.prompt }));
      }
    } catch (e) {
      shotsError = errorMessage(e);
    } finally {
      shotsLoading = false;
    }
  }

  // svelte-ignore state_referenced_locally
  if ((needsShot(intent.action) || intent.action === 'manage_asset_link' || intent.action === 'reorder_shots') && sceneId) loadShots();

  const ready = $derived.by(() => {
    switch (intent.action) {
      case 'generate_image':
        return !!idea.trim();
      case 'create_character':
        return !!newCharName.trim();
      case 'delete_character':
      case 'generate_character_reference':
        return !!characterId;
      case 'generate_character_references':
        return !!intent.character_ids?.length && !sheetProblem;
      case 'replace_real_people':
      case 'approve_clips':
        return true;
      case 'set_sound_mode':
        return intent.sound_mode === 'together' || intent.sound_mode === 'voice_first';
      case 'make_voice_tracks':
        return !!sceneId;
      case 'update_character':
        return (
          !!characterId &&
          (Object.values(characterDraft).some(v => v?.trim()) || Object.keys(extraCharacterFields()).length > 0)
        );
      case 'manage_scene_cast':
        return !!(batchSceneIds.length || sceneId) && !!(batchCharIds.length || characterId);
      case 'manage_asset_link': {
        const sceneAttachOk =
          linkOperation !== 'attach' ||
          !!shotId ||
          !selectedAssetOption ||
          ['prop', 'location', 'background'].includes(selectedAssetOption.type);
        return !!assetId && (!!shotId || (!!sceneId && sceneAttachOk));
      }
      case 'generate_script':
        return creationBrief.idea.trim().length > 0 && missingBriefFields(creationBrief).length === 0 && briefConfirmed;
      case 'insert_scenes':
        return idea.trim().length > 0;
      case 'create_shot':
        return !!sceneId && idea.trim().length > 0;
      case 'reorder_shots':
        return !!sceneId && orderedShots.length >= 2;
      case 'reorder_scenes':
        return orderedScenes.length >= 2;
      case 'tweak_asset':
        return !!assetId && idea.trim().length > 0;
      case 'update_asset':
        return !!assetId && !!(assetDraftName.trim() || assetDraftType || assetDraftDescription.trim());
      case 'delete_asset':
        return !!assetId;
      case 'delete_episode':
        return !!scriptId;
      case 'delete_output':
        return !!outputId;
      case 'generate_scenes':
      case 'generate_shots':
      case 'audit_storyboard':
      case 'render_scene':
      case 'generate_assets':
      case 'delete_scene':
      case 'plan_assets':
      case 'fit_script':
        return !!sceneId;
      case 'storyboard':
        return !!sceneId && (!hasExistingBoard || !editCurrent || idea.trim().length > 0);
      case 'set_scene_background':
        return !!intent.asset_id && !!(intent.scene_ids?.length || sceneId);
      case 'refine_scene':
        return !!sceneId && idea.trim().length > 0;
      case 'render_shot':
      case 'delete_shot':
        return !!sceneId && !!shotId;
      case 'refine_shot':
        return !!sceneId && !!shotId && idea.trim().length > 0;
      case 'style_ingest':
        return true;
      case 'retry_render':
        return !!outputId;
      case 'repair_clip_speech':
        return !!outputId && !repairStarted && !speechRepair?.quote.blocked;
      default:
        return false;
    }
  });

  const readyHint = $derived.by(() => {
    switch (intent.action) {
      case 'generate_image':
        return !idea.trim() ? 'Describe the image you want to generate above.' : '';
      case 'create_character':
        return !newCharName.trim() ? 'Enter a character name above.' : '';
      case 'delete_character':
      case 'generate_character_reference':
        return !characterId ? 'Choose a character above.' : '';
      case 'generate_character_references':
        return sheetProblem || (!intent.character_ids?.length ? 'No characters selected.' : '');
      case 'update_character':
        return !characterId
          ? 'Choose a character above.'
          : !Object.values(characterDraft).some(v => v?.trim()) && Object.keys(extraCharacterFields()).length === 0
            ? 'Edit at least one character field above before saving.'
            : '';
      case 'manage_scene_cast':
        return !(batchSceneIds.length || sceneId)
          ? 'Choose a scene above.'
          : !(batchCharIds.length || characterId)
            ? 'Choose a character above.'
            : '';
      case 'manage_asset_link': {
        if (!assetId) return 'Choose an asset above.';
        if (!shotId && !sceneId) return 'Choose a scene or shot above.';
        if (
          linkOperation === 'attach' &&
          !shotId &&
          selectedAssetOption &&
          !['prop', 'location', 'background'].includes(selectedAssetOption.type)
        ) {
          return 'Scene links only accept prop or location assets (choose a shot or pick a prop/location).';
        }
        return '';
      }
      case 'generate_script': {
        if (!creationBrief.idea.trim()) return 'Describe your story idea above.';
        const missing = missingBriefFields(creationBrief);
        if (missing.length) return `Fill in ${missing.join(', ')} in the creative brief above.`;
        if (!briefConfirmed) return 'Click "Confirm creative brief" above before creating.';
        return '';
      }
      case 'insert_scenes':
        return !idea.trim() ? 'Describe the scene(s) to add above.' : '';
      case 'create_shot':
        return !sceneId ? 'Choose a scene above.' : !idea.trim() ? 'Describe what happens in this shot.' : '';
      case 'reorder_shots':
        return !sceneId ? 'Choose a scene above.' : orderedShots.length < 2 ? 'Need at least 2 shots in this scene to reorder.' : '';
      case 'reorder_scenes':
        return orderedScenes.length < 2 ? 'Need at least 2 scenes to reorder.' : '';
      case 'tweak_asset':
        return !assetId ? 'Choose an image asset above.' : !idea.trim() ? 'Describe how to tweak this image.' : '';
      case 'update_asset':
        return !assetId
          ? 'Choose an asset above.'
          : !(assetDraftName.trim() || assetDraftType || assetDraftDescription.trim())
            ? 'Edit at least one field above before saving.'
            : '';
      case 'delete_asset':
        return !assetId ? 'Choose an asset above.' : '';
      case 'delete_episode':
        return !scriptId ? 'Choose an episode above.' : '';
      case 'delete_output':
        return !outputId ? 'Choose a finished video above.' : '';
      case 'storyboard':
        if (!sceneId) return 'Choose a scene above.';
        if (hasExistingBoard && editCurrent && !idea.trim()) return 'Describe what to tweak in the current scene image.';
        return '';
      case 'set_scene_background':
        return !(intent.scene_ids?.length || sceneId) ? 'Choose a scene above.' : '';
      case 'refine_scene':
        return !sceneId ? 'Choose a scene above.' : !idea.trim() ? 'Describe what should change in this scene.' : '';
      case 'render_shot':
      case 'delete_shot':
        return !sceneId ? 'Choose a scene above.' : !shotId ? 'Choose a shot above.' : '';
      case 'refine_shot':
        return !sceneId ? 'Choose a scene above.' : !shotId ? 'Choose a shot above.' : !idea.trim() ? 'Describe what should change in this shot.' : '';
      case 'render_scene':
        if (!sceneId) return 'Choose a scene above.';
        if (sceneSetupBlocking) return 'Resolve the scene production issue above before rendering.';
        return '';
      case 'retry_render':
        return !outputId ? 'Choose a finished video above (or render a scene first).' : '';
      case 'repair_clip_speech':
        return !outputId ? 'No clip selected.' : speechRepair?.quote.blocked || '';
      case 'generate_scenes':
      case 'generate_shots':
      case 'audit_storyboard':
      case 'generate_assets':
      case 'delete_scene':
      case 'plan_assets':
      case 'fit_script':
      case 'make_voice_tracks':
        return !sceneId ? 'Choose a scene above.' : '';
      default:
        return '';
    }
  });

  /** Phase 1 -> 2: develop the raw idea into two mature concept options. */
  async function developIdeas() {
    developing = true;
    try {
      const seed = creationBrief.idea.trim() || idea.trim();
      const result = await post<IdeaOptions>('/ideas/develop', { idea: seed });
      ideaOptions = result;
      selectedIdea = result.recommended_index ?? 0;
      idea = composeDevelopedIdea(seed, ideaOptions, selectedIdea);
      editBrief({ ...creationBrief, idea });
    } catch (e) {
      toast.error(errorMessage(e));
    } finally {
      developing = false;
    }
  }

  /** Long generations run as background ops: busy holds until the op is terminal. */
  async function runInBackground(
    path: string,
    body: unknown,
    label: string,
    focus: (op: Op) => string | undefined,
    ctx?: RunContext
  ) {
    busy = true;
    const handle = ctx ? onop?.(label, ctx) : undefined;
    try {
      await runBackgroundOp(proposalPath(path), body, {
        label,
        onStarted: opId => handle?.started?.(opId),
        onDone: async op => {
          if (!unmounted) busy = false;
          await handle?.done(op); // settle the chat progress row (thumbs + nav chips) first
          await onran?.(op.result_json ?? op, ctx); // let the canvas refresh before zooming to the new node
          const focusId = focus(op);
          if (focusId) onfocus?.(focusId);
        },
        onFail: op => {
          if (!unmounted) busy = false;
          handle?.fail(op);
        }
      });
    } catch (e) {
      if (!unmounted) busy = false;
      handle?.fail({ error: errorMessage(e) } as Op);
      toast.error(errorMessage(e));
    }
  }

  function extraCharacterFields(): Record<string, unknown> {
    const raw = intent.character_changes as Record<string, unknown> | undefined;
    if (!raw) return {};
    const out: Record<string, unknown> = {};
    if (Array.isArray(raw.visual_rules) && raw.visual_rules.length) out.visual_rules_json = raw.visual_rules;
    if (Array.isArray(raw.voice_rules) && raw.voice_rules.length) out.voice_rules_json = raw.voice_rules;
    if (typeof raw.sample_dialogue === 'string' && raw.sample_dialogue.trim()) out.sample_dialogue = raw.sample_dialogue.trim();
    if (Array.isArray(raw.reference_asset_ids) && raw.reference_asset_ids.length) {
      out.reference_asset_ids_json = raw.reference_asset_ids;
    }
    return out;
  }

  let autoStarted = false;
  $effect(() => {
    const mode: ChatMode = full ? 'full' : auto ? 'auto' : 'manual';
    if (
      autoStarted ||
      busy ||
      !ready ||
      !(
        AUTO_ASKED.has(intent.action) ||
        (auto && shouldAutoRunAction(intent.action, mode, false, { videoSwitch: !!intent.video_switch }))
      )
    )
      return;
    if (intent.action === 'render_scene' && speechHold) return;
    if (intent.action === 'ai_edit') return;
    autoStarted = true;
    onautostart?.();
    untrack(() => void run());
  });
  async function run() {
    const ctx: RunContext = {
      action: intent.action,
      characterId: characterId || undefined,
      sceneId: sceneId || undefined,
      shotId: shotId || undefined,
      assetId: assetId || undefined,
      scriptId: scriptId || undefined,
      outputId: outputId || undefined
    };
    if (intent.action === 'repair_clip_speech') return repairClipSpeech(ctx);
    switch (intent.action) {
      case 'generate_script': {
        if (!ready) {
          toast.error('Complete and confirm the creative brief first');
          return;
        }
        const brief = confirmedBriefRequest(creationBrief, briefConfirmed);
        briefConfirmed = false;
        return runInBackground(
          '/videos/generate?background=true',
          {
            ...brief,
            character_ids: castIds,
            create_characters: true,
            review_before_render: true,
            ...(full ? { first_image_only: true } : {})
          },
          'Story & reference images',
          op => op.result_json?.scene_ids?.[0],
          ctx
        );
      }
      case 'generate_image':
        return runInBackground(
          '/assets/generate',
          { prompt: idea.trim(), aspect_ratio: storyFormat, type: imageType },
          'Image generation',
          op => op.result_json?.asset_ids?.[0],
          ctx
        );
      case 'update_character': {
        const changes: Record<string, unknown> = {
          ...Object.fromEntries(
            Object.entries(characterDraft)
              .map(([k, v]) => [k, v.trim()])
              .filter(([, v]) => v)
          ),
          ...extraCharacterFields()
        };
        busy = true;
        try {
          await patch(`/characters/${encodeURIComponent(characterId)}`, changes);
          toast.success(`${changedCharacter?.name ?? 'Character'} updated`);
        } catch (e) {
          busy = false;
          toast.error(errorMessage(e));
          return;
        }
        busy = false;
        if (remakeReference)
          return runInBackground(
            `/characters/${characterId}/reference-sheets`,
            {},
            'Character reference',
            () => characterId,
            ctx
          );
        await onran?.({ character_id: characterId }, ctx);
        onfocus?.(characterId);
        return;
      }
      case 'approve_clips': {
        busy = true;
        try {
          const r = await apiPost<{ message: string; script_id?: string; script_ids?: string[]; approved?: unknown[]; already_approved?: unknown[]; skipped: { label: string; reason: string }[] }>('/clips/approve-all', {
            // The user asked in words to approve the videos: that includes flagged ones.
            include_flagged: true,
            ...(intent.script_id ? { script_id: intent.script_id } : {})
          });
          approvalResult = r.message;
          if (r.skipped?.length) toast.warning(r.message);
          else toast.success(r.message);
          // Every story whose clips were approved gets its final video.
          const stories = r.script_ids?.length ? r.script_ids : [r.script_id || intent.script_id].filter((id): id is string => !!id);
          await onran?.({ approved: true, script_ids: stories, count: (r.approved?.length ?? 0) + (r.already_approved?.length ?? 0), skipped: r.skipped?.length ?? 0 }, ctx);
        } catch (e) {
          toast.error(errorMessage(e));
        } finally {
          busy = false;
        }
        return;
      }
      case 'set_sound_mode': {
        busy = true;
        try {
          await apiPut('/sound-mode', { sound_mode: intent.sound_mode });
          // Voice first through a service that takes no voice: the same click moves videos to one that does.
          if (intent.sound_mode === 'voice_first' && intent.video_switch)
            await apiPut('/video-services/routing', { mode: intent.video_switch.mode, model: intent.video_switch.model, provider: intent.video_switch.provider });
          toast.success(intent.sound_mode === 'voice_first' ? 'Voice first: speech is made before each clip' : 'Picture and voices are made together');
          await onran?.({ sound_mode: intent.sound_mode }, ctx);
        } catch (e) {
          toast.error(errorMessage(e));
        } finally {
          busy = false;
        }
        return;
      }
      case 'make_voice_tracks':
        return runInBackground(
          `/scenes/${encodeURIComponent(sceneId)}/voice-tracks`,
          {},
          'Voice tracks',
          op => {
            if (!unmounted) voiceTracks = ((op.result_json as { tracks?: VoiceTrack[] } | undefined)?.tracks ?? []);
            return sceneId;
          },
          ctx
        );
      case 'replace_real_people':
        return runInBackground(
          '/characters/stand-ins',
          { character_ids: intent.character_ids ?? [] },
          'Fictional characters',
          () => intent.character_ids?.[0],
          ctx
        );
      case 'generate_character_references':
        return runInBackground(
          '/characters/reference-sheets',
          { character_ids: intent.character_ids ?? [], expected_image_calls: intent.image_calls },
          'Character pictures',
          () => intent.character_ids?.[0],
          ctx
        );
      case 'generate_character_reference':
        return runInBackground(
          `/characters/${characterId}/reference-sheets`,
          {},
          'Character reference',
          () => characterId,
          ctx
        );
      case 'audit_storyboard':
        return runInBackground(
          `/scenes/${sceneId}/storyboard/audit`,
          { repair: repairStoryboard },
          'Storyboard visual audit',
          op => op.result_json?.asset_id ?? sceneId,
          ctx
        );
      case 'storyboard': {
        const trimmed = idea.trim();
        const body =
          trimmed || hasExistingBoard
            ? {
                instruction: trimmed,
                edit_current: hasExistingBoard && editCurrent,
                ...(currentBoardAsset?.id ? { source_asset_id: currentBoardAsset.id } : {})
              }
            : undefined;
        return runInBackground(
          `/scenes/${sceneId}/storyboard`,
          body,
          isTweakMode ? 'Tweak scene image' : 'Scene image',
          op => op.result_json?.asset_id ?? op.scene_id ?? sceneId,
          ctx
        );
      }
      case 'render_scene': {
        const quote = { ...renderQuote };
        const anotherVersion = newRenderVersion;
        newRenderVersion = false;
        return runInBackground(
          `/scenes/${sceneId}/render`,
          {
            use_scene_cast: true,
            new_version: anotherVersion,
            confirmed_plan_id: renderPlanId,
            confirmed_calls: quote.calls,
            confirmed_seconds: quote.seconds,
            confirmed_storyboard_calls: quote.storyboards
          },
          'Render scene',
          op => op.result_json?.job_id,
          ctx
        );
      }
      case 'generate_shots':
        return runInBackground(
          `/scenes/${sceneId}/shots/generate`,
          { auto_assets: autoAssets },
          'Shot generation',
          op => op.result_json?.scene_id ?? op.scene_id ?? sceneId,
          ctx
        );
      case 'generate_assets':
        return runInBackground(
          `/scenes/${sceneId}/assets/generate`,
          { instruction: idea.trim(), max_assets: maxAssets },
          'Asset generation',
          op => op.result_json?.asset_ids?.[0],
          ctx
        );
      case 'insert_scenes': {
        const count = Math.max(1, Math.min(6, Math.round(Number(insertCount) || 1)));
        return runInBackground(
          '/scenes/insert',
          {
            script_id: intent.script_id || undefined,
            after_scene_id: insertAfter || undefined,
            scene_count: count,
            instruction: idea.trim(),
            ...(intent.target_duration ? { target_duration: intent.target_duration } : {})
          },
          count === 1 ? 'Adding scene' : `Adding ${count} scenes`,
          op => op.result_json?.scene_ids?.[0],
          ctx
        );
      }
      case 'tweak_asset':
        return runInBackground(
          `/assets/${encodeURIComponent(assetId)}/tweak`,
          { instruction: idea.trim() },
          'Tweak image',
          () => assetId,
          ctx
        );
    }
    busy = true;
    try {
      let result: unknown;
      let focusId: string | undefined;
      switch (intent.action) {
        case 'create_character': {
          const payload = {
            name: newCharName.trim(),
            appearance: newCharAppearance.trim(),
            description: newCharDescription.trim(),
            personality: newCharPersonality.trim(),
            ...extraCharacterFields()
          };
          const created = await post<Character>('/characters', payload);
          if (sceneId && created?.id) {
            await apiPost(`/scenes/${encodeURIComponent(sceneId)}/cast/${encodeURIComponent(created.id)}`);
          }
          result = created;
          focusId = created?.id;
          ctx.characterId = created?.id;
          toast.success(`Character “${created?.name || payload.name}” created`);
          if (makeNewCharRef && created?.id) {
            return runBackgroundOp(
              `/characters/${encodeURIComponent(created.id)}/reference-sheets`,
              {},
              {
                label: 'Character reference',
                onDone: async () => {
                  await onran?.(created, ctx);
                  onfocus?.(created.id);
                },
                onFail: async () => {
                  await onran?.(created, ctx);
                }
              }
            );
          }
          break;
        }
        case 'delete_character': {
          await del(`/characters/${encodeURIComponent(characterId)}`);
          result = { deleted: characterId };
          toast.success(`${selectedCharacterOption?.name ?? 'Character'} deleted`);
          break;
        }
        case 'manage_scene_cast': {
          const targetScenes = batchSceneIds.length ? batchSceneIds : sceneId ? [sceneId] : [];
          const targetChars = batchCharIds.length ? batchCharIds : characterId ? [characterId] : [];
          let firstCall = true;
          for (const sid of targetScenes) {
            for (const cid of targetChars) {
              const path = `/scenes/${encodeURIComponent(sid)}/cast/${encodeURIComponent(cid)}`;
              if (linkOperation === 'remove') {
                result = await (firstCall ? del(path) : apiDel(path));
              } else {
                result = await (firstCall ? post(path) : apiPost(path));
              }
              firstCall = false;
            }
          }
          focusId = targetScenes[0];
          const pairCount = targetScenes.length * targetChars.length;
          toast.success(
            linkOperation === 'remove'
              ? `Removed from cast (${pairCount})`
              : `Added to cast (${pairCount})`
          );
          break;
        }
        case 'manage_asset_link': {
          if (shotId) {
            const path = `/shots/${encodeURIComponent(shotId)}/assets/${encodeURIComponent(assetId)}`;
            result = linkOperation === 'detach' ? await del(path) : await post(path);
            focusId = shotId;
          } else {
            const currentScene = await get<Scene>(`/scenes/${encodeURIComponent(sceneId)}`);
            const path = `/scenes/${encodeURIComponent(sceneId)}/references/${encodeURIComponent(assetId)}`;
            const body = { expected_updated_at: currentScene.updated_at };
            result = linkOperation === 'detach' ? await del(path, body) : await post(path, body);
            focusId = sceneId;
          }
          toast.success(linkOperation === 'detach' ? 'Asset detached' : 'Asset attached');
          break;
        }
        case 'create_shot': {
          const dur = Math.max(1, Math.min(12, Math.round(Number(shotDuration) || 4)));
          const created = await post<Shot>(`/scenes/${encodeURIComponent(sceneId)}/shots`, {
            prompt: idea.trim(),
            duration: dur,
            ...(shotCamera.trim() ? { camera: shotCamera.trim() } : {}),
            ...(shotMovement.trim() ? { movement: shotMovement.trim() } : {})
          });
          result = created;
          focusId = created?.id ?? sceneId;
          toast.success('Shot added');
          break;
        }
        case 'delete_shot': {
          await del(`/shots/${encodeURIComponent(shotId)}`);
          result = { deleted: shotId, scene_id: sceneId };
          focusId = sceneId;
          toast.success('Shot deleted');
          break;
        }
        case 'reorder_shots': {
          const updated = await put<Shot[]>(`/scenes/${encodeURIComponent(sceneId)}/shots/order`, {
            ordered_ids: orderedShots.map(s => s.id)
          });
          result = updated;
          focusId = sceneId;
          toast.success('Shot order updated');
          break;
        }
        case 'reorder_scenes': {
          const updated = await put<Scene[]>('/scenes/order', {
            ordered_ids: orderedScenes.map(s => s.id)
          });
          result = updated;
          focusId = orderedScenes[0]?.id;
          toast.success('Scene order updated');
          break;
        }
        case 'update_asset': {
          const current = await get<Asset>(`/assets/${encodeURIComponent(assetId)}`);
          const payload: Record<string, unknown> = { expected_updated_at: current.updated_at };
          if (assetDraftName.trim()) payload.name = assetDraftName.trim();
          const curType = current.type === 'background' ? 'location' : current.type;
          if (assetDraftType && assetDraftType !== curType) payload.type = assetDraftType;
          if (assetDraftDescription.trim() !== (current.description ?? '')) {
            payload.description = assetDraftDescription.trim();
          }
          const updated = await patch<Asset>(`/assets/${encodeURIComponent(assetId)}`, payload);
          result = updated;
          focusId = updated?.id ?? assetId;
          toast.success('Asset saved');
          break;
        }
        case 'delete_asset': {
          await del(`/assets/${encodeURIComponent(assetId)}?force=1`);
          result = { deleted: assetId };
          toast.success(`${selectedAssetOption?.name ?? 'Asset'} deleted`);
          break;
        }
        case 'delete_episode': {
          const deleted = await del<{ deleted_scenes?: number }>(
            `/scripts/${encodeURIComponent(scriptId)}${deleteEpisodeScenes ? '' : '?keep_scenes=1'}`
          );
          result = deleted;
          toast.success(`Episode deleted${deleteEpisodeScenes ? ` (${deleted?.deleted_scenes ?? 0} scenes removed)` : ' (scenes kept)'}`);
          break;
        }
        case 'delete_output': {
          await del(`/outputs/${encodeURIComponent(outputId)}`);
          result = { deleted: outputId };
          toast.success('Video take deleted');
          break;
        }
        case 'generate_scenes': {
          const scene = await post<Partial<Scene>>(`/scenes/${sceneId}/generate`, {});
          result = scene;
          focusId = scene.id ?? sceneId;
          toast.success('Scene expanded');
          break;
        }
        case 'render_shot': {
          const started = await post<{ job_id: string }>('/render/from-shot', { scene_id: sceneId, shot_id: shotId });
          result = started;
          focusId = started.job_id;
          toast.success(`Render started — job ${started.job_id}`);
          break;
        }
        case 'refine_scene': {
          const refined = await post<{ scene: Scene; note?: string }>(`/scenes/${sceneId}/refine`, {
            instruction: idea.trim()
          });
          result = refined;
          focusId = sceneId;
          toast.success(refined.note || 'Scene refined');
          break;
        }
        case 'refine_shot': {
          const refined = await post<{ shot: Shot; note?: string }>(`/shots/${shotId}/refine`, {
            instruction: idea.trim()
          });
          result = refined;
          focusId = shotId;
          toast.success(refined.note || 'Shot refined');
          break;
        }
        case 'delete_scene': {
          const deleted = await del<{ shots_deleted?: number }>(`/scenes/${sceneId}`);
          result = deleted;
          toast.success(`Scene deleted — ${deleted.shots_deleted ?? 0} shots removed`);
          break;
        }
        case 'style_ingest':
          result = await post('/style/ingest', intent.asset_ids?.length ? { asset_ids: intent.asset_ids } : {});
          toast.success('Style updated');
          break;
        case 'plan_assets': {
          const plan = await post<AssetPlan>(`/scenes/${sceneId}/assets/plan`, {
            instruction: idea.trim(),
            max_assets: maxAssets
          });
          result = plan;
          plannedAssets = plan.assets ?? [];
          focusId = sceneId;
          toast.success(`${plan.assets?.length ?? 0} asset suggestions`);
          break;
        }
        case 'fit_script': {
          const fit = await post<ScriptFit>(`/scenes/${sceneId}/spoken-lines/fit`);
          result = fit;
          focusId = sceneId;
          if (full) {
            // Full auto saves the fitted lines itself; the card still shows what changed.
            await apiPut(`/scenes/${encodeURIComponent(sceneId)}/spoken-lines`, {
              lines: fit.after,
              expected_updated_at: fit.expected_updated_at
            });
            toast.success(`Script fitted: ${fit.after_fit.summary}`);
          }
          scriptFit = fit;
          break;
        }
        case 'retry_render': {
          const started = await post<{ job_id: string }>(`/outputs/${outputId}/retry`);
          result = started;
          focusId = started.job_id;
          toast.success(`Corrective re-render started — job ${started.job_id}`);
          break;
        }
        case 'set_scene_background': {
          const targetIds = intent.scene_ids?.length ? intent.scene_ids : sceneId ? [sceneId] : [];
          const updated = await post<{ asset_id: string; updated_scene_ids: string[] }>('/scenes/batch-background', {
            asset_id: intent.asset_id,
            scene_ids: targetIds,
            replace_existing: true
          });
          result = updated;
          focusId = updated.updated_scene_ids?.[0] ?? targetIds[0];
          const n = updated.updated_scene_ids?.length ?? targetIds.length;
          toast.success(`Background applied to ${n} ${n === 1 ? 'scene' : 'scenes'}`);
          break;
        }
      }
      await onran?.(result, ctx); // let the canvas refresh before zooming to the new node
      if (focusId) onfocus?.(focusId);
    } catch (e) {
      toast.error(errorMessage(e));
    } finally {
      busy = false;
    }
  }

  /** repair_clip_speech: first the shorter lines and the price (free), then, on the
   * owner's click, save them and make the scene's clip again. Full auto does both. */
  async function repairClipSpeech(ctx: RunContext) {
    busy = true;
    try {
      if (!speechRepair) {
        speechRepair = await post<SpeechRepair>(`/outputs/${encodeURIComponent(outputId)}/speech-repair`);
        if (!full) return;
      }
      const repair = speechRepair;
      if (repair.quote.blocked) {
        toast.error(repair.quote.blocked);
        return;
      }
      const started = await post<{ scene_id: string; job_ids?: string[] }>(
        `/outputs/${encodeURIComponent(outputId)}/speech-repair/apply`,
        // In Full auto this is the clip's one automatic retry; the server refuses a second.
        { after: repair.after, expected_updated_at: repair.expected_updated_at, quote: repair.quote, automatic: full }
      );
      repairStarted = true;
      toast.success(`Shorter lines saved. Making “${repair.scene_title}” again.`);
      await onran?.(started, { ...ctx, sceneId: repair.scene_id });
      if (started.job_ids?.[0]) onfocus?.(started.job_ids[0]);
    } catch (e) {
      toast.error(errorMessage(e));
    } finally {
      busy = false;
    }
  }

  // Card inputs are bg-muted/50 so the chat composer stays the primary input.
  const selectClass = 'w-full rounded-md border border-input bg-muted/50 px-2 py-1.5 text-sm';
  const labelClass = 'block text-xs text-muted-foreground mb-1';
</script>

<Item.Root variant="outline" class="mt-2 w-full items-start"><Item.Content class="min-w-0">
  {#if intent.action==='open_editor'}<Item.Title>Edit video</Item.Title>{:else if intent.action==='ai_edit'}<Item.Title>AI edit</Item.Title>{:else if intent.action==='update_character'}<Item.Title>Update character</Item.Title><Item.Description>Check the new wording, then save. Nothing changes until you do.</Item.Description>{:else}<Item.Title>Creation options</Item.Title><Item.Description>Adjust the options, then choose an action to start. Editing fields does not run generation.</Item.Description>{/if}
  <div class="mt-3 space-y-3">
    {#if intent.action === 'update_character'}
      {#if changedCharacter}
        <p class="text-sm font-medium">{changedCharacter.name}</p>
        {#each changeFields as field (field.key)}{#if characterDraft[field.key]!==undefined}
          <label class="grid gap-1 text-xs">New {field.label.toLowerCase()}<Textarea bind:value={characterDraft[field.key]} rows={3}/></label>
          {#if changedCharacter[field.key]}<p class="text-xs text-muted-foreground">Was: {changedCharacter[field.key]}</p>{/if}
        {/if}{/each}
        {#if !Object.keys(characterDraft).length}<label class="grid gap-1 text-xs">New appearance<Textarea
          bind:value={characterDraft.appearance}
          rows={3}
          placeholder={changedCharacter.appearance}/></label>{/if}
        <label class="flex items-start gap-2 text-xs"><input
          type="checkbox"
          class="mt-0.5"
          bind:checked={remakeReference}
          disabled={busy}/>Then make a new reference picture so scenes use the new look (uses image credits)</label>
        <p class="text-xs text-muted-foreground">Scenes already rendered keep the old look until you render them again.</p>
        <div class="pt-1"><Button
          size="sm"
          class="rounded-full px-4"
          disabled={busy||!ready}
          onclick={run}>{#if busy}<LoaderCircle
            class="size-4 mr-1 animate-spin"/>{:else}<Save class="size-4 mr-1"/>{/if}{busy?'Saving…':remakeReference?'Save & make new picture':'Save changes'}</Button></div>
      {:else}<p class="text-xs text-muted-foreground">Choose the character to change.</p>
        <select class={selectClass} bind:value={characterId}><option
          value="">Choose a character…</option>{#each options.characters as c(c.id)}<option value={c.id}>{c.name}</option>{/each}</select>{/if}
    {:else if intent.action === 'open_editor'}
      <p class="text-xs text-muted-foreground">{editorTarget.help}</p>
      <div class="pt-1"><Button
        size="sm"
        class="rounded-full px-4"
        href={editorTarget.panel?`${editHref}&panel=${editorTarget.panel}`:editHref}><SquarePen class="size-4 mr-1"/>{editorTarget.label}</Button></div>
    {:else if intent.action === 'ai_edit'}
      <AIEditPanel
        scriptId={intent.script_id ?? ''}
        revision={intent.composition_revision ?? ''}
        initialInstruction={intent.instruction || intent.idea || ''}
        initialAllowSpeechEdits={!!intent.allow_speech_edits}
        autoStart={auto}
        autoAccept={full}
        onstarted={onautostart}
        {onbusy}
        onran={res => void onran?.(res, { action: 'ai_edit', scriptId: intent.script_id ?? undefined })}
        onopen={rev => (window.location.href = `/?view=edit&revision=${encodeURIComponent(rev)}`)} />
    {:else}
      {#if intent.action === 'generate_script'}
        {#if !ideaOptions}
          <div>
            <label class={labelClass} for="idea-{intent.action}">Idea</label>
            <Textarea
              id="idea-{intent.action}"
              value={creationBrief.idea}
              oninput={e=>{idea=e.currentTarget.value;editBrief({...creationBrief,idea})}}
              rows={3}
              class="bg-muted/50"
              placeholder="Describe the video idea…" />
          </div>
        {:else}
          <div class="space-y-2">
            {#each ideaOptions.options as o, i (i)}
              <button
                type="button"
                class="w-full rounded-md border p-2.5 text-left text-sm transition-colors {selectedIdea === i
                  ? 'border-primary bg-primary/5'
                  : 'border-input hover:border-muted-foreground/40'}"
                onclick={() => {
                  selectedIdea = i;
                  idea = composeDevelopedIdea(idea, ideaOptions, selectedIdea);
                  editBrief({ ...creationBrief, idea });
                }}
              >
                <div class="flex items-center gap-1.5 flex-wrap">
                  <span class="font-bold">{o.title}</span>
                  {#if i === ideaOptions.recommended_index}
                    <Badge class="px-1.5 py-0 text-[10px]">Recommended</Badge>
                  {/if}
                </div>
                <p class="mt-0.5">{o.premise}</p>
                {#if o.hook}<p class="mt-0.5 text-muted-foreground">{o.hook}</p>{/if}
                {#if o.why_it_works}
                  <p class="mt-0.5 italic text-muted-foreground">{o.why_it_works}</p>
                {/if}
              </button>
            {/each}
            {#if ideaOptions.reasoning}
              <p class="text-xs text-muted-foreground">{ideaOptions.reasoning}</p>
            {/if}
          </div>
        {/if}
        {#if options.characters.length}
        <fieldset class="space-y-1"><legend
          class="text-xs">Cast</legend>{#each options.characters as character(character.id)}<label class="flex items-center gap-2 text-xs"><input
          type="checkbox"
          bind:group={castIds}
          value={character.id}
          onchange={()=>briefConfirmed=false}/>{character.name}</label>{/each}</fieldset>
        {/if}
        <CreativeBriefEditor
          bind:value={creationBrief}
          bind:confirmed={briefConfirmed}
          disabled={busy||developing}
          onchange={editBrief}
          onstyleapplied={onreference}/>
        {#if full}<FullAutoCost seconds={creationBrief.target_duration} aspect={creationBrief.aspect_ratio} />{/if}

      {/if}

      {#if intent.action==='generate_image'}<label class="grid gap-1 text-xs">Image type<select
        class={selectClass} bind:value={imageType}><option value="other">General image</option><option
        value="prop">Prop</option><option value="location">Location</option><option
        value="background">Background</option></select></label><label
        class="grid gap-1 text-xs">Image prompt<Textarea bind:value={idea} rows={3}/></label><label
        class="grid gap-1 text-xs">Format<select class={selectClass} bind:value={storyFormat}><option
        value="1:1">Square · 1:1</option><option value="9:16">Vertical · 9:16</option><option
        value="16:9">Landscape · 16:9</option></select></label><p
        class="text-xs text-muted-foreground">Uses the current project style. Generated images are ready to use. Provider calls may incur charges.</p>{/if}
      {#if intent.action==='generate_character_reference'}<div><label class={labelClass} for="reference-character">Character</label><select
        id="reference-character"
        class={selectClass}
        bind:value={characterId}><option
          value="">Choose a character…</option>{#each options.characters as c(c.id)}<option
          value={c.id}>{c.name}</option>{/each}</select><p
          class="mt-2 text-xs text-muted-foreground">Generates a full-body reference candidate. Review it before use. Provider calls may incur charges.</p></div>{/if}
      {#if intent.action === 'set_sound_mode'}
        <p class="text-sm text-muted-foreground">
          {#if intent.sound_mode === 'voice_first'}
            Voice first: each clip's lines are spoken first with your characters' voices, so you can listen and change them; the clip is then lip-synced to that exact track, which is its sound in the edit.
            {#if intent.video_switch}This also switches videos to {intent.video_switch.label} (it takes voice recordings; Google's models don't).{/if}
          {:else}
            Together: the video model makes each clip's picture and voices at once.
          {/if}
          Free; nothing is made yet.
        </p>
      {/if}
      {#if intent.action === 'make_voice_tracks'}
        <p class="text-xs text-muted-foreground">Speaks each clip's lines with the characters' voices and joins them into one track per clip (speech credits; unchanged lines are reused). Listen before making the clips.</p>
        {#if voiceTracks.length}<VoiceTrackPlayer tracks={voiceTracks} {sceneId} />{/if}
      {/if}
      {#if intent.action === 'approve_clips'}
        <p class="text-sm text-muted-foreground">Approves every finished clip, including flagged ones, so the final video can be rendered. Unfinished scenes are skipped and listed. Free.</p>
        {#if approvalResult}<p role="status" class="text-xs">{approvalResult}</p>{/if}
      {/if}
      {#if intent.action === 'replace_real_people'}
        <p class="text-sm text-muted-foreground">
          {intent.characters?.length ? intent.characters.map((c: { name: string }) => c.name).join(', ') : 'Everyone who could pass for a real person'}
          gets a new fictional name and a different look. Every scene and line is rewritten to the new names, and new pictures are drawn (picture credits).
        </p>
      {/if}
      {#if intent.action==='generate_character_references'}<div class="space-y-2"><p
        class="text-xs text-muted-foreground">Makes a reference picture for each of these characters, side by side:</p><ul
        class="list-disc pl-5 text-sm">{#each sheetCharacters as c (c.id)}<li>{c.name}</li>{/each}</ul><p
        class="text-xs text-muted-foreground">{intent.image_calls ?? sheetCharacters.length} picture {(intent.image_calls ?? sheetCharacters.length)===1?'call':'calls'} in all (one each, with the face close-up and full body in one picture). Uses image credits.</p>{#if sheetProblem || sheetError}<div
        role="alert" class="space-y-1.5 text-xs text-destructive"><p>{sheetProblem || `Could not verify image service: ${sheetError}`}</p><div class="flex flex-wrap items-center gap-2"><a href="/settings#providers" class="underline underline-offset-4 text-foreground">Open Provider Settings</a><Button size="sm" variant="outline" class="h-7 px-2 text-xs" disabled={sheetChecking} onclick={() => void loadSheetPlan((intent.character_ids ?? []).join(','))}>{sheetChecking ? 'Checking…' : 'Recheck'}</Button></div></div>{/if}</div>{/if}

      {#if intent.action === 'set_scene_background'}
        <div class="space-y-2 text-xs">
          <p><span class="font-medium">Background:</span> {intent.asset_name || intent.asset_id}</p>
          {#if intent.scenes?.length}
            <p class="text-muted-foreground">Scenes: {intent.scenes.map(s => s.title).join(', ')}</p>
          {:else}
            <div>
              <label class={labelClass} for="scene-bg-target">Scene</label>
              <select id="scene-bg-target" bind:value={sceneId} class={selectClass}>
                <option value="">choose…</option>
                {#each options.scenes as s (s.id)}<option value={s.id}>{formatSceneOptionLabel(s)}</option>{/each}
              </select>
            </div>
          {/if}
          <p class="text-muted-foreground">Updates the selected scene background cleanly. Free.</p>
        </div>
      {/if}
      {#if SCENE_SELECT_ACTIONS.includes(intent.action as (typeof SCENE_SELECT_ACTIONS)[number])}
        <div>
          <label class={labelClass} for="scene-{intent.action}">Scene</label>
          <select
            id="scene-{intent.action}"
            bind:value={sceneId}
            onchange={() => (needsShot(intent.action) || intent.action === 'reorder_shots') && loadShots()}
            class={selectClass}
          >
            <option value="">choose…</option>
            {#each options.scenes as s (s.id)}<option value={s.id}>{formatSceneOptionLabel(s)}</option>{/each}
          </select>
        </div>
      {/if}

      {#if needsShot(intent.action)}
        <div class="space-y-1">
          <label class={labelClass} for="shot-{intent.action}">Shot</label>
          <select id="shot-{intent.action}" bind:value={shotId} disabled={!shots.length || shotsLoading} class={selectClass}>
            <option value="">{shotsLoading ? 'Loading shots…' : 'choose…'}</option>
            {#each shots as sh (sh.id)}
              <option value={sh.id}>#{sh.shot_order + 1} {sh.prompt.slice(0, 50)}</option>
            {/each}
          </select>
          {#if shotsError}
            <p role="alert" class="text-xs text-destructive">
              Could not load shots: {shotsError}
              <button type="button" class="ml-1 underline underline-offset-4 text-foreground" onclick={loadShots}>Retry</button>
            </p>
          {:else if sceneId && !shotsLoading && !shots.length}
            <p class="text-xs text-muted-foreground">
              No shots in this scene yet.
              <a href={`/?view=story&scene_id=${encodeURIComponent(sceneId)}`} class="ml-1 underline underline-offset-4 text-foreground">Generate shots first</a>
            </p>
          {/if}
        </div>
      {/if}

      {#if intent.action==='storyboard'}
        <div class="space-y-2">
          {#if currentBoardUrl}
            <img class="max-h-40 rounded-md border border-border object-cover" src={currentBoardUrl} alt="Current scene frame" loading="lazy" />
          {/if}
          <div>
            <label class={labelClass} for="instr-storyboard">{hasExistingBoard && editCurrent ? 'What to tweak in the current scene image' : 'Visual note (optional)'}</label>
            <Textarea id="instr-storyboard" bind:value={idea} rows={2} class="bg-muted/50"
              placeholder={hasExistingBoard && editCurrent ? 'e.g. warmer sunset light, make the mug red, zoom slightly closer' : 'e.g. wide golden-hour framing'} />
          </div>
          {#if hasExistingBoard}
            <label class="flex items-start gap-2 text-xs">
              <input type="checkbox" class="mt-0.5" bind:checked={editCurrent} disabled={busy} />
              Edit current scene image (keeps framing, poses &amp; style; 1 picture call)
            </label>
          {/if}
          <p class="text-xs text-muted-foreground">Makes or tweaks just the scene opening photo (picture credits only) before paying for video.</p>
        </div>
      {/if}
      {#if intent.action==='audit_storyboard'}
        <label class="flex items-center gap-2 text-sm"><input type="checkbox" bind:checked={repairStoryboard} disabled={busy}/>Repair if needed</label>
        <p class="text-xs text-muted-foreground">Checks the image against the scene and its references. Repair can generate one replacement and check it. Provider charges may apply.</p>
      {/if}
      {#if intent.action==='render_scene'}<p
        class="text-xs text-muted-foreground">Uses the saved clip and sound plan below. Automatic mode groups consecutive shots to reduce paid calls. Matching clips are reused. Image and video generation may use account quota or provider credits.</p>{#if sceneId}<ProductionControls
          scene={sceneId}
          characters={options.characters.map(c => ({ id: c.id, name: c.name || c.title || c.id }))}
          bind:newVersion={newRenderVersion}
          onplan={(id,cost)=>{renderPlanId=id;renderQuote=cost}}
          disabled={busy}
          autofit={full}
          onOpenStoryboard={() => (window.location.href = `/?view=story&scene_id=${encodeURIComponent(sceneId)}&focus=storyboard`)}
          onOpenReferences={() => (window.location.href = `/?view=story&scene_id=${encodeURIComponent(sceneId)}&focus=references`)}
          onOpenShots={() => (window.location.href = `/?view=story&scene_id=${encodeURIComponent(sceneId)}&focus=shots`)}
          onstate={s=>{sceneSetupBlocking=s.blocking||s.loading;speechHold=s.speechHold}}
          onask={text=>onsuggest?.(text)}/>{/if}{/if}
      {#if intent.action === 'generate_shots'}
        <label class="inline-flex items-center gap-1.5 text-xs text-muted-foreground cursor-pointer select-none">
          <input type="checkbox" class="w-auto" bind:checked={autoAssets} />
          auto props
        </label>
      {/if}

      {#if intent.action === 'insert_scenes'}
        <div class="space-y-2.5">
          <div>
            <label class={labelClass} for="insert-after">Place</label>
            <select id="insert-after" bind:value={insertAfter} disabled={busy} class={selectClass}>
              <option value="">End of episode</option>
              <option value="start">Start of episode</option>
              {#each options.scenes as s (s.id)}
                <option value={s.id}>After {formatSceneOptionLabel(s)}</option>
              {/each}
            </select>
          </div>
          <div>
            <label class={labelClass} for="insert-count">How many scenes</label>
            <input
              id="insert-count"
              type="number"
              min="1"
              max="6"
              bind:value={insertCount}
              disabled={busy}
              class={selectClass}
            />
          </div>
          <div>
            <label class={labelClass} for="instr-insert-scenes">What happens</label>
            <Textarea
              id="instr-insert-scenes"
              bind:value={idea}
              rows={3}
              disabled={busy}
              class="bg-muted/50"
              placeholder="Describe the new scene(s) to add…"
            />
          </div>
          <p class="text-xs text-muted-foreground">Writes the new scene(s), spoken lines, and shots into your episode and shifts later scenes automatically. Free.</p>
        </div>
      {/if}

      {#if ['refine_scene', 'refine_shot'].includes(intent.action)}
        <div>
          <label class={labelClass} for="instr-{intent.action}">Instruction</label>
          <Textarea id="instr-{intent.action}" bind:value={idea} rows={2} class="bg-muted/50"
            placeholder="e.g. make the lighting warmer / 台词更简单" />
        </div>
      {/if}

      {#if intent.action === 'create_character'}
        <div class="space-y-2">
          <div>
            <label class={labelClass} for="new-char-name">Name</label>
            <input id="new-char-name" type="text" bind:value={newCharName} disabled={busy} class={selectClass} placeholder="Character name…" />
          </div>
          <div>
            <label class={labelClass} for="new-char-appearance">Appearance (optional)</label>
            <Textarea id="new-char-appearance" bind:value={newCharAppearance} rows={2} disabled={busy} class="bg-muted/50" placeholder="Permanent traits & core wardrobe…" />
          </div>
          <div>
            <label class={labelClass} for="new-char-desc">Description / role (optional)</label>
            <Textarea id="new-char-desc" bind:value={newCharDescription} rows={2} disabled={busy} class="bg-muted/50" placeholder="Who this character is in the story…" />
          </div>
          <div>
            <label class={labelClass} for="new-char-pers">Personality (optional)</label>
            <input id="new-char-pers" type="text" bind:value={newCharPersonality} disabled={busy} class={selectClass} placeholder="Temperament, speech style…" />
          </div>
          {#if options.scenes.length}
            <div>
              <label class={labelClass} for="new-char-scene">Also add to scene cast (optional)</label>
              <select id="new-char-scene" bind:value={sceneId} disabled={busy} class={selectClass}>
                <option value="">None</option>
                {#each options.scenes as s (s.id)}<option value={s.id}>{formatSceneOptionLabel(s)}</option>{/each}
              </select>
            </div>
          {/if}
          <label class="flex items-start gap-2 text-xs">
            <input type="checkbox" class="mt-0.5" bind:checked={makeNewCharRef} disabled={busy} />
            Also generate a character reference picture (uses image credits)
          </label>
        </div>
      {/if}

      {#if intent.action === 'delete_character'}
        <div class="space-y-2">
          <div>
            <label class={labelClass} for="del-char">Character</label>
            <select id="del-char" bind:value={characterId} disabled={busy} class={selectClass}>
              <option value="">choose…</option>
              {#each options.characters as c (c.id)}<option value={c.id}>{c.name || c.id}</option>{/each}
            </select>
          </div>
          <p class="text-xs text-destructive">Deletes {selectedCharacterOption?.name || 'this character'} and removes them from all scene casts and asset links.</p>
        </div>
      {/if}

      {#if intent.action === 'manage_scene_cast'}
        <div class="space-y-2">
          <div>
            <label class={labelClass} for="cast-op">Action</label>
            <select id="cast-op" bind:value={linkOperation} disabled={busy} class={selectClass}>
              <option value="add">Add to scene cast</option>
              <option value="remove">Remove from scene cast</option>
            </select>
          </div>
          {#if batchCharIds.length > 1}
            <p class="text-xs"><span class="font-medium">Characters:</span> {(intent.characters ?? []).map(c => c.name).join(', ')}</p>
          {:else}
            <div>
              <label class={labelClass} for="cast-char">Character</label>
              <select id="cast-char" bind:value={characterId} disabled={busy} class={selectClass}>
                <option value="">choose…</option>
                {#each options.characters as c (c.id)}<option value={c.id}>{c.name || c.id}</option>{/each}
              </select>
            </div>
          {/if}
          {#if batchSceneIds.length > 1}
            <p class="text-xs"><span class="font-medium">Scenes:</span> {(intent.scenes ?? []).map(s => s.title).join(', ')}</p>
          {:else}
            <div>
              <label class={labelClass} for="cast-scene">Scene</label>
              <select id="cast-scene" bind:value={sceneId} disabled={busy} class={selectClass}>
                <option value="">choose…</option>
                {#each options.scenes as s (s.id)}<option value={s.id}>{formatSceneOptionLabel(s)}</option>{/each}
              </select>
            </div>
          {/if}
          <p class="text-xs text-muted-foreground">Updates which character(s) appear in the scene(s). Free.</p>
        </div>
      {/if}

      {#if intent.action === 'manage_asset_link'}
        <div class="space-y-2">
          <div>
            <label class={labelClass} for="link-op">Action</label>
            <select id="link-op" bind:value={linkOperation} disabled={busy} class={selectClass}>
              <option value="attach">Attach asset</option>
              <option value="detach">Detach asset</option>
            </select>
          </div>
          <div>
            <label class={labelClass} for="link-asset">Asset</label>
            <select id="link-asset" bind:value={assetId} disabled={busy} class={selectClass}>
              <option value="">choose…</option>
              {#each options.assets ?? [] as a (a.id)}<option value={a.id}>{a.name} ({a.type})</option>{/each}
            </select>
          </div>
          <div>
            <label class={labelClass} for="link-scene">Scene</label>
            <select
              id="link-scene"
              bind:value={sceneId}
              onchange={() => loadShots()}
              disabled={busy}
              class={selectClass}
            >
              <option value="">choose…</option>
              {#each options.scenes as s (s.id)}<option value={s.id}>{formatSceneOptionLabel(s)}</option>{/each}
            </select>
          </div>
          <div>
            <label class={labelClass} for="link-shot">Shot (optional — leave empty to link to entire scene)</label>
            <select id="link-shot" bind:value={shotId} disabled={busy || !sceneId || shotsLoading} class={selectClass}>
              <option value="">{shotsLoading ? 'Loading shots…' : 'Entire scene'}</option>
              {#each shots as sh (sh.id)}
                <option value={sh.id}>#{sh.shot_order + 1} {sh.prompt.slice(0, 50)}</option>
              {/each}
            </select>
          </div>
          <p class="text-xs text-muted-foreground">Links props, locations, or reference images cleanly. Free.</p>
        </div>
      {/if}

      {#if intent.action === 'create_shot'}
        <div class="space-y-2">
          <div>
            <label class={labelClass} for="instr-create-shot">What happens in this shot</label>
            <Textarea id="instr-create-shot" bind:value={idea} rows={2} disabled={busy} class="bg-muted/50" placeholder="Visual action, framing, subject details…" />
          </div>
          <div class="grid grid-cols-3 gap-2">
            <div>
              <label class={labelClass} for="shot-dur">Seconds</label>
              <input id="shot-dur" type="number" min="1" max="12" bind:value={shotDuration} disabled={busy} class={selectClass} />
            </div>
            <div>
              <label class={labelClass} for="shot-cam">Camera (optional)</label>
              <input id="shot-cam" type="text" bind:value={shotCamera} disabled={busy} class={selectClass} placeholder="close-up" />
            </div>
            <div>
              <label class={labelClass} for="shot-mov">Motion (optional)</label>
              <input id="shot-mov" type="text" bind:value={shotMovement} disabled={busy} class={selectClass} placeholder="slow push-in" />
            </div>
          </div>
          <p class="text-xs text-muted-foreground">Appends one shot to the scene. Free.</p>
        </div>
      {/if}

      {#if intent.action === 'reorder_shots'}
        <div class="space-y-1.5">
          {#if orderedShots.length >= 2}
            <p class={labelClass}>Shot order</p>
            <ul class="space-y-1">
              {#each orderedShots as sh, idx (sh.id)}
                <li class="flex items-center justify-between gap-2 rounded-md border border-border bg-muted/40 px-2 py-1 text-xs">
                  <span class="truncate">{idx + 1}. {sh.prompt || sh.id}</span>
                  <span class="flex items-center gap-1 shrink-0">
                    <button type="button" class="rounded p-0.5 hover:bg-muted disabled:opacity-30" aria-label="Move shot up" disabled={busy || idx === 0} onclick={() => (orderedShots = moveItem(orderedShots, idx, -1))}><ArrowUp class="size-3.5" /></button>
                    <button type="button" class="rounded p-0.5 hover:bg-muted disabled:opacity-30" aria-label="Move shot down" disabled={busy || idx === orderedShots.length - 1} onclick={() => (orderedShots = moveItem(orderedShots, idx, 1))}><ArrowDown class="size-3.5" /></button>
                  </span>
                </li>
              {/each}
            </ul>
          {/if}
        </div>
      {/if}

      {#if intent.action === 'reorder_scenes'}
        <div class="space-y-1.5">
          {#if orderedScenes.length >= 2}
            <p class={labelClass}>Scene order</p>
            <ul class="space-y-1">
              {#each orderedScenes as sc, idx (sc.id)}
                <li class="flex items-center justify-between gap-2 rounded-md border border-border bg-muted/40 px-2 py-1 text-xs">
                  <span class="truncate">{idx + 1}. {sc.title}{sc.duration ? ` (${sc.duration}s)` : ''}</span>
                  <span class="flex items-center gap-1 shrink-0">
                    <button type="button" class="rounded p-0.5 hover:bg-muted disabled:opacity-30" aria-label="Move scene up" disabled={busy || idx === 0} onclick={() => (orderedScenes = moveItem(orderedScenes, idx, -1))}><ArrowUp class="size-3.5" /></button>
                    <button type="button" class="rounded p-0.5 hover:bg-muted disabled:opacity-30" aria-label="Move scene down" disabled={busy || idx === orderedScenes.length - 1} onclick={() => (orderedScenes = moveItem(orderedScenes, idx, 1))}><ArrowDown class="size-3.5" /></button>
                  </span>
                </li>
              {/each}
            </ul>
          {/if}
        </div>
      {/if}

      {#if intent.action === 'tweak_asset'}
        <div class="space-y-2">
          <div>
            <label class={labelClass} for="tweak-asset">Image</label>
            <select id="tweak-asset" bind:value={assetId} disabled={busy} class={selectClass}>
              <option value="">choose…</option>
              {#each imageAssets as a (a.id)}<option value={a.id}>{a.name} ({a.type})</option>{/each}
            </select>
          </div>
          {#if selectedAssetOption?.file_path || intent.asset_url}
            <img
              class="max-h-40 rounded-md border border-border object-cover"
              src={mediaUrl(selectedAssetOption?.file_path || intent.asset_url || '')}
              alt={selectedAssetOption?.name || 'Asset preview'}
              loading="lazy"
            />
          {/if}
          <div>
            <label class={labelClass} for="instr-tweak-asset">What to change</label>
            <Textarea id="instr-tweak-asset" bind:value={idea} rows={2} disabled={busy} class="bg-muted/50" placeholder="e.g. warmer lighting, add glowing runes…" />
          </div>
          <p class="text-xs text-muted-foreground">Tweaks this Library image in place (1 picture call) and keeps all links.</p>
        </div>
      {/if}

      {#if intent.action === 'update_asset'}
        <div class="space-y-2">
          <div>
            <label class={labelClass} for="upd-asset">Asset</label>
            <select
              id="upd-asset"
              bind:value={assetId}
              onchange={() => syncAssetDraft(assetId)}
              disabled={busy}
              class={selectClass}
            >
              <option value="">choose…</option>
              {#each options.assets ?? [] as a (a.id)}<option value={a.id}>{a.name} ({a.type})</option>{/each}
            </select>
          </div>
          <div>
            <label class={labelClass} for="upd-asset-name">Name</label>
            <input id="upd-asset-name" type="text" bind:value={assetDraftName} disabled={busy} class={selectClass} />
          </div>
          {#if !selectedAssetOption || ['character_reference', 'location', 'background', 'prop', 'other'].includes(selectedAssetOption.type)}
            <div>
              <label class={labelClass} for="upd-asset-type">Type</label>
              <select id="upd-asset-type" bind:value={assetDraftType} disabled={busy} class={selectClass}>
                <option value="prop">Prop</option>
                <option value="location">Location / Background</option>
                <option value="character_reference">Character reference</option>
                <option value="other">Other</option>
              </select>
            </div>
          {/if}
          <div>
            <label class={labelClass} for="upd-asset-desc">Description</label>
            <Textarea id="upd-asset-desc" bind:value={assetDraftDescription} rows={2} disabled={busy} class="bg-muted/50" />
          </div>
        </div>
      {/if}

      {#if intent.action === 'delete_asset'}
        <div class="space-y-2">
          <div>
            <label class={labelClass} for="del-asset">Asset</label>
            <select id="del-asset" bind:value={assetId} disabled={busy} class={selectClass}>
              <option value="">choose…</option>
              {#each options.assets ?? [] as a (a.id)}<option value={a.id}>{a.name} ({a.type})</option>{/each}
            </select>
          </div>
          {#if selectedAssetOption?.file_path || intent.asset_url}
            <img
              class="max-h-32 rounded-md border border-border object-cover"
              src={mediaUrl(selectedAssetOption?.file_path || intent.asset_url || '')}
              alt={selectedAssetOption?.name || 'Asset preview'}
              loading="lazy"
            />
          {/if}
          <p class="text-xs text-destructive">Deletes {selectedAssetOption?.name || 'this asset'} and detaches it from active scenes, shots, and characters; existing exported videos keep their files.</p>
        </div>
      {/if}

      {#if intent.action === 'delete_episode'}
        <div class="space-y-2">
          <div>
            <label class={labelClass} for="del-episode">Episode</label>
            <select id="del-episode" bind:value={scriptId} disabled={busy} class={selectClass}>
              <option value="">choose…</option>
              {#each options.episodes ?? [] as ep (ep.script_id)}
                <option value={ep.script_id}>Episode {ep.number}: {ep.title} ({ep.scene_count} scenes)</option>
              {/each}
            </select>
          </div>
          <label class="flex items-start gap-2 text-xs">
            <input type="checkbox" class="mt-0.5" bind:checked={deleteEpisodeScenes} disabled={busy} />
            Also delete this episode's {selectedEpisode?.scene_count ?? ''} scenes &amp; shots
          </label>
          <p class="text-xs text-destructive">Deletes {selectedEpisode ? `Episode ${selectedEpisode.number}: ${selectedEpisode.title}` : 'this episode'} permanently.</p>
        </div>
      {/if}

      {#if intent.action === 'delete_scene' || intent.action === 'delete_shot'}
        <div class="space-y-1 text-xs text-destructive">
          {#if intent.action === 'delete_scene' && selectedScene}
            <p class="font-medium">
              Will delete: {formatSceneOptionLabel(selectedScene)}{selectedScene.summary ? ` — ${selectedScene.summary.length > 100 ? selectedScene.summary.slice(0, 99) + '…' : selectedScene.summary}` : ''}
            </p>
          {/if}
          <p>{intent.action === 'delete_shot' ? 'Deletes only this shot; the scene and renders stay.' : 'Deletes the scene and its shots; renders are kept.'}</p>
        </div>
      {/if}

      {#if intent.action === 'style_ingest'}
        <p class="text-xs text-muted-foreground">
          Derives style_prompt/palette/lighting/audience/tone from your story (keeps name + pinned references).
        </p>
      {/if}

      {#if ['generate_assets', 'plan_assets'].includes(intent.action)}
        <div>
          <label class={labelClass} for="instr-{intent.action}">Instruction (optional)</label>
          <Textarea id="instr-{intent.action}" bind:value={idea} rows={2} class="bg-muted/50"
            placeholder="e.g. 需要一个红色杯子 / a red cup" />
        </div>
        <div>
          <label class={labelClass} for="max-{intent.action}">Max assets</label>
          <input id="max-{intent.action}" type="number" min="1" max="8"
            bind:value={maxAssets} class={selectClass} />
        </div>
      {/if}

      {#if intent.action === 'fit_script'}
        {#if scriptFit && !full}
          <ScriptFitReview fits={[scriptFit]} characters={options.characters} onapplied={async () => { scriptFit = null; await onran?.({ scene_id: sceneId }, { action: 'fit_script', sceneId: sceneId || undefined }); }} ondismiss={() => (scriptFit = null)} />
        {:else if scriptFit}
          <p class="text-xs text-muted-foreground">Fitted and saved: {scriptFit.after_fit.summary}</p>
        {:else}
          <p class="text-xs text-muted-foreground">Rewrites only what is said, so each shot can say its lines in time. Free: one turn of your local AI session. {full ? 'Saved by itself in Full auto.' : 'You see the script before and after, and choose.'}</p>
        {/if}
      {/if}

      {#if intent.action === 'repair_clip_speech'}
        <div class="space-y-2 text-sm">
          {#if intent.clip_label}<p class="text-xs"><span class="font-medium">{intent.clip_label}</span>{#if intent.issue}: {intent.issue}{/if}</p>{/if}
          {#if speechRepair}
            <ul class="grid gap-1.5">
              {#each repairChanges as c (c.id)}
                <li><p class="text-xs text-muted-foreground line-through">{c.before}</p><p>{c.after}</p></li>
              {/each}
            </ul>
            <p class="text-xs text-muted-foreground">{speechRepair.after_fit.summary}</p>
            <p class="text-xs font-medium">{repairQuote}</p>
            {#if repairStarted}<p class="text-xs text-muted-foreground">Saved. The new clip is being made; the speech check listens to it again.</p>{/if}
          {:else}
            <p class="text-xs text-muted-foreground">Rewrites only this clip's lines, shorter and simpler (free: one turn of your local AI session), then makes the scene's clip again (video credits). {full ? 'Full auto does this once by itself.' : 'You see the shorter lines and the price first.'}</p>
          {/if}
        </div>
      {/if}

      {#if intent.action === 'plan_assets' && plannedAssets}
        <div class="text-xs space-y-1">
          {#if plannedAssets.length === 0}
            <p class="text-muted-foreground">No missing assets — the scene is covered.</p>
          {:else}
            <ul class="list-disc pl-4 space-y-0.5">
              {#each plannedAssets as a (a.name)}
                <li>
                  <span class="font-medium">{a.name}</span>
                  <span class="text-muted-foreground">
                    ({a.asset_type}{a.shot_orders?.length
                      ? `, shots ${a.shot_orders.map((o) => o + 1).join(', ')}`
                      : ''})
                  </span>
                </li>
              {/each}
            </ul>
            <p class="text-muted-foreground">
              Generate them on the Scenes page or say '生成场景道具'.
            </p>
          {/if}
        </div>
      {/if}

      {#if ['retry_render', 'delete_output'].includes(intent.action) && !options.outputs.length}
        <p role="status"
          class="text-sm text-muted-foreground">There is no finished video yet, so there is nothing to pick here. Make the scene's video first: ask "make the video for" and the scene name.</p>
      {:else if ['retry_render', 'delete_output'].includes(intent.action)}
        <div class="space-y-1.5">
          <label class={labelClass} for="output-{intent.action}">Output</label>
          <select id="output-{intent.action}" bind:value={outputId} class={selectClass}>
            <option value="">choose…</option>
            {#each options.outputs as o (o.id)}<option value={o.id}>{videoOptionLabel(o)}</option>{/each}
          </select>
          {#if intent.action === 'delete_output'}
            <p class="text-xs text-destructive">Deletes this rendered take permanently.</p>
          {/if}
        </div>
      {/if}

      <div class="space-y-1.5 pt-1">
        <div class="flex flex-wrap items-center gap-1.5">
          {#if intent.action === 'generate_script' && !ideaOptions}
            <Button
              size="sm"
              class="rounded-full px-4"
              disabled={busy||developing||!ready}
              onclick={run}>{#if busy}<LoaderCircle class="size-4 mr-1 animate-spin"/>{:else}<Play
                class="size-4 mr-1"/>{/if}{busy?'Running…':'Create story & references'}</Button>
            <Button
              size="sm"
              variant="outline"
              class="rounded-full px-3"
              disabled={busy||developing||!creationBrief.idea.trim()}
              onclick={developIdeas}><Lightbulb class="size-4 mr-1"/>{developing?'Exploring…':'Explore ideas first'}</Button>
          {:else if intent.action === 'generate_script'}
            <Button size="sm" class="rounded-full px-4" disabled={busy||!ready} onclick={run}>
              {#if busy}
                <LoaderCircle class="size-4 mr-1 animate-spin" />
              {:else}
                <Play class="size-4 mr-1" />
              {/if}
              {busy ? 'Running…' : 'Create story & references'}
            </Button>
            <IconTip
              icon={ArrowLeft}
              label="Back"
              tip="Back to the idea"
              class="rounded-full text-muted-foreground"
              disabled={busy}
              onclick={() => (ideaOptions = null)} />
          {:else}
            <Button
              size="sm"
              variant={DESTRUCTIVE_ACTIONS.has(intent.action) ? 'destructive' : 'default'}
              class="rounded-full px-4"
              disabled={busy || !ready || (intent.action==='render_scene'&&sceneSetupBlocking)}
              onclick={run}
            >
              {#if busy}
                <LoaderCircle class="size-4 mr-1 animate-spin" />
              {:else if DESTRUCTIVE_ACTIONS.has(intent.action)}
                <Trash2 class="size-4 mr-1" />
              {:else}
                <Play class="size-4 mr-1" />
              {/if}
              {busy ? 'Running…' : intent.action==='insert_scenes' ? (Math.max(1, Math.min(6, Math.round(Number(insertCount) || 1))) === 1 ? 'Add scene' : `Add ${Math.max(1, Math.min(6, Math.round(Number(insertCount) || 1)))} scenes`) : intent.action==='manage_scene_cast' ? (linkOperation === 'remove' ? 'Remove from cast' : 'Add to cast') : intent.action==='manage_asset_link' ? (linkOperation === 'detach' ? 'Detach asset' : 'Attach asset') : intent.action==='storyboard' ? (isTweakMode ? 'Tweak scene image' : 'Generate scene image') : intent.action==='render_scene' ? 'Render scene' : intent.action==='repair_clip_speech'&&speechRepair ? `Save & re-render (${speechRepair.quote.seconds} s of video)` : intent.action==='set_sound_mode' ? (intent.sound_mode==='voice_first' ? (intent.video_switch ? `Use voice first with ${intent.video_switch.label}` : 'Use voice first') : 'Make picture and voices together') : (ACTION_LABELS[intent.action] ?? 'Run')}
            </Button>
          {/if}
        </div>
        {#if !busy && !developing && readyHint}
          <p class="text-xs text-muted-foreground">{readyHint}</p>
        {/if}
      </div>
    {/if}
  </div>
</Item.Content></Item.Root>
