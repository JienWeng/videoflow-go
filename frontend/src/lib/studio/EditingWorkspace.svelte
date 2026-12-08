<script lang="ts">
  import { errorMessage } from '../errors';
  import { fmtTimestamp } from '$lib/format';
  import { randomId } from '../ids';
  import FinishingPanel from './FinishingPanel.svelte';
  import VoiceoverPanel from './VoiceoverPanel.svelte';
  import AIEditPanel from './AIEditPanel.svelte';
  import ClipInspector from './ClipInspector.svelte';
  import ExportSheet from './ExportSheet.svelte';
  import { latestEdit, savedEditLabel } from '$lib/composition/ai-edit';
  import NleTimeline from './NleTimeline.svelte';
  import { Button } from '$lib/components/ui/button';
  import {
    Undo2,
    Redo2,
    Play,
    Pause,
    Scissors,
    Copy,
    Trash2,
    ZoomIn,
    ZoomOut,
    Download,
    Upload,
    Plus,
    Image as ImageIcon,
    Music,
    Type,
    Bot,
    SlidersHorizontal,
    ArrowLeftRight,
    Film,
    SkipBack,
    Sparkles
  } from '@lucide/svelte';
  import { moveClip } from '$lib/composition/proposals';
  import CompositionPreview from '$lib/composition/CompositionPreview.svelte';
  import { defaults, splitClip, duplicateClip, trimStart, trimEnd, contentEnd } from '$lib/composition/edits';
  import { protectDraft } from '$lib/protect-draft';
  import { onDestroy, onMount, tick } from 'svelte';
  import {
    get,
    post,
    upload,
    deleteComposition,
    exportCompositionCaptionsUrl,
    importCompositionCaptions,
    API_BASE,
    mediaUrl,
    thumbUrl,
    APIError
  } from '$lib/api';
  import { cancelOp, runBackgroundOp } from '$lib/ops';
  import { subscribeJobs } from '$lib/sse';
  import type { Asset, Project, Script } from '$lib/api-types';
  import type {
    Clip,
    CompositionManifest as Draft,
    CompositionRuntime,
    CompositionSource,
    CompositionSourceInfo,
    Cue,
    SavedComposition,
    VoiceLine,
    VoiceSound
  } from '$lib/composition/types';
  import { applyVoiceSound, captionTimingNote } from './speech';
  let draft = $state<Draft>({
    version: 1,
    width: 640,
    height: 360,
    fps: 24,
    duration: 2,
    caption_style: 'default',
    clips: [],
    audio: [],
    captions: []
  });
  let assets = $state<CompositionSource[]>([]);
  let sourcesLoaded = $state(false);
  let runtime = $state<CompositionRuntime | null>(null);
  let recheckingRuntime = $state(false);
  async function recheckRuntime() {
    recheckingRuntime = true;
    try {
      runtime = await get<CompositionRuntime>('/compositions/runtime');
    } catch (e) {
      error = errorMessage(e);
    } finally {
      recheckingRuntime = false;
    }
  }
  let {
    onassistant,
    oneditcontext
  }: {
    onassistant?: () => void;
    oneditcontext?: (ctx: { draft: Draft; selected: string; apply: (next: Draft) => void } | undefined) => void;
  } = $props();
  $effect(() => {
    oneditcontext?.({
      draft,
      selected: activeClip,
      apply: next => {
        draft = next;
        invalidate();
      }
    });
  });
  onDestroy(() => oneditcontext?.(undefined));

  let error = $state('');
  // Set when the export was refused because a clip in the edit is not approved.
  let needsApproval = $state(false);
  let log = $state('');
  let busy = $state(false);
  let revision = $state('');
  let rendered = $state('');
  let snapshots = $state<string[]>([]);
  const visualSources = $derived(assets.filter(a => a.media_kind === 'image' || a.media_kind === 'video'));
  const audioSources = $derived(assets.filter(a => a.media_kind === 'audio' || a.media_kind === 'video'));
  let draftKey = '';
  let draftReady = false;
  let baseline = $state('');
  let dirty = $state(false);
  protectDraft(
    () => (dirty && JSON.stringify(draft) !== baseline) || advancedDirty,
    'You have unsaved composition changes. Discard them and leave?'
  );
  let savedEdits = $state<SavedComposition[]>([]);
  // The AI editor panel: the story it edits, and the proposal open now, if any.
  let aiEditOpen = $state(false);
  let aiScriptId = $state('');
  const openProposal = $derived(
    savedEdits.find(e => e.revision === revision && (e.ai_edit?.status === 'proposed' || e.ai_edit?.status === 'accepted'))
      ? revision
      : ''
  );
  const openProposalNote = $derived(savedEdits.find(e => e.revision === openProposal)?.ai_edit);
  $effect(() => {
    if (openProposalNote?.status === 'proposed') aiEditOpen = true;
  });
  async function toggleAIEdit() {
    aiEditOpen = !aiEditOpen;
    if (aiEditOpen && !aiScriptId) {
      const wanted = new URL(window.location.href).searchParams.get('script_id');
      const fromEdit = savedEdits.find(e => e.revision === revision)?.ai_edit?.script_id;
      try {
        const scripts = (await get<Script[] | null>('/scripts')) ?? [];
        aiScriptId = scripts.find(s => s.id === (wanted ?? fromEdit))?.id ?? scripts[0]?.id ?? '';
      } catch (e) {
        error = errorMessage(e);
      }
      if (!aiScriptId) error = 'The AI editor works on a story’s finished film. Make a story first.';
    }
  }
  function openRevision(rev: string) {
    window.location.href = `/?view=edit&revision=${encodeURIComponent(rev)}`;
  }
  let indexError = $state('');
  async function refreshIndex() {
    try {
      savedEdits = await get<SavedComposition[]>('/compositions');
      indexError = '';
    } catch (e) {
      indexError = 'Could not load saved edits. ' + errorMessage(e);
    }
  }
  let opening = $state(true);
  $effect(() => {
    if (!notice || exportOpen) return;
    const timer = setTimeout(() => {
      notice = '';
    }, 8000);
    return () => clearTimeout(timer);
  });
  let playhead = $state(0);
  let activeClip = $state('');
  let undoStack = $state<string[]>([]);
  let redoStack = $state<string[]>([]);
  let historyCurrent = '';
  function resetHistory() {
    historyCurrent = JSON.stringify(draft);
    undoStack = [];
    redoStack = [];
  }
  function record() {
    const now = JSON.stringify(draft);
    if (historyCurrent && now !== historyCurrent) {
      undoStack = [...undoStack.slice(-79), historyCurrent];
      redoStack = [];
    }
    historyCurrent = now;
  }
  function travel(redo = false) {
    const from = redo ? redoStack : undoStack;
    if (!from.length) return;
    const current = JSON.stringify(draft),
      next = from[from.length - 1];
    if (redo) {
      redoStack = redoStack.slice(0, -1);
      undoStack = [...undoStack, current];
    } else {
      undoStack = undoStack.slice(0, -1);
      redoStack = [...redoStack, current];
    }
    draft = JSON.parse(next);
    historyCurrent = next;
    markUnsaved();
    notice = redo ? 'Edit redone.' : 'Edit undone.';
  }
  function markUnsaved() {
    dirty = true;
    if (draftReady && draftKey)
      try {
        sessionStorage.setItem(draftKey, JSON.stringify({ draft, playhead, activeClip }));
      } catch {}
    revision = '';
    rendered = '';
    snapshots = [];
    log = '';
    if (typeof window !== 'undefined') {
      const url = new URL(window.location.href);
      url.searchParams.delete('revision');
      window.history.replaceState({}, '', url);
    }
  }
  function editClip(index: number, operation: string) {
    try {
      const clip = draft.clips[index];
      if (operation === 'split') {
        draft.clips = [
          ...draft.clips.slice(0, index),
          ...splitClip(clip, playhead, uid('clip')),
          ...draft.clips.slice(index + 1)
        ];
      } else {
        const copy = duplicateClip(clip, uid('clip'));
        draft.clips = [...draft.clips.slice(0, index + 1), copy, ...draft.clips.slice(index + 1)];
        draft.duration = Math.max(draft.duration, copy.start + copy.duration);
      }
      invalidate();
      error = '';
    } catch (e) {
      error = errorMessage(e);
    }
  }
  function adjust(index: number, key: string, value: string) {
    const clip = draft.clips[index];
    clip.adjustments = { ...defaults(), ...clip.adjustments, [key]: key === 'fit' ? value : Number(value) };
    invalidate();
  }
  let advanced = $state('');
  let advancedDirty = $state(false);
  let notice = $state('');
  const uid = (prefix: string) => prefix + '-' + randomId();
  const assetName = (id: string) => assets.find(a => a.id === id)?.name ?? id;
  let historyQueued = false;
  function invalidate() {
    if (!historyQueued) {
      historyQueued = true;
      queueMicrotask(() => {
        historyQueued = false;
        record();
      });
    }
    markUnsaved();
    notice = '';
  }
  async function sourceInfo(id: string) {
    const result = await get<CompositionSourceInfo>('/compositions/sources/' + encodeURIComponent(id));
    assets = assets.map(a => (a.id === id ? { ...a, ...result.source, ...result } : a));
    return result;
  }
  const editScope = new AbortController();
  let exportOpId = $state('');
  let exportCancelling = $state(false);
  onDestroy(() => editScope.abort());

  onMount(() => {
    const refreshSources = async () => {
      try {
        assets = await get<CompositionSource[]>('/compositions/sources');
      } catch {}
      void refreshIndex();
    };
    const unsubscribe = subscribeJobs(refreshSources, refreshSources);
    void (async () => {
      void refreshIndex();
      try {
      let project: Project;
      [assets, runtime, project] = await Promise.all([
        get<CompositionSource[]>('/compositions/sources'),
        get<CompositionRuntime>('/compositions/runtime'),
        get<Project>('/projects/active')
      ]);
      sourcesLoaded = true;
      const params = new URL(window.location.href).searchParams;
      {
        const panel = params.get('panel');
        if (panel === 'audio' || panel === 'voice' || panel === 'text') {
          leftTab = panel === 'voice' ? 'audio' : panel;
          mobileTab = 'media';
        } else if (panel === 'export') exportOpen = true;
      }
      draftKey =
        'videoflow.edit.' +
        project.id +
        '.' +
        (params.get('scene_id') ?? params.get('script_id') ?? params.get('source') ?? 'default');
      const saved = params.get('revision');
      if (saved) {
        draft = await get<Draft>('/compositions/' + encodeURIComponent(saved));
        revision = draft.revision ?? '';
        notice = 'Saved edit loaded.';
        dirty = false;
      }
      resetHistory();
      const seed = params.get('source');
      const scene = params.get('scene_id');
      const story = params.get('script_id');
      if (!saved && story) {
        draft = await get<Draft>('/scripts/' + encodeURIComponent(story) + '/composition-draft');
        resetHistory();
        invalidate();
        notice = 'Story scenes assembled in order. Add a continuous soundtrack below.';
      } else if (!saved && seed) {
        const item = assets.find(a => a.id === seed);
        if (!item) throw Error('This source is unavailable in the active project.');
        await add(item.media_kind === 'audio' ? 'audio' : 'clips', seed);
      } else if (!saved && scene) {
        draft = await get<Draft>('/scenes/' + encodeURIComponent(scene) + '/composition-draft');
        resetHistory();
        invalidate();
        notice =
          'Matching clips loaded in shot order with generation padding trimmed. Clip audio is preserved. Add a continuous soundtrack below.';
      }
      if (!saved) {
        try {
          const recovered = JSON.parse(sessionStorage.getItem(draftKey) || 'null');
          if (recovered?.draft?.version === 1) {
            draft = recovered.draft;
            playhead = recovered.playhead ?? 0;
            activeClip = recovered.activeClip ?? '';
            dirty = true;
            notice = 'Unsaved edit restored.';
            resetHistory();
          }
        } catch {}
      } // Opening the editor with nothing chosen: continue the latest saved edit, otherwise
      // start from the story's finished scene videos so there is something to work with.
      if (!saved && !seed && !scene && !story && !draft.clips.length && !draft.audio.length) {
        await refreshIndex();
        try {
          // An AI edit proposal waiting for Accept is not the current edit.
          const latest = latestEdit(savedEdits);
          if (latest) {
            draft = await get<Draft>('/compositions/' + encodeURIComponent(latest.revision));
            revision = draft.revision ?? '';
            dirty = false;
            notice = 'Your latest saved edit is open.';
            resetHistory();
            const url = new URL(window.location.href);
            url.searchParams.set('revision', revision);
            window.history.replaceState({}, '', url);
          } else {
            const scripts = await get<Script[] | null>('/scripts');
            if (scripts?.length) {
              draft = await get<Draft>('/scripts/' + encodeURIComponent(scripts[0].id) + '/composition-draft');
              resetHistory();
              dirty = false;
              notice =
                'Your finished scene videos are on the timeline in story order. Add music or captions, then Export.';
            }
          }
        } catch {
          /* nothing finished yet: start empty */
        }
      }
      if (!saved && !draft.clips.length && !draft.audio.length && draft.width === 640 && draft.height === 360) {
        try {
          const app = await get<{ default_aspect_ratio?: string } | null>('/settings/app');
          const size = ({ '9:16': [1080, 1920], '16:9': [1920, 1080], '1:1': [1080, 1080] } as Record<string, number[]>)[
            app?.default_aspect_ratio ?? ''
          ];
          if (size) {
            draft = { ...draft, width: size[0], height: size[1] };
            resetHistory();
          }
        } catch {
          /* keep the built-in format */
        }
      }
      if (!activeClip) activeClip = draft.clips[0]?.id ?? '';
      draftReady = true;
      baseline = JSON.stringify(draft);
    } catch (e) {
      error = errorMessage(e);
    } finally {
      opening = false;
    }
    })();
    return () => unsubscribe();
  });
  async function add(track: 'clips' | 'audio', id: string, at?: number) {
    if (!id || busy) return;
    busy = true;
    error = '';
    try {
      const info = await sourceInfo(id);
      const start =
        at !== undefined
          ? Math.max(0, at)
          : track === 'clips'
            ? Math.max(0, ...draft.clips.map(c => c.start + c.duration))
            : 0;
      const duration = info.duration > 0 ? info.duration : 3;
      if (start + duration > 3600)
        throw Error('This source would exceed the 3600-second composition limit. Trim it in a separate edit first.');
      draft.duration = !draft.clips.length && !draft.audio.length ? duration : Math.max(draft.duration, start + duration);
      const isSpokenVoice =
        track === 'audio' &&
        (id.startsWith('voiceover_') ||
          id.startsWith('voicetrack_') ||
          info.source.type === 'voice' ||
          info.source.type === 'voice_track');
      const clip = {
        id: uid(track === 'audio' ? 'audio' : 'clip'),
        asset_id: id,
        start,
        trim: 0,
        duration,
        speed: 1,
        has_audio: info.has_audio,
        ...(track === 'audio'
          ? {
              role: isSpokenVoice ? ('voiceover' as const) : undefined,
              volume: isSpokenVoice ? 1 : 0.15,
              fade_in: Math.min(0.4, duration / 4),
              fade_out: Math.min(1, duration / 4)
            }
          : {})
      };
      draft[track] = [...draft[track], clip];
      activeClip = clip.id;
      invalidate();
    } catch (e) {
      error = errorMessage(e);
    } finally {
      busy = false;
    }
  }

  async function replaceClipMedia(index: number, newAssetId: string) {
    const clip = draft.clips[index];
    if (!clip || !newAssetId || clip.asset_id === newAssetId || busy) return;
    busy = true;
    error = '';
    try {
      const info = await sourceInfo(newAssetId);
      const nextDuration =
        info.source.media_kind === 'image'
          ? clip.duration
          : info.duration > 0
            ? Math.min(clip.duration, info.duration)
            : clip.duration;
      draft.clips[index] = {
        ...clip,
        asset_id: newAssetId,
        trim: 0,
        duration: nextDuration,
        has_audio: info.has_audio,
        muted: false
      };
      fitLength();
      invalidate();
      notice = `Replaced clip with “${info.source.name}”.`;
    } catch (e) {
      error = errorMessage(e);
    } finally {
      busy = false;
    }
  }

  function replaceClipById(clipId: string, newAssetId: string) {
    const idx = draft.clips.findIndex(c => c.id === clipId);
    if (idx >= 0) void replaceClipMedia(idx, newAssetId);
  }

  async function uploadAndReplaceClip(index: number, file: File) {
    const clip = draft.clips[index];
    if (!clip || !file || busy) return;
    busy = true;
    error = '';
    let newId = '';
    try {
      const form = new FormData();
      form.append('file', file);
      form.append('type', file.type.startsWith('video/') ? 'video' : 'other');
      form.append('name', file.name);
      const created = await upload<Asset>('/assets/upload', form);
      newId = created.id;
      assets = await get<CompositionSource[]>('/compositions/sources');
    } catch (e) {
      error = errorMessage(e);
      busy = false;
      return;
    }
    busy = false;
    await replaceClipMedia(index, newId);
  }

  let voiceoverPanel: VoiceoverPanel | undefined = $state();
  async function replaceClipVoice(clipId: string) {
    leftTab = 'audio';
    mobileTab = 'media';
    await tick();
    if (voiceoverPanel?.replaceSingleClip) {
      await voiceoverPanel.replaceSingleClip(clipId);
    }
  }

  async function uploadMusic(event: Event) {
    const input = event.currentTarget as HTMLInputElement;
    const file = input.files?.[0];
    if (!file || busy) return;
    busy = true;
    error = '';
    let id = '';
    try {
      const form = new FormData();
      form.append('file', file);
      form.append('type', 'audio_reference');
      form.append('name', file.name);
      const asset = await upload<Asset>('/assets/upload', form);
      id = asset.id;
      assets = await get<CompositionSource[]>('/compositions/sources');
    } catch (e) {
      error = errorMessage(e);
    } finally {
      busy = false;
      input.value = '';
    }
    if (id) await add('audio', id);
  }
  // Voice lines replace earlier voice lines; music and other sounds stay. A clip whose own
  // voices are replaced is muted (never just lowered: two voices at once); music can be
  // lowered under the voices.
  async function addVoices(items: VoiceLine[], sound: VoiceSound, replace = true) {
    try {
      assets = await get<CompositionSource[]>('/compositions/sources');
    } catch {}
    const targetIds = sound.replacedClipIds?.length ? new Set(sound.replacedClipIds) : null;
    const windows = targetIds
      ? draft.clips
          .filter(c => targetIds.has(c.id))
          .map(c => ({ start: Math.max(0, c.start - 0.1), end: c.start + c.duration + 0.1 }))
      : [];
    const dropExistingVoice = (a: Clip) => {
      const id = String(a.asset_id);
      if (!replace || (!id.startsWith('voiceover_') && !id.startsWith('voicetrack_'))) return false;
      if (!targetIds) return true;
      return windows.some(w => a.start >= w.start && a.start < w.end);
    };
    draft.audio = [
      ...draft.audio.filter(a => !dropExistingVoice(a)),
      ...items.map(i => ({
        id: uid('audio'),
        asset_id: i.asset_id,
        start: i.start,
        trim: 0,
        duration: i.duration,
        original_duration: i.original_duration ?? i.duration,
        speed: 1,
        has_audio: true,
        role: 'voiceover' as const,
        volume: 1,
        fade_in: Math.min(0.05, i.duration / 4),
        fade_out: Math.min(0.1, i.duration / 4)
      }))
    ];
    const next = applyVoiceSound(draft.clips, draft.audio, sound);
    draft.clips = next.clips;
    draft.audio = next.audio;
    fitLength();
    invalidate();
  }
  function remove(track: 'clips' | 'audio', index: number) {
    draft[track] = draft[track].filter((_, i) => i !== index);
    invalidate();
  }
  function move(index: number, direction: number) {
    const clips = [...draft.clips];
    [clips[index], clips[index + direction]] = [clips[index + direction], clips[index]];
    draft.clips = clips;
    invalidate();
  }
  function dimensions(value: string) {
    [draft.width, draft.height] = value.split('x').map(Number);
    invalidate();
  }
  function applyAdvanced() {
    try {
      const parsed = JSON.parse(advanced);
      if (!parsed || !Array.isArray(parsed.clips) || !Array.isArray(parsed.audio) || !Array.isArray(parsed.captions))
        throw Error('Include clips, audio and captions arrays.');
      draft = parsed;
      advancedDirty = false;
      error = '';
      invalidate();
    } catch (e) {
      error = 'Cannot apply advanced changes: ' + errorMessage(e);
    }
  }
  async function save() {
    busy = true;
    error = '';
    try {
      draft = await post<Draft>('/compositions', draft);
      revision = draft.revision ?? '';
      historyCurrent = JSON.stringify(draft);
      dirty = false;
      advancedDirty = false;
      if (draftKey) sessionStorage.removeItem(draftKey);
      void refreshIndex();
      rendered = '';
      notice = 'Edit saved. Preview or render when ready.';
      const url = new URL(window.location.href);
      url.searchParams.set('revision', revision);
      window.history.replaceState({}, '', url);
      return revision;
    } catch (e) {
      error = errorMessage(e);
      return undefined;
    } finally {
      busy = false;
    }
  }
  const plainError = (e: unknown) => String(e).replace(/^\w*Error:\s*(\d{3}:\s*)?/, '');
  async function run(operation: string, retry = true): Promise<void> {
    if (busy || exportOpId) return;
    busy = true;
    error = '';
    needsApproval = false;
    if (operation === 'render') {
      try {
        await runBackgroundOp<{ log?: string; asset_url?: string; snapshots?: string[] }>(
          `/compositions/${encodeURIComponent(revision)}/run`,
          { operation, revision },
          {
            label: 'Export video',
            signal: editScope.signal,
            onStarted: opId => {
              exportOpId = opId;
              exportCancelling = false;
            },
            onDone: op => {
              exportOpId = '';
              exportCancelling = false;
              busy = false;
              const r = op.result_json ?? {};
              if (r.log) log = r.log;
              if (r.asset_url) rendered = API_BASE + r.asset_url;
              if (r.snapshots) snapshots = r.snapshots.map(p => API_BASE + p);
              notice = 'Rendered video added to your project assets.';
              void refreshIndex();
            },
            onFail: op => {
              exportOpId = '';
              exportCancelling = false;
              busy = false;
              const r = op.result_json ?? {};
              if (r.log) log = r.log;
              const msg = op.error || '';
              if (retry && /source changed/.test(msg)) {
                void save().then(again => {
                  if (again) void run(operation, false);
                });
                return;
              }
              error = op.status === 'canceled' ? 'Export stopped.' : msg || 'Export failed.';
            }
          }
        );
      } catch (e) {
        exportOpId = '';
        exportCancelling = false;
        if (retry && /source changed/.test(String(e))) {
          busy = false;
          const again = await save();
          if (again) return await run(operation, false);
          return;
        }
        needsApproval = e instanceof APIError && e.code === 'clips_not_approved';
        error = plainError(e);
        busy = false;
      }
      return;
    }
    try {
      const result = await post<{ log: string; asset_url?: string; snapshots?: string[] }>(`/compositions/${revision}/run`, {
        operation,
        revision
      });
      log = result.log;
      if (result.asset_url) rendered = API_BASE + result.asset_url;
      if (result.snapshots) snapshots = result.snapshots.map(p => API_BASE + p);
      notice = 'Review complete.';
    } catch (e) {
      // Edits saved with an older renderer are refused; save the current edit again and retry once.
      if (retry && /source changed/.test(String(e))) {
        busy = false;
        const again = await save();
        if (again) return await run(operation, false);
        return;
      }
      needsApproval = e instanceof APIError && e.code === 'clips_not_approved';
      error = plainError(e);
    } finally {
      busy = false;
    }
  }

  async function cancelExport(): Promise<void> {
    if (!exportOpId || exportCancelling) return;
    exportCancelling = true;
    try {
      await cancelOp(exportOpId);
    } catch (e) {
      exportCancelling = false;
      error = plainError(e);
    }
  }

  async function removeRevision(rev: string): Promise<void> {
    if (!rev || busy) return;
    if (!window.confirm('Delete this saved edit permanently? Active exports must be stopped first.')) return;
    try {
      await deleteComposition(rev);
      if (revision === rev) {
        revision = '';
        rendered = '';
        snapshots = [];
        log = '';
        needsApproval = false;
        aiEditOpen = false;
        dirty = true;
        const url = new URL(window.location.href);
        url.searchParams.delete('revision');
        window.history.replaceState({}, '', url);
      }
      await refreshIndex();
      notice = 'Saved edit deleted.';
    } catch (e) {
      error = plainError(e);
    }
  }

  /** Approve every clip in this edit that passed its checks, then render again. */
  async function approvePassedAndRender(): Promise<void> {
    busy = true;
    try {
      const outputIds = [...new Set(draft.clips.map(c => c.asset_id).filter(id => id?.startsWith('output-')).map(id => id.slice(7)))];
      const r = await post<{ message: string; skipped: unknown[] }>('/clips/approve-all', { output_ids: outputIds });
      busy = false;
      needsApproval = false;
      if (r.skipped?.length) {
        error = r.message;
        return;
      }
      notice = r.message;
      await run('render');
    } catch (e) {
      error = plainError(e);
    } finally {
      busy = false;
    }
  }

  // ---- Editor shell state (layout, playback, selection) ----
  let playing = $state(false);
  let zoom = $state(60);
  let leftTab = $state('media');
  let rightTab = $state('inspect');
  let exportOpen = $state(false);
  let mobileTab = $state('media');
  type Track = 'clips' | 'audio' | 'captions';
  const selTrack = $derived<Track | ''>(
    draft.clips.some(c => c.id === activeClip)
      ? 'clips'
      : draft.audio.some(c => c.id === activeClip)
        ? 'audio'
        : draft.captions.some(c => c.id === activeClip)
          ? 'captions'
          : ''
  );
  const selIndex = $derived(selTrack ? draft[selTrack].findIndex((c: Clip | Cue) => c.id === activeClip) : -1);
  const firstClipName = $derived(
    (assets.find(a => a.id === draft.clips[0]?.asset_id)?.name ?? '').replace(/\.[a-z0-9]{2,4}$/i, '').trim()
  );
  const editTitle = $derived(
    revision
      ? (firstClipName || 'Saved edit') +
          ' · ' +
          (savedEdits.find(e => e.revision === revision)?.created_at
            ? new Date(savedEdits.find(e => e.revision === revision)!.created_at).toLocaleDateString([], {
                month: 'short',
                day: 'numeric'
              })
            : revision.slice(0, 8))
      : firstClipName
        ? 'Edit · ' + firstClipName
        : 'New edit'
  );
  const fmt = (t: number) => fmtTimestamp(t, 2);
  function fitLength() {
    draft.duration = Math.ceil(contentEnd(draft) * 1000) / 1000;
  }
  function select(id: string, track: Track) {
    activeClip = id;
    rightTab = 'inspect';
    mobileTab = 'inspect';
  }
  function onTimelineMove(track: Track, id: string, start: number) {
    try {
      if (track === 'captions') {
        const cue = draft.captions.find(c => c.id === id);
        if (!cue) return;
        const len = cue.end - cue.start;
        const at = Math.max(0, Math.round(start * draft.fps) / draft.fps);
        draft.captions = draft.captions.map(c => (c.id === id ? { ...c, start: at, end: at + len } : c));
      } else {
        const clip = draft[track].find((c: Clip) => c.id === id);
        if (clip) draft.duration = Math.max(draft.duration, start + clip.duration);
        draft = moveClip(draft, track, id, start, true);
      }
      fitLength();
      invalidate();
    } catch (e) {
      error = errorMessage(e);
    }
  }
  function onTimelineTrim(track: Track, id: string, edge: 'start' | 'end', value: number) {
    try {
      if (track === 'captions') {
        draft.captions = draft.captions.map(c =>
          c.id !== id
            ? c
            : edge === 'start'
              ? { ...c, start: Math.max(0, Math.min(c.end - 1 / draft.fps, value)) }
              : { ...c, end: Math.max(c.start + 1 / draft.fps, value) }
        );
      } else {
        const list = draft[track] as Clip[];
        const clip = list.find(c => c.id === id);
        if (!clip) return;
        const src = assets.find(a => a.id === clip.asset_id);
        const sourceLength = src?.duration ?? 0;
        const limit =
          src?.media_kind === 'image' ? 0 : sourceLength > 0 ? (sourceLength - clip.trim) / (clip.speed || 1) : 0;
        const next = edge === 'start' ? trimStart(clip, value, draft.fps) : trimEnd(clip, value, draft.fps, limit);
        draft[track] = list.map(c => (c.id === id ? next : c));
      }
      fitLength();
      invalidate();
    } catch (e) {
      error = errorMessage(e);
    }
  }
  async function onTimelineDrop(assetId: string, track: Track, start: number) {
    if (track === 'captions') return;
    await add(track, assetId, start);
    fitLength();
  }
  function deleteSelected() {
    if (!selTrack || selIndex < 0) return;
    if (selTrack === 'captions') {
      draft.captions = draft.captions.filter((_, j) => j !== selIndex);
      invalidate();
    } else remove(selTrack, selIndex);
    activeClip = '';
    fitLength();
  }
  function splitSelected() {
    if (selTrack === 'clips') editClip(selIndex, 'split');
    else if (selTrack === 'audio') {
      try {
        const clip = draft.audio[selIndex];
        draft.audio = [
          ...draft.audio.slice(0, selIndex),
          ...splitClip(clip, playhead, uid('audio')),
          ...draft.audio.slice(selIndex + 1)
        ];
        invalidate();
      } catch (e) {
        error = errorMessage(e);
      }
    }
  }
  function duplicateSelected() {
    if (selTrack === 'clips') editClip(selIndex, 'duplicate');
    fitLength();
  }
  function addCaptionAt() {
    const start = Math.min(playhead, Math.max(0, draft.duration - 0.5));
    const cue = {
      id: uid('cue'),
      utterance_id: '',
      start,
      end: Math.min(start + 2, Math.max(draft.duration, start + 2)),
      text: 'New caption'
    };
    draft.captions = [...draft.captions, cue];
    activeClip = cue.id;
    rightTab = 'inspect';
    fitLength();
    invalidate();
  }
  let scriptNote = $state('');
  // Captions from each scene's script, placed at shot timing and shifted to where the clip sits.
  async function captionsFromScript() {
    if (busy) return;
    if (draft.captions.length && !confirm('Replace the current captions with lines from your scripts? You can undo.'))
      return;
    busy = true;
    error = '';
    scriptNote = '';
    try {
      const r = await post<{ captions?: Cue[]; skipped?: { reason: string }[]; timing?: Record<string, number> }>(
        '/compositions/captions/from-script',
        { clips: draft.clips, audio: draft.audio }
      );
      const skipped = r.skipped ?? [];
      if (!r.captions?.length) {
        scriptNote =
          skipped[0]?.reason ??
          'No rendered scene clips with script lines in this edit. Add scene videos from Media first.';
        return;
      }
      draft.captions = r.captions;
      fitLength();
      invalidate();
      scriptNote =
        `Added ${r.captions.length} caption${r.captions.length === 1 ? '' : 's'} from your script. ` +
        captionTimingNote(r.timing) +
        ' Drag them on the Captions track to fine-tune.' +
        (skipped.length
          ? ` ${skipped.length} clip${skipped.length === 1 ? ' was' : 's were'} skipped: ${skipped[0].reason}`
          : '');
    } catch (e) {
      error = errorMessage(e);
    } finally {
      busy = false;
    }
  }

  async function exportSubtitles(format: 'srt' | 'vtt', language?: string) {
    if (busy || (!draft.captions.length && !language)) return;
    if (advancedDirty) {
      error = 'Apply or revert Advanced JSON edits before exporting subtitles.';
      return;
    }
    const rev = dirty || !revision ? await save() : revision;
    if (!rev) return;
    const a = document.createElement('a');
    a.href = exportCompositionCaptionsUrl(rev, format, language || undefined);
    a.download = language ? `captions-${language}.${format}` : `captions.${format}`;
    document.body.appendChild(a);
    a.click();
    a.remove();
  }

  async function importSubtitles(e: Event) {
    const input = e.currentTarget as HTMLInputElement;
    const file = input.files?.[0];
    input.value = '';
    if (!file || busy) return;
    if (draft.captions.length > 0 && !window.confirm('Replace the current captions with the imported subtitle file?')) {
      return;
    }
    busy = true;
    error = '';
    try {
      const text = await file.text();
      const res = await importCompositionCaptions({ text });
      draft.captions = res.cues ?? [];
      fitLength();
      invalidate();
      notice = `Imported ${draft.captions.length} caption${draft.captions.length === 1 ? '' : 's'} from ${file.name}.`;
    } catch (err) {
      error = errorMessage(err);
    } finally {
      busy = false;
    }
  }
  function dragAsset(e: DragEvent, asset: CompositionSource) {
    e.dataTransfer?.setData('application/x-videoflow-asset', asset.id);
    e.dataTransfer?.setData('application/x-videoflow-kind-' + asset.media_kind, '1');
    if (e.dataTransfer) e.dataTransfer.effectAllowed = 'copy';
  }
  function keys(e: KeyboardEvent) {
    const t = e.target;
    if (t instanceof Element && t.closest('input,textarea,select,[contenteditable="true"],[role="slider"]')) return;
    const mod = e.metaKey || e.ctrlKey;
    if (e.key === ' ') {
      e.preventDefault();
      playing = !playing;
    } else if (mod && e.key.toLowerCase() === 'z') {
      e.preventDefault();
      travel(e.shiftKey);
    } else if (mod && e.key.toLowerCase() === 's') {
      e.preventDefault();
      void save();
    } else if (!mod && (e.key === 's' || e.key === 'S')) {
      splitSelected();
    } else if (e.key === 'Delete' || e.key === 'Backspace') {
      if (activeClip) {
        e.preventDefault();
        deleteSelected();
      }
    } else if (e.key === 'Home') {
      playhead = 0;
    } else if (e.key === 'Escape' && activeClip && !exportOpen) {
      activeClip = '';
    }
  }
</script><svelte:head><title>Edit video · VideoFlow</title></svelte:head>
<svelte:window onkeydown={keys} />
<div class="editor flex min-h-full flex-col bg-background text-sm text-foreground lg:h-full lg:min-h-0">
 <!-- Top bar: what you're editing, history and export. -->
 <div class="flex flex-wrap items-center gap-2 border-b border-border px-3 py-2">
  <details class="relative">
   <summary
     class="inline-flex min-h-9 cursor-pointer list-none items-center gap-2 rounded-md px-2 font-medium hover:bg-accent [&::-webkit-details-marker]:hidden"
     title="Open another saved edit">{editTitle}<span
       class="text-xs font-normal text-muted-foreground">{savedEdits.length?`· ${savedEdits.length} saved ▾`:''}</span></summary>
   <div class="absolute left-0 top-full z-30 mt-1 w-72 rounded-lg border border-border bg-popover p-2 shadow-lg">
    {#if indexError}<p role="alert" class="p-2 text-destructive">{indexError}</p><Button size="sm" variant="ghost" onclick={refreshIndex}>Try again</Button>
    {:else if savedEdits.length}<ul class="max-h-72 overflow-y-auto">{#each savedEdits as edit (edit.revision)}<li class="flex items-start gap-1 rounded-md hover:bg-accent"><a
      class="min-w-0 flex-1 px-2 py-2"
      data-sveltekit-reload
      href={`/?view=edit&revision=${encodeURIComponent(edit.revision)}`}>{new Date(edit.created_at).toLocaleString([], {dateStyle:'medium',timeStyle:'short'})}{edit.revision===revision?' · open now':''}<span
        class="block text-xs text-muted-foreground">{fmt(edit.duration)} long{#if edit.ai_edit} · {savedEditLabel(edit)}{/if}</span></a><button
      type="button"
      class="mt-2 mr-1 grid size-7 shrink-0 place-items-center rounded text-muted-foreground hover:bg-background hover:text-destructive"
      aria-label={`Delete saved edit ${edit.revision.slice(0, 8)}`}
      title="Delete saved edit"
      onclick={() => void removeRevision(edit.revision)}><Trash2 class="size-3.5" /></button></li>{/each}</ul>
    {:else}<p class="p-2 text-muted-foreground">No saved edits yet. Press Ctrl/⌘ S or Export → Save edit to keep this one.</p>{/if}
   </div>
  </details>
  <span class="text-xs text-muted-foreground"
    role="status">{opening?'Opening your edit…':busy?'Working…':advancedDirty?'Unapplied Advanced JSON edits':dirty?'Unsaved changes':revision?'All changes saved':''}</span>
  <div class="ml-auto flex items-center gap-1">
   <Button
     variant="ghost"
     size="sm"
     disabled={busy||advancedDirty||(!dirty&&!!revision)}
     title={advancedDirty ? 'Apply or revert Advanced JSON edits in Properties → Video settings before saving' : 'Save edit (Ctrl/⌘ S)'}
     onclick={save}>{!dirty&&revision?'Saved':'Save'}</Button>
   <Button
     variant="ghost"
     size="icon"
     aria-label="Undo"
     title="Undo (Ctrl/⌘ Z)"
     disabled={!undoStack.length}
     onclick={()=>travel()}><Undo2 class="size-4"/></Button>
   <Button
     variant="ghost"
     size="icon"
     aria-label="Redo"
     title="Redo (Shift Ctrl/⌘ Z)"
     disabled={!redoStack.length}
     onclick={()=>travel(true)}><Redo2 class="size-4"/></Button>
   {#if runtime && !runtime.ready}<span
     class="hidden rounded-md border border-amber-500/50 px-2 py-1 text-xs text-amber-700 dark:text-amber-300 sm:inline"
     title={runtime.message}>Exporter needs setup</span>{/if}
   <Button
     variant={aiEditOpen?'secondary':'ghost'}
     size="sm"
     title="Let a separate local AI session propose a better look and sound"
     aria-expanded={aiEditOpen}
     onclick={toggleAIEdit}><Sparkles class="size-4"/>AI edit</Button>
   <Button size="sm" onclick={()=>exportOpen=true}><Download class="size-4"/>Export</Button>
  </div>
 </div>
 {#if aiEditOpen&&(aiScriptId||openProposal)}<section
   aria-label="AI edit"
   class="border-b border-border bg-muted/30 px-4 py-3"><div class="mb-2 flex items-center justify-between gap-2"><h2
     class="text-sm font-medium">{openProposalNote?.status === 'accepted' ? 'Accepted AI edit' : openProposal ? 'AI edit proposal' : 'AI edit'}</h2><button
     class="text-xs text-muted-foreground underline"
     onclick={()=>aiEditOpen=false}>Close</button></div>{#key openProposal||aiScriptId}<AIEditPanel
     scriptId={aiScriptId||savedEdits.find(e=>e.revision===openProposal)?.ai_edit?.script_id||''}
     revision={dirty?'':revision}
     {dirty}
     proposal={openProposal}
     onsavefirst={save}
     onexport={rev => {
       window.location.href = `/?view=edit&revision=${encodeURIComponent(rev)}&panel=export`;
     }}
     onopen={openRevision}/>{/key}</section>{/if}
 {#if advancedDirty}
   <div role="status" class="flex flex-wrap items-center gap-3 border-b border-amber-500/40 bg-amber-500/10 px-4 py-2 text-xs text-amber-800 dark:text-amber-200">
     <span class="flex-1">You edited the Advanced JSON under Video settings. Click <b>Apply</b> there to keep those changes before saving.</span>
     <button
       type="button"
       class="font-medium underline"
       onclick={() => {
         activeClip = '';
         rightTab = 'inspect';
         mobileTab = 'inspect';
       }}>Open Video settings</button>
   </div>
 {/if}
 {#if notice&&!exportOpen&&!error}<div
   role="status"
   class="flex items-start gap-3 border-b border-border bg-muted/40 px-4 py-2 text-xs"><p class="flex-1">{notice}</p><button
   class="text-muted-foreground underline"
   onclick={()=>notice=''}>Dismiss</button></div>{/if}
 {#if error}<div
   role="alert"
   class="flex items-start gap-3 border-b border-destructive/40 bg-destructive/10 px-4 py-2 text-destructive"><p
     class="flex-1">{error}</p>{#if needsApproval}<button class="font-medium underline" disabled={busy} onclick={approvePassedAndRender}>Approve all passed clips</button>{/if}<button class="underline" onclick={()=>{error='';needsApproval=false;}}>Dismiss</button></div>{/if}

 <div class="grid min-h-0 flex-1 grid-cols-1 lg:grid-cols-[280px_minmax(0,1fr)_320px] max-lg:contents">
  <!-- Left: media you can add. Drag onto the timeline or press +. -->
  <aside class="flex min-h-0 flex-col bg-card lg:border-r lg:border-border max-lg:order-4 {mobileTab==='media'?'':'max-lg:hidden'}" aria-label="Media">
   <div role="tablist" aria-label="Media type" class="flex border-b border-border">
    {#each [{id:'media',label:'Media',icon:ImageIcon},{id:'audio',label:'Audio',icon:Music},{id:'text',label:'Text',icon:Type}] as tab}
     {@const Icon = tab.icon}
     <button
      role="tab"
      aria-selected={leftTab===tab.id}
      class="flex min-h-11 flex-1 items-center justify-center gap-1.5 border-b-2 text-xs font-medium {leftTab===tab.id?'border-primary text-foreground':'border-transparent text-muted-foreground hover:text-foreground'}"
      onclick={()=>leftTab=tab.id}><Icon class="size-3.5"/>{tab.label}</button>{/each}
   </div>
   <div class="min-h-0 flex-1 space-y-4 overflow-y-auto p-3">
    {#if leftTab==='media'}
     <p class="text-xs text-muted-foreground">Drag onto the Video track, drop on a clip to replace it, or press + to add at the end.</p>
     {#if !sourcesLoaded}<p class="text-muted-foreground">Loading media…</p>{:else if !visualSources.length}<p
       class="rounded-md border border-dashed border-border p-4 text-center text-muted-foreground">No images or clips yet. Render a scene in Story first.</p>{/if}
     <div class="grid grid-cols-2 gap-2" role="list" aria-label="Images and clips">
      {#each visualSources as asset (asset.id)}
       <div
         role="listitem"
         aria-label={asset.name}
         class="group relative overflow-hidden rounded-md border border-border bg-muted/40"
         draggable="true"
         ondragstart={e=>dragAsset(e,asset)}
         title={asset.name}>
        <img
          src={thumbUrl(asset.thumbnail_url || asset.url, 320) ?? mediaUrl(asset.url) ?? ''}
          alt=""
          loading="lazy"
          class="aspect-video w-full object-cover"
          draggable="false"/>
        {#if asset.media_kind==='video'}<span
          class="pointer-events-none absolute left-1 top-1 inline-flex items-center gap-0.5 rounded bg-black/70 px-1 py-0.5 text-[10px] text-white"><Film
            class="size-2.5"/>Video</span>{/if}
        <p class="truncate px-2 py-1 text-xs">{asset.name}</p>
        <div class="absolute right-1 top-1 flex gap-1">
          {#if selTrack==='clips' && selIndex>=0 && draft.clips[selIndex]?.asset_id !== asset.id}
            <button
              disabled={busy}
              class="inline-flex size-7 disabled:opacity-40 items-center justify-center rounded-md bg-background/90 shadow opacity-90 hover:opacity-100"
              aria-label={`Replace selected clip with ${asset.name}`}
              title="Replace selected clip"
              onclick={() => void replaceClipMedia(selIndex, asset.id)}><ArrowLeftRight class="size-3.5"/></button>
          {/if}
          <button
            disabled={busy}
            class="inline-flex size-7 disabled:opacity-40 items-center justify-center rounded-md bg-background/90 shadow opacity-90 hover:opacity-100"
            aria-label={`Add ${asset.name} to the end of the video`}
            onclick={async()=>{await add('clips',asset.id);fitLength()}}><Plus class="size-4"/></button>
        </div>
       </div>
      {/each}
     </div>
    {:else if leftTab==='audio'}
     <VoiceoverPanel
       bind:this={voiceoverPanel}
       clips={draft.clips}
       selectedClipId={selTrack === 'clips' ? activeClip : ''}
       disabled={busy}
       hasVoice={draft.audio.some(a=>String(a.asset_id).startsWith('voiceover_')||String(a.asset_id).startsWith('voicetrack_')||a.role==='dialogue'||a.role==='voiceover')}
       {playhead}
       onbusy={value=>busy=value}
       onvoices={addVoices}/>
     <label
       class="flex min-h-11 cursor-pointer items-center justify-center gap-2 rounded-md border border-dashed border-border px-3 hover:bg-accent"><Upload
       class="size-4"/>Upload music or sound<input
       class="sr-only"
       type="file"
       accept="audio/*"
       onchange={uploadMusic}/></label>
     <p class="text-xs text-muted-foreground">Use one soundtrack across the whole video. It starts quiet under dialogue; change the volume in Properties.</p>
     {#if !audioSources.length}<p class="text-muted-foreground">No audio yet.</p>{/if}
     <ul class="space-y-1">{#each audioSources as asset (asset.id)}<li
       class="flex items-center gap-2 rounded-md border border-border px-2 py-1.5"
       draggable="true"
       ondragstart={e=>dragAsset(e,{...asset,media_kind:asset.media_kind==='video'?'audio':asset.media_kind})}><Music
         class="size-4 shrink-0 text-muted-foreground"/><span
         class="min-w-0 flex-1 truncate">{asset.name}{#if asset.media_kind==='video'}<span
         class="text-xs text-muted-foreground"> · sound from video</span>{/if}</span><button
       disabled={busy}
       class="inline-flex size-7 items-center justify-center rounded-md hover:bg-accent disabled:opacity-40"
       aria-label={`Add ${asset.name} as audio`}
       onclick={async()=>{await add('audio',asset.id,0);fitLength()}}><Plus class="size-4"/></button></li>{/each}</ul>
    {:else}
     <div class="space-y-2 rounded-md border border-border p-3">
      <p class="font-medium">Captions</p>
      <Button class="w-full" disabled={busy||!draft.clips.length} onclick={captionsFromScript}><Type class="size-4"/>Captions from script</Button>
      <p class="text-xs text-muted-foreground">Free. Uses what each scene's script says, timed to when it is heard in clips made with their own sound (estimated from the shots otherwise).</p>
      {#if scriptNote}<p role="status" class="text-xs">{scriptNote}</p>{/if}
      <Button class="w-full" variant="outline" onclick={addCaptionAt}><Plus class="size-4"/>Add caption at playhead</Button>
      <div class="grid grid-cols-3 gap-1.5 pt-1">
       <Button size="sm" variant="outline" disabled={busy||!draft.captions.length} onclick={() => void exportSubtitles('srt')}>
        <Download class="size-3.5"/>SRT
       </Button>
       <Button size="sm" variant="outline" disabled={busy||!draft.captions.length} onclick={() => void exportSubtitles('vtt')}>
        <Download class="size-3.5"/>VTT
       </Button>
       <label class="inline-flex h-8 cursor-pointer items-center justify-center gap-1 rounded-md border border-input bg-background px-2 text-xs font-medium hover:bg-accent {busy ? 'pointer-events-none opacity-50' : ''}">
        <Upload class="size-3.5"/>Import
        <input
          type="file"
          accept=".srt,.vtt,text/vtt,application/x-subrip,text/plain"
          class="sr-only"
          disabled={busy}
          onchange={importSubtitles}
        />
       </label>
      </div>
     </div>
     <label class="grid gap-1 text-xs font-medium">Caption size<select
       class="w-full min-w-0 min-h-9 rounded-md border border-border bg-background px-2 py-1.5 text-sm font-normal text-foreground tabular-nums"
       bind:value={draft.caption_style}
       onchange={invalidate}><option value="default">Standard</option><option
         value="compact">Small</option><option value="large">Large</option></select></label>
     {#if draft.captions.length}<ul class="space-y-1">{#each draft.captions as cue (cue.id)}<li><button
       class="w-full rounded-md border px-2 py-1.5 text-left {activeClip===cue.id?'border-primary bg-accent':'border-border hover:bg-accent'}"
       onclick={()=>{select(cue.id,'captions');playhead=cue.start}}><span
         class="block text-xs tabular-nums text-muted-foreground">{fmt(cue.start)} – {fmt(cue.end)}</span><span
         class="line-clamp-2">{cue.text||'Empty caption'}</span>{#if cue.scripted}<span
         class="block text-xs text-amber-700 dark:text-amber-400">Heard, not as scripted</span>{/if}</button></li>{/each}</ul>{/if}
     <FinishingPanel
       {draft}
       {assets}
       disabled={busy}
       onbusy={value=>busy=value}
       onchange={next=>{draft=next;invalidate()}} />
    {/if}
   </div>
  </aside>

  <!-- Center: preview and transport. -->
  <section class="max-lg:order-1 flex min-h-0 flex-col bg-muted/20" aria-label="Preview">
   <div class="min-h-[220px] flex-1 p-3 max-lg:h-[42vh] max-lg:flex-none"><CompositionPreview
     {draft}
     {assets}
     bind:time={playhead}
     bind:playing
     controls={false}
     fill/></div>
   <div class="flex items-center justify-center gap-2 border-t border-border px-3 py-1.5">
    <Button variant="ghost" size="icon" aria-label="Go to start" title="Go to start (Home)" onclick={()=>{playhead=0}}><SkipBack class="size-4"/></Button>
    <Button
      size="icon"
      aria-label={playing?'Pause':'Play'}
      title="Play / pause (Space)"
      onclick={()=>playing=!playing}>{#if playing}<Pause class="size-4"/>{:else}<Play class="size-4"/>{/if}</Button>
    <span class="min-w-32 text-center text-xs tabular-nums text-muted-foreground"><span
      class="text-foreground">{fmt(playhead)}</span> / {fmt(draft.duration)}</span>
   </div>
  </section>

  <!-- Right: properties of the selected item, or open the shared assistant. -->
  <aside class="flex min-h-0 flex-col bg-card lg:border-l lg:border-border max-lg:order-4 {mobileTab==='media'?'max-lg:hidden':''}" aria-label="Properties and assistant">
   <div role="tablist" aria-label="Side panel" class="flex border-b border-border">
    <button
     role="tab"
     aria-selected={rightTab==='inspect'}
     class="flex min-h-11 flex-1 items-center justify-center gap-1.5 border-b-2 text-xs font-medium {rightTab==='inspect'?'border-primary text-foreground':'border-transparent text-muted-foreground hover:text-foreground'}"
     onclick={()=>{rightTab='inspect';mobileTab='inspect'}}><SlidersHorizontal class="size-3.5"/>Properties</button>
    <button
     type="button"
     class="flex min-h-11 flex-1 items-center justify-center gap-1.5 border-b-2 border-transparent text-xs font-medium text-muted-foreground hover:text-foreground"
     onclick={() => onassistant?.()}><Bot class="size-3.5"/>Assistant</button>
   </div>
   <ClipInspector
     bind:draft
     {selTrack}
     {selIndex}
     bind:advanced
     bind:advancedDirty
     {visualSources}
     {busy}
     {assetName}
     {fitLength}
     {invalidate}
     {adjust}
     {splitSelected}
     {duplicateSelected}
     {move}
     {deleteSelected}
     onReplaceMedia={(i, id) => void replaceClipMedia(i, id)}
     onUploadReplace={(i, file) => void uploadAndReplaceClip(i, file)}
     onReplaceClipVoice={id => void replaceClipVoice(id)}
     onDeselect={() => (activeClip = '')}
     {dimensions}
     {applyAdvanced}
   />
  </aside>
 </div>

 <!-- Mobile: choose which side panel shows under the preview. -->
 <nav
   class="max-lg:order-3 flex border-t border-border lg:hidden"
   aria-label="Editor panels">{#each [{id:'media',label:'Media'},{id:'inspect',label:'Properties'},{id:'assistant',label:'Assistant'}] as tab}<button
   class="min-h-11 flex-1 text-xs {mobileTab===tab.id?'bg-accent font-semibold':''}"
   aria-pressed={mobileTab===tab.id}
   onclick={()=>{if(tab.id==='assistant'){onassistant?.();return}mobileTab=tab.id;if(tab.id!=='media')rightTab=tab.id}}>{tab.label}</button>{/each}</nav>

 <!-- Bottom: timeline toolbar and tracks. -->
 <div class="max-lg:order-2 flex flex-col border-t border-border bg-card">
  <div class="flex flex-wrap items-center gap-1 border-b border-border px-2 py-1">
   <Button
     variant="ghost"
     size="sm"
     title="Split at playhead (S)"
     disabled={selTrack!=='clips'&&selTrack!=='audio'}
     onclick={splitSelected}><Scissors class="size-4"/>Split</Button>
   <Button variant="ghost" size="sm" title="Duplicate" disabled={selTrack!=='clips'} onclick={duplicateSelected}><Copy class="size-4"/>Duplicate</Button>
   <Button variant="ghost" size="sm" title="Delete (Del)" disabled={!selTrack} onclick={deleteSelected}><Trash2 class="size-4"/>Delete</Button>
   <span class="mx-2 hidden text-xs text-muted-foreground sm:inline">{selTrack?'Drag to move · drag edges to trim':'Click a clip to select it'}</span>
   <div class="ml-auto flex items-center gap-1"><Button
     variant="ghost"
     size="icon"
     aria-label="Zoom out timeline"
     onclick={()=>zoom=Math.max(10,zoom/1.5)}><ZoomOut class="size-4"/></Button><input
     type="range"
     min="10"
     max="200"
     step="1"
     bind:value={zoom}
     aria-label="Timeline zoom"
     class="w-24"/><Button
     variant="ghost"
     size="icon"
     aria-label="Zoom in timeline"
     onclick={()=>zoom=Math.min(200,zoom*1.5)}><ZoomIn class="size-4"/></Button></div>
  </div>
  <div class="h-[200px]"><NleTimeline
    {draft}
    {assets}
    selected={activeClip}
    bind:time={playhead}
    bind:zoom
    onselect={select}
    ondeselect={() => (activeClip = '')}
    onmove={onTimelineMove}
    ontrim={onTimelineTrim}
    ondrop={onTimelineDrop}
    onreplace={replaceClipById}/></div>
 </div>
</div>

<ExportSheet
  bind:open={exportOpen}
  {draft}
  {busy}
  exporting={!!exportOpId}
  {dirty}
  {advancedDirty}
  {revision}
  {runtime}
  {notice}
  {error}
  {needsApproval}
  {recheckingRuntime}
  {rendered}
  {snapshots}
  {log}
  {fmt}
  onsave={save}
  onrun={run}
  oncancelExport={cancelExport}
  onapprove={approvePassedAndRender}
  onrecheckRuntime={recheckRuntime}
  onexportSubtitles={exportSubtitles}
/>
