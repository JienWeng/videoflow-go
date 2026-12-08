<script lang="ts">
  import { errorMessage } from '../errors';
  import { usd } from '$lib/format';
  import { editSceneHref } from '$lib/editor/links';
  import { untrack } from 'svelte';
  import { get, isImage, post, put, thumbUrl, upload } from '$lib/api';
  import { runBackgroundOp } from '$lib/ops';
  import { Button } from '$lib/components/ui/button';
  import type { Asset, ProductionPlan, ProductionSettings, ScriptFit } from '$lib/api-types';
  import ScriptFitReview from '$lib/scenes/ScriptFitReview.svelte';
  let {
    scene,
    storyboardKey = '',
    newVersion = $bindable(false),
    disabled = false,
    characters = undefined,
    onstate,
    onplan,
    onask,
    onOpenStoryboard,
    onOpenReferences,
    onOpenShots,
    autofit = false
  }: {
    scene: string;
    storyboardKey?: string;
    newVersion?: boolean;
    disabled?: boolean;
    characters?: { id: string; name: string }[];
    /** speechHold: Full auto must not start this render by itself yet (speech won't fit). */
    onstate?: (s: { blocking: boolean; loading: boolean; speechHold: boolean }) => void;
    onplan?: (id: string, cost: { calls: number; seconds: number; storyboards: number }) => void;
    onask?: (text: string) => void;
    onOpenStoryboard?: () => void;
    onOpenReferences?: () => void;
    onOpenShots?: () => void;
    /** Full auto: fit the script by itself, once, when the speech won't fit. */
    autofit?: boolean;
  } = $props();
  const cost = $derived.by(() => {
    const extra = newVersion ? (plan?.units ?? []).filter(u => u.status === 'succeeded') : [];
    const calls = (plan?.calls ?? 0) + extra.length;
    return {
      calls,
      seconds: (plan?.new_seconds ?? 0) + extra.reduce((n, u) => n + u.duration, 0),
      reused: (plan?.reused ?? 0) - extra.length,
      storyboards: 0
    };
  });
  let plan = $state<ProductionPlan | null>(null),
    settings = $state<ProductionSettings | null>(null),
    loading = $state(false),
    saving = $state(false),
    checkingProvider = $state(false),
    dirty = $state(false),
    error = $state(''),
    checkNotice = $state(''),
    recheckedStillBlocked = $state(false),
    quoteEstimate = $state<{ total: number; known: boolean } | null>(null);
  let seq = 0;
  let checkSeq = 0;
  const providerBlocked = $derived(
    !!plan?.provider && (plan.blocked_reason === 'no_credit' || plan.blocked_reason === 'rejected')
  );
  function report() {
    onstate?.({
      blocking:
        loading ||
        saving ||
        checkingProvider ||
        dirty ||
        !plan ||
        !!plan.blocked ||
        !plan.references_ready ||
        (cost.calls > 0 && !!plan.storyboard_required),
      loading: loading || saving || checkingProvider,
      speechHold: loading || saving || checkingProvider || fitting || !plan || (autofit && speechWontFit)
    });
  }
  async function load() {
    const token = ++seq;
    loading = true;
    error = '';
    checkNotice = '';
    recheckedStillBlocked = false;
    report();
    try {
      const result = await get<ProductionPlan | null>(`/scenes/${encodeURIComponent(scene)}/production`);
      if (token !== seq) return;
      if (!result?.id || !Array.isArray(result.units) || !result.settings)
        throw Error('The render plan is incomplete. Recheck before generating.');
      plan = result;
      settings = structuredClone(result.settings);
      dirty = false;
      quoteEstimate = null;
      void get<{ total: number; known: boolean }>(`/costs/estimate?scene_ids=${encodeURIComponent(scene)}`)
        .then(q => {
          if (token === seq && q) quoteEstimate = q;
        })
        .catch(() => {});
    } catch (e) {
      if (token === seq) {
        error = errorMessage(e);
        plan = null;
      }
    } finally {
      if (token === seq) {
        loading = false;
        report();
      }
    }
  }
  $effect(() => {
    scene;
    storyboardKey;
    untrack(() => {
      checkSeq++;
      checkingProvider = false;
      checkNotice = '';
      recheckedStillBlocked = false;
      newVersion = false;
      void load();
    });
  });
  $effect(() => {
    const id = !dirty && plan ? plan.id : '';
    const quote = { calls: cost.calls, seconds: cost.seconds, storyboards: cost.storyboards };
    untrack(() => onplan?.(id, quote));
  });
  // Speech preflight: before any video is paid for, whether each clip can say its lines.
  // A clip that can't is a warning here (rendering still goes ahead on the click); Full
  // auto fits the script itself first.
  const speechWontFit = $derived(plan?.settings.audio_mode === 'native' && plan?.speech?.verdict === 'too_long');
  let scriptFit = $state<ScriptFit | null>(null);
  let fitting = $state(false);
  // Full auto fits the script itself, once: saved when it then fits; otherwise the
  // proposal is shown and the render waits for a click.
  let autofitDone = $state(false);
  $effect(() => {
    if (!autofit || autofitDone || !plan || !speechWontFit || fitting) return;
    autofitDone = true;
    untrack(() => void autoFit());
  });
  async function autoFit() {
    fitting = true;
    report();
    try {
      const fit = await post<ScriptFit>(`/scenes/${encodeURIComponent(scene)}/spoken-lines/fit`);
      if (fit.after_fit.verdict === 'too_long') scriptFit = fit;
      else {
        await put(`/scenes/${encodeURIComponent(scene)}/spoken-lines`, { lines: fit.after, expected_updated_at: fit.expected_updated_at });
        await load();
      }
    } catch (e) {
      error = errorMessage(e);
    } finally {
      fitting = false;
      report();
    }
  }
  async function fitScript() {
    if (fitting) return;
    fitting = true;
    error = '';
    try {
      scriptFit = await post<ScriptFit>(`/scenes/${encodeURIComponent(scene)}/spoken-lines/fit`);
    } catch (e) {
      error = errorMessage(e);
    } finally {
      fitting = false;
    }
  }

  // The clip a shot is in, for a line whose shot was chosen in the spoken script.
  function clipOfShot(shot: string) {
    const unit = plan?.units.find(u => u.shot_ids.includes(shot));
    return unit ? `Clip ${unit.index + 1} · ${unit.start}–${unit.start + unit.length}s` : 'No clip';
  }
  function changed() {
    dirty = true;
    error = '';
    checkNotice = '';
    recheckedStillBlocked = false;
    if (settings && settings.audio_mode !== 'native') settings.music_prompt = '';
    report();
  }
  let libraryImages = $state<Asset[]>([]);
  let loadingAssets = $state(false);
  let uploadingEnd = $state(false);
  let endUploadErr = $state('');
  let endFileInput = $state<HTMLInputElement | null>(null);
  async function loadEndAssets() {
    if (loadingAssets || libraryImages.length > 0) return;
    loadingAssets = true;
    try {
      const all = await get<Asset[]>('/assets');
      libraryImages = (all ?? []).filter(
        a =>
          !['output_video', 'voice_track', 'voice_sample'].includes(a.type) &&
          isImage(a.file_path) &&
          a.metadata_json?.consistency_review !== 'rejected'
      );
    } catch {
      /* kept empty; user can still upload */
    } finally {
      loadingAssets = false;
    }
  }
  $effect(() => {
    if (settings?.end_transition === 'asset') {
      untrack(() => void loadEndAssets());
    }
  });
  async function uploadEndFrame(file: File | undefined) {
    if (!file || !settings || !plan) return;
    if (!/\.(png|jpe?g|webp)$/i.test(file.name) && !['image/png', 'image/jpeg', 'image/webp'].includes(file.type)) {
      endUploadErr = 'Choose a PNG, JPEG or WebP image.';
      return;
    }
    if (file.size > 25 * 1024 * 1024) {
      endUploadErr = 'Image must be 25 MB or smaller.';
      return;
    }
    uploadingEnd = true;
    endUploadErr = '';
    try {
      const form = new FormData();
      form.append('file', file);
      form.append('type', 'other');
      form.append('name', file.name.replace(/\.[^.]+$/, '') || 'Ending frame');
      const created = await upload<Asset>('/assets/upload', form);
      libraryImages = [created, ...libraryImages.filter(a => a.id !== created.id)];
      settings.end_transition = 'asset';
      settings.end_frame_asset_id = created.id;
      changed();
    } catch (e) {
      endUploadErr = errorMessage(e);
    } finally {
      uploadingEnd = false;
    }
  }
  async function save() {
    if (disabled || loading || saving || !plan) return;
    const token = seq;
    saving = true;
    error = '';
    checkNotice = '';
    recheckedStillBlocked = false;
    report();
    try {
      const result = await put<ProductionPlan>(`/scenes/${encodeURIComponent(scene)}/production`, {
        updated_at: plan.updated_at,
        settings: JSON.parse(JSON.stringify(settings))
      });
      if (token !== seq) return;
      plan = result;
      settings = structuredClone(result.settings);
      dirty = false;
      previewClips = [];
      quoteEstimate = null;
      void get<{ total: number; known: boolean }>(`/costs/estimate?scene_ids=${encodeURIComponent(scene)}`)
        .then(q => {
          if (token === seq && q) quoteEstimate = q;
        })
        .catch(() => {});
    } catch (e) {
      if (token === seq) error = errorMessage(e);
    } finally {
      if (token === seq) {
        saving = false;
        report();
      }
    }
  }
  type PromptPreviewClip = { unit_index: number; duration: number; prompt: string; writer: string };
  let previewClips = $state<PromptPreviewClip[]>([]);
  let previewLoading = $state(false);
  let previewErr = $state('');
  let videoAssets = $state<Asset[]>([]);
  let loadingVideos = $state(false);
  let selectedVideoAsset = $state('');
  let bindingVideo = $state(false);
  let bindVideoNotice = $state('');
  let uploadingVoice = $state(false);
  let voiceFileInput = $state<HTMLInputElement | null>(null);
  async function loadVideoAssets() {
    if (loadingVideos || videoAssets.length > 0) return;
    loadingVideos = true;
    try {
      const all = await get<Asset[]>('/assets');
      videoAssets = (all ?? []).filter(a => /\.(mp4|mov|webm)$/i.test(a.file_path));
    } catch {
      /* optional library list */
    } finally {
      loadingVideos = false;
    }
  }
  async function previewPrompt() {
    if (previewLoading || dirty) return;
    previewLoading = true;
    previewErr = '';
    try {
      const res = await get<{ clips?: PromptPreviewClip[] }>(`/scenes/${encodeURIComponent(scene)}/prompt-preview`);
      previewClips = res?.clips ?? [];
    } catch (e) {
      previewErr = errorMessage(e);
    } finally {
      previewLoading = false;
    }
  }
  async function bindVideoTake() {
    if (!selectedVideoAsset || bindingVideo) return;
    bindingVideo = true;
    bindVideoNotice = '';
    error = '';
    try {
      await post(`/scenes/${encodeURIComponent(scene)}/bind-video-asset`, { asset_id: selectedVideoAsset, unit_index: 0 });
      bindVideoNotice = 'Uploaded video bound as selected scene take.';
      await load();
    } catch (e) {
      error = errorMessage(e);
    } finally {
      bindingVideo = false;
    }
  }
  async function uploadVoiceTrackFile(file: File | undefined) {
    if (!file || uploadingVoice) return;
    uploadingVoice = true;
    error = '';
    try {
      const form = new FormData();
      form.append('file', file);
      form.append('unit_index', '0');
      await upload(`/scenes/${encodeURIComponent(scene)}/voice-track/upload`, form);
      bindVideoNotice = 'Studio voice track uploaded for this scene.';
      await load();
    } catch (e) {
      error = errorMessage(e);
    } finally {
      uploadingVoice = false;
    }
  }
  async function checkProviderAgain() {
    if (disabled || loading || saving || checkingProvider || !plan?.provider) return;
    const provider = plan.provider;
    const startScene = scene;
    const startSeq = seq;
    const ctoken = ++checkSeq;
    checkingProvider = true;
    error = '';
    checkNotice = '';
    recheckedStillBlocked = false;
    report();
    try {
      const res = await post<{ ok: boolean; error?: string; message?: string }>(
        `/settings/providers/${encodeURIComponent(provider)}/test`
      );
      if (scene !== startScene || seq !== startSeq || ctoken !== checkSeq) return;
      await load();
      if (scene !== startScene || ctoken !== checkSeq) return;
      if (res?.ok && res.message && !plan?.blocked) {
        checkNotice = res.message;
      } else if (!res?.ok && plan?.blocked) {
        recheckedStillBlocked = true;
      } else if (!res?.ok && res?.error && !plan?.blocked) {
        error = res.error;
      }
    } catch (e) {
      if (scene === startScene && seq === startSeq && ctoken === checkSeq) error = errorMessage(e);
    } finally {
      if (scene === startScene && ctoken === checkSeq) {
        checkingProvider = false;
        report();
      }
    }
  }
  async function recheck() {
    if (providerBlocked) {
      await checkProviderAgain();
      return;
    }
    await load();
  }
  let recovering = $state('');
  async function switchToTogether() {
    if (recovering) return;
    recovering = 'sound_mode';
    error = '';
    try {
      await put('/sound-mode', { sound_mode: 'together' });
      await load();
    } catch (e) {
      error = errorMessage(e);
    } finally {
      recovering = '';
    }
  }
  async function makeVoiceTracks() {
    if (recovering) return;
    recovering = 'voice_tracks';
    error = '';
    try {
      await runBackgroundOp(`/scenes/${encodeURIComponent(scene)}/voice-tracks`, {}, {
        label: 'Voice tracks',
        onDone: async () => {
          await load();
        },
        onFail: op => {
          error = op.error ?? 'Could not make voice tracks.';
        }
      });
    } catch (e) {
      error = errorMessage(e);
    } finally {
      recovering = '';
    }
  }
  function clearEndFrame() {
    if (!settings) return;
    settings.end_transition = undefined;
    settings.end_frame_asset_id = undefined;
    changed();
  }
</script>
<section aria-label="Video production plan" class="space-y-3 rounded-lg border border-border p-3 text-sm">
 <div class="flex items-center justify-between gap-3"><h3 class="font-medium">Video & sound</h3><Button
   type="button"
   size="sm"
   variant="ghost"
   disabled={disabled||loading||saving||checkingProvider}
   onclick={recheck}>Recheck plan</Button></div>
 {#if loading || checkingProvider}<p role="status" class="text-muted-foreground">{checkingProvider ? 'Checking video service and render plan…' : 'Checking clip limits and reusable videos…'}</p>{/if}
 {#if plan&&settings}
 <fieldset disabled={disabled||loading||saving||checkingProvider} class="space-y-3">
 <label class="block">Sound<select
   aria-label="Video sound"
   class="mt-1 min-h-11 w-full rounded-md border border-input bg-background p-2"
   value={settings.audio_mode}
   onchange={e=>{settings!.audio_mode=e.currentTarget.value;changed()}}>
 {#if plan.audio_supported}<option
   value="native">Sound made with the clip · voices, ambience & effects</option>{/if}<option value="silent">No sound</option></select></label>
 <p class="text-xs text-muted-foreground">{settings.audio_mode === 'native'
     ? 'The video model makes the sound together with the picture. Exact voices, wording and cut timing are not guaranteed.'
     : 'The clip has no voices, ambience or music. You can still add voices later in Edit video → Audio → Voice from script.'}</p>{#if plan.voice_sample_notice}<p
       role="note"
       class="text-xs text-amber-600 dark:text-amber-400">{plan.voice_sample_notice}</p>{/if}{#if settings.audio_mode==='silent'&&plan.lines?.length}<p
       role="note"
       class="text-xs text-amber-600 dark:text-amber-400">This scene has {plan.lines.length} spoken line{plan.lines.length===1?'':'s'} that won't be heard. Choose Sound made with the clip to hear them in the video.</p>{/if}
 <label class="block">Pictures<select
   aria-label="How clips use the scene's pictures"
   class="mt-1 min-h-11 w-full rounded-md border border-input bg-background p-2"
   value={settings.video_input??''}
   onchange={e=>{settings!.video_input=e.currentTarget.value||undefined;changed()}}><option
     value="">Automatic · scene photo first (recommended)</option><option
     value="references">Connected pictures as references</option><option value="first_frame">Start from a storyboard picture</option></select></label>
 {#if plan.video_input==='references'&&plan.pictures?.length}<p
   class="text-xs text-muted-foreground">Sent with each clip that shows them: {plan.pictures
       .map(
         (p, i) =>
           `@Image ${i + 1} ${p.name} (${p.kind === 'character' ? (p.sheet ? 'character sheet' : 'character') : p.kind})`
       )
       .join(' · ')}. No storyboard picture is made.</p>{:else}<p
   class="text-xs text-muted-foreground">Starts from this scene’s opening photo (or the previous scene’s final frame for continuous cuts) so you can check framing before paying for video{settings.video_input !== 'references' && plan.video_input === 'first_frame'
       ? ' — or choose Connected pictures to send library references directly'
       : ''}.</p>
 <label class="block">Joint with previous scene<select
   aria-label="Joint with previous scene"
   class="mt-1 min-h-11 w-full rounded-md border border-input bg-background p-2"
   value={settings.transition??''}
   onchange={e=>{settings!.transition=(e.currentTarget.value||undefined) as ProductionSettings['transition'];changed()}}><option
     value="">Automatic · smooth joint when continuing same scene</option><option
     value="last_frame">Smooth joint · start from previous clip’s final frame</option><option
     value="storyboard">Hard cut · start from this scene’s own photo</option></select></label>
 {#if plan.chain_from_output}<p
   class="text-xs text-emerald-700 dark:text-emerald-300">Starts directly from the final frame of “{plan.chain_from_scene}” for a seamless cut (no storyboard call needed).</p>{:else if plan.chain_pending}<p
   class="text-xs text-muted-foreground">Will continue seamlessly from “{plan.chain_from_scene}” once its video is rendered.</p>{/if}
 <div class="space-y-2">
   <label class="block">Ending frame<select
     aria-label="Ending frame transition"
     class="mt-1 min-h-11 w-full rounded-md border border-input bg-background p-2"
     value={settings.end_transition ?? ''}
     onchange={e => {
       const next = (e.currentTarget.value || '') as ProductionSettings['end_transition'];
       settings!.end_transition = next || undefined;
       if (next !== 'asset') settings!.end_frame_asset_id = undefined;
       else if (!settings!.end_frame_asset_id && libraryImages[0]) settings!.end_frame_asset_id = libraryImages[0].id;
       changed();
     }}><option value="">Open ending · AI decides how clip finishes</option><option
       value="next_storyboard">Smooth into next scene · end on next scene’s photo</option><option
       value="asset">Custom ending image · pick or upload</option></select></label>
   {#if settings.end_transition && plan.end_frame_supported === false}<p
     role="note"
     class="text-xs text-amber-600 dark:text-amber-400">The active video model ({plan.model}) does not support target ending frames.</p>{/if}
   {#if settings.end_transition === 'asset'}
     <div class="flex flex-wrap items-center gap-2">
       <select
         aria-label="Choose custom ending image"
         class="min-h-10 min-w-0 flex-1 rounded-md border border-input bg-background p-2 text-xs"
         value={settings.end_frame_asset_id ?? ''}
         onchange={e => {
           settings!.end_frame_asset_id = e.currentTarget.value || undefined;
           changed();
         }}
       >
         <option value="">{loadingAssets ? 'Loading images…' : 'Select a library image…'}</option>
         {#each libraryImages as img (img.id)}
           <option value={img.id}>{img.name} ({img.type})</option>
         {/each}
       </select>
       <input
         bind:this={endFileInput}
         type="file"
         accept="image/png,image/jpeg,image/webp"
         class="hidden"
         onchange={e => {
           void uploadEndFrame(e.currentTarget.files?.[0]);
           e.currentTarget.value = '';
         }}
       />
       <Button type="button" size="sm" variant="outline" disabled={uploadingEnd} onclick={() => endFileInput?.click()}>
         {uploadingEnd ? 'Uploading…' : 'Upload ending image'}
       </Button>
     </div>
     {#if endUploadErr}<p role="alert" class="text-xs text-destructive">{endUploadErr}</p>{/if}
   {/if}
   {#if plan.end_frame_url}
     <div class="flex items-center gap-2 rounded-md border border-border bg-muted/30 p-2 text-xs">
       <img
         src={thumbUrl(plan.end_frame_url, 160) ?? plan.end_frame_url}
         alt={plan.end_frame_label || 'Target ending frame'}
         class="h-12 w-16 rounded object-cover"
       />
       <div class="min-w-0">
         <p class="font-medium truncate">Ends on: {plan.end_frame_label || 'Target frame'}</p>
         <p class="text-muted-foreground">Passed as last_frame on the final clip of this scene.</p>
       </div>
     </div>
   {/if}
 </div>{/if}
 <details><summary class="min-h-11 cursor-pointer py-2">Clips & music options</summary><div class="space-y-3 pb-2">
 <label class="block">Clip strategy<select
   aria-label="Clip strategy"
   class="mt-1 min-h-11 w-full rounded-md border border-input bg-background p-2"
   bind:value={settings.strategy}
   onchange={()=>{settings!.dialogue_shots={};changed()}}><option
     value="auto">Automatic · group consecutive shots</option><option value="shots">Separate clip for each shot</option></select></label>
 {#if settings.audio_mode==='native'}<label class="block">Music direction <span class="text-muted-foreground">(optional)</span><textarea
   aria-label="Native music direction"
   rows="2"
   maxlength="1500"
   class="mt-1 w-full rounded-md border border-input bg-background p-2"
   bind:value={settings.music_prompt}
   oninput={changed}
   placeholder="Gentle piano that warms as Pip finds Mama"></textarea></label><p
     class="text-xs text-muted-foreground">Leave empty for dialogue and ambience only. For music spanning several clips, add one continuous track in the editor.</p>{/if}
 </div></details>
 {#if settings}
 <details ontoggle={e => { if ((e.currentTarget as HTMLDetailsElement).open) void loadVideoAssets(); }}>
  <summary class="min-h-11 cursor-pointer py-2">Model, resolution &amp; prompt overrides</summary>
  <div class="space-y-3 pb-2 text-xs">
    <div class="grid grid-cols-2 gap-2">
      <label class="block">Provider override <span class="text-muted-foreground">(optional)</span>
        <input
          aria-label="Provider override"
          class="mt-1 min-h-10 w-full rounded-md border border-input bg-background px-2"
          placeholder="Default routing"
          value={settings.provider ?? ''}
          oninput={e => { settings!.provider = e.currentTarget.value.trim() || undefined; changed(); }}
        />
      </label>
      <label class="block">Model override <span class="text-muted-foreground">(optional)</span>
        <input
          aria-label="Model override"
          class="mt-1 min-h-10 w-full rounded-md border border-input bg-background px-2"
          placeholder="Default model"
          value={settings.model ?? ''}
          oninput={e => { settings!.model = e.currentTarget.value.trim() || undefined; changed(); }}
        />
      </label>
    </div>
    <div class="grid grid-cols-2 gap-2">
      <label class="block">Resolution
        <select
          aria-label="Scene resolution"
          class="mt-1 min-h-10 w-full rounded-md border border-input bg-background px-2"
          value={settings.resolution ?? ''}
          onchange={e => { settings!.resolution = e.currentTarget.value || undefined; changed(); }}
        >
          <option value="">Brief / global default</option>
          <option value="auto">Model default</option>
          <option value="480p">480p</option>
          <option value="720p">720p</option>
          <option value="1080p">1080p HD</option>
          <option value="4k">4K UHD</option>
        </select>
      </label>
      <label class="block">Seed <span class="text-muted-foreground">(optional)</span>
        <input
          aria-label="Seed"
          type="number"
          class="mt-1 min-h-10 w-full rounded-md border border-input bg-background px-2"
          placeholder="Random"
          value={settings.seed ?? ''}
          oninput={e => {
            const v = e.currentTarget.value.trim();
            settings!.seed = v === '' ? undefined : Math.trunc(Number(v));
            changed();
          }}
        />
      </label>
    </div>
    <label class="block">Prompt language mode
      <select
        aria-label="Prompt language mode"
        class="mt-1 min-h-10 w-full rounded-md border border-input bg-background px-2"
        value={settings.prompt_language ?? ''}
        onchange={e => { settings!.prompt_language = e.currentTarget.value || undefined; changed(); }}
      >
        <option value="">Automatic (match model/story)</option>
        <option value="en">Force English prompt</option>
        <option value="zh">Force Chinese prompt</option>
        <option value="verbatim">Verbatim custom prompt</option>
      </select>
    </label>
    <label class="flex items-center gap-2">
      <input
        type="checkbox"
        checked={!!settings.lock_prompt}
        onchange={e => { settings!.lock_prompt = e.currentTarget.checked; changed(); }}
      />
      Lock exact prompt (skip AI rewriting)
    </label>
    {#if settings.lock_prompt || settings.prompt_language === 'verbatim'}
      <label class="block">Custom locked video prompt
        <textarea
          aria-label="Custom locked video prompt"
          rows="3"
          maxlength="4000"
          class="mt-1 w-full rounded-md border border-input bg-background p-2"
          placeholder="Exact prompt sent to the video model…"
          value={settings.custom_prompt ?? ''}
          oninput={e => { settings!.custom_prompt = e.currentTarget.value; changed(); }}
        ></textarea>
      </label>
    {/if}
    <div class="flex flex-wrap gap-4">
      <label class="flex items-center gap-2">
        <input
          type="checkbox"
          checked={!!settings.allow_brand_text}
          onchange={e => { settings!.allow_brand_text = e.currentTarget.checked; changed(); }}
        />
        Allow on-screen brand text / logos
      </label>
      <label class="flex items-center gap-2">
        <input
          type="checkbox"
          checked={!!settings.style_locked}
          onchange={e => { settings!.style_locked = e.currentTarget.checked; changed(); }}
        />
        Lock scene style (skip project style propagation)
      </label>
    </div>
    <div class="flex flex-wrap items-center gap-2 border-t border-border pt-2">
      <Button type="button" size="sm" variant="outline" disabled={dirty || previewLoading} onclick={previewPrompt}>
        {previewLoading ? 'Loading prompt…' : 'Preview compiled prompt'}
      </Button>
      <input
        bind:this={voiceFileInput}
        type="file"
        accept=".wav,.mp3,.m4a,.flac,.ogg,.opus,audio/*"
        class="hidden"
        onchange={e => { void uploadVoiceTrackFile(e.currentTarget.files?.[0]); e.currentTarget.value = ''; }}
      />
      <Button type="button" size="sm" variant="outline" disabled={uploadingVoice} onclick={() => voiceFileInput?.click()}>
        {uploadingVoice ? 'Uploading VO…' : 'Upload studio VO track'}
      </Button>
    </div>
    {#if previewErr}<p role="alert" class="text-destructive">{previewErr}</p>{/if}
    {#if previewClips.length}
      <div class="space-y-1.5 rounded-md border border-border bg-muted/30 p-2">
        {#each previewClips as pc (pc.unit_index)}
          <div>
            <p class="font-medium">Clip {pc.unit_index + 1} · {pc.duration}s ({pc.writer})</p>
            <pre class="mt-0.5 max-h-40 overflow-auto whitespace-pre-wrap text-[11px]">{pc.prompt}</pre>
          </div>
        {/each}
      </div>
    {/if}
    <div class="flex flex-wrap items-center gap-2 border-t border-border pt-2">
      <select
        aria-label="Bind uploaded video asset"
        class="min-h-9 min-w-0 flex-1 rounded-md border border-input bg-background px-2"
        bind:value={selectedVideoAsset}
      >
        <option value="">{loadingVideos ? 'Loading uploaded videos…' : 'Bind uploaded video as scene take…'}</option>
        {#each videoAssets as va (va.id)}
          <option value={va.id}>{va.name}</option>
        {/each}
      </select>
      <Button type="button" size="sm" variant="outline" disabled={!selectedVideoAsset || bindingVideo} onclick={bindVideoTake}>
        {bindingVideo ? 'Binding…' : 'Use as take'}
      </Button>
    </div>
    {#if bindVideoNotice}<p role="status" class="text-emerald-700 dark:text-emerald-300">{bindVideoNotice}</p>{/if}
  </div>
 </details>
 {/if}
 {#if plan.units.length>1&&settings.audio_mode==='native'&&plan.lines?.length}<div class="space-y-2"><p
   class="text-xs text-muted-foreground">Assign each line to one clip so it is not repeated in every clip. Save the strategy first if you changed the grouping.</p>{#each plan.lines as line (line.id)}{#if line.from_script}<p
   class="text-xs">{line.text}<span class="block text-muted-foreground">{clipOfShot(line.shot_id)} · shot chosen in the spoken script</span></p>{:else}<label
   class="block text-xs">{line.text}<select
   aria-label={`Clip for dialogue ${line.id}`}
   class="mt-1 min-h-11 w-full rounded-md border border-input bg-background p-2"
   value={plan.units.find(u => u.shot_ids.includes(settings!.dialogue_shots?.[line.id] ?? ''))?.shot_ids[0] ?? ''}
   onchange={e => {
     settings!.dialogue_shots = { ...settings!.dialogue_shots, [line.id]: e.currentTarget.value };
     changed();
   }}><option value="">Choose clip…</option>{#each plan.units as unit}<option
     value={unit.shot_ids[0]}>Clip {unit.index+1} · {unit.start}–{unit.start+unit.length}s</option>{/each}</select></label>{/if}{/each}</div>{/if}
 {#if dirty}<div class="flex flex-wrap items-center gap-2"><Button
   type="button"
   size="sm"
   disabled={saving}
   onclick={save}>{saving?'Saving…':'Save video options'}</Button><span class="text-xs text-muted-foreground">Save before generating</span></div>{/if}
 </fieldset>
 <label class="flex items-start gap-2 text-xs"><input
   type="checkbox"
   class="mt-1"
   checked={newVersion}
   onchange={e=>{newVersion=e.currentTarget.checked;report()}}
   disabled={disabled||saving||loading||checkingProvider}/>Generate another paid version of completed clips. Active clips are always reused.</label><div
   role="status"
   aria-label="Generation cost summary"
   class="space-y-1 border-t border-border pt-3"><p
     class="font-medium">{plan.units.length} clip{plan.units.length===1?'':'s'} · {plan.edited_seconds}s final edit</p><p>{cost.calls} new paid video call{cost.calls===1?'':'s'} · {cost.seconds}s to generate · {cost.reused} existing clip{cost.reused===1?'':'s'} reused</p><p
     class="text-xs text-muted-foreground">Video model: {plan.model} via {plan.provider}. {plan.generated_seconds > plan.edited_seconds
         ? `${plan.generated_seconds - plan.edited_seconds}s of model minimum-duration padding will be trimmed in the editor. `
         : ''}{plan.chain_from_output && cost.calls > 0
         ? 'Continues from previous clip’s final frame (no scene image call).'
         : plan.video_input === 'references' && cost.calls > 0
           ? 'Uses the scene’s connected reference pictures directly.'
           : plan.storyboard_required && cost.calls > 0
             ? 'Requires a reviewed scene image first — video rendering is blocked until the scene image is ready.'
             : cost.calls
               ? 'Uses the current scene image (reused, no extra image call).'
               : 'Existing videos reused without image generation.'}{plan.end_frame_asset_id ? ` Ends seamlessly on “${plan.end_frame_label || 'target image'}”.` : ''} {quoteEstimate?.known && quoteEstimate.total > 0 ? `Estimated video cost: ~${usd(quoteEstimate.total)}.` : 'Provider credits apply.'}</p></div>
 {#if plan.speech?.clips?.some(c => c.summary)}<div aria-label="Speech check" class="space-y-1">{#each plan.speech.clips.filter(c => c.summary) as clip (clip.index)}<p
   class="text-xs {clip.verdict === 'too_long' ? 'text-destructive' : clip.verdict === 'tight' ? 'text-amber-700 dark:text-amber-300' : 'text-muted-foreground'}">{clip.summary}</p>{/each}{#if speechWontFit}<p
   role="alert"
   class="text-xs text-destructive">{autofit && autofitDone && !fitting
       ? "Full auto fitted the script, but it still won't fit. Shorten its lines, or press Render scene to make it anyway."
       : "The video model will cut off or rush lines that don't fit. Fit the script first (free), or make the video anyway."}</p>{/if}{#if plan.speech.verdict === 'too_long' || plan.speech.clips.some(c => c.shots_over)}<Button
   type="button"
   size="sm"
   variant={speechWontFit ? 'default' : 'outline'}
   disabled={fitting || disabled}
   onclick={fitScript}>{fitting ? 'Fitting…' : 'Fit script'}</Button>{/if}{#if scriptFit}<ScriptFitReview
   fits={[scriptFit]}
   {characters}
   onapplied={async () => { scriptFit = null; await load(); }}
   ondismiss={() => (scriptFit = null)} />{/if}</div>{/if}
 {#if plan.blocked}
   <div class="space-y-2 rounded-md border border-destructive/40 bg-destructive/5 p-2.5">
     <p role="alert" class="text-xs text-destructive">{plan.blocked}</p>
     <div class="flex flex-wrap items-center gap-2">
       {#if providerBlocked}
         <Button
           type="button"
           size="sm"
           variant="outline"
           disabled={disabled || loading || saving || checkingProvider}
           onclick={checkProviderAgain}
         >{checkingProvider ? 'Checking…' : 'Check again'}</Button>
         <Button type="button" size="sm" variant="ghost" href="/settings#providers">Open Provider Settings</Button>
       {:else if plan.blocked_reason === 'active_render' || plan.blocked_reason === 'uncertain_render'}
         <Button type="button" size="sm" variant="outline" href={`/render?scene_id=${encodeURIComponent(scene)}`}>
           Open My videos
         </Button>
         <Button type="button" size="sm" variant="ghost" disabled={loading} onclick={load}>Recheck plan</Button>
       {:else if plan.blocked_reason === 'dialogue_unassigned'}
         <span class="text-xs text-muted-foreground">Assign each spoken line to a clip above, then click Save video options.</span>
       {:else if plan.blocked_reason === 'voice_first_unsupported'}
         <Button type="button" size="sm" variant="outline" href="/voices">Open Voices</Button>
         <Button type="button" size="sm" variant="ghost" href="/settings#providers">Open Settings</Button>
         <Button type="button" size="sm" variant="ghost" disabled={!!recovering} onclick={switchToTogether}>
           {recovering === 'sound_mode' ? 'Switching…' : 'Switch to native sound'}
         </Button>
       {:else if plan.blocked_reason === 'voice_first_missing_tracks' || plan.blocked_reason === 'voice_tracks_missing'}
         <Button type="button" size="sm" variant="outline" disabled={!!recovering || disabled} onclick={makeVoiceTracks}>
           {recovering === 'voice_tracks' ? 'Generating…' : 'Make voice tracks'}
         </Button>
         <Button type="button" size="sm" variant="ghost" href="/voices">Open Voices</Button>
       {:else if plan.blocked_reason === 'voice_first_too_long' || plan.blocked_reason === 'voice_track_too_long'}
         <Button type="button" size="sm" variant="outline" disabled={fitting || disabled} onclick={fitScript}>
           {fitting ? 'Fitting…' : 'Fit script'}
         </Button>
         {#if onask}
           <Button type="button" size="sm" variant="ghost" onclick={() => onask?.('Help shorten the spoken lines for this scene so the voice tracks fit.')}>
             Ask assistant to shorten
           </Button>
         {/if}
       {:else if plan.blocked_reason === 'end_frame_unsupported' || plan.blocked_reason === 'end_frame_missing'}
         <Button type="button" size="sm" variant="outline" disabled={!settings || disabled} onclick={clearEndFrame}>
           Clear ending frame
         </Button>
       {:else if plan.blocked_reason === 'too_many_references' || plan.blocked_reason === 'excluded_references' || plan.blocked_reason === 'missing_references'}
         {#if onOpenReferences}
           <Button type="button" size="sm" variant="outline" onclick={onOpenReferences}>Open Scene references</Button>
         {/if}
       {:else if !plan.units?.length && onOpenShots}
         <Button type="button" size="sm" variant="outline" onclick={onOpenShots}>Open Shots</Button>
       {:else if onask}
         <Button type="button" size="sm" variant="outline" onclick={() => onask?.(`Help resolve why this scene render is blocked: ${plan?.blocked}`)}>
           Ask assistant
         </Button>
       {/if}
     </div>
     {#if recheckedStillBlocked}<p role="status" class="text-xs text-muted-foreground">Checked just now — {plan.provider} still reports this issue.</p>{/if}
   </div>
 {/if}
 {#if checkNotice && !plan.blocked}
   <p role="status" class="text-xs text-emerald-700 dark:text-emerald-300">{checkNotice}</p>
 {/if}
 {#if plan.storyboard_required && !plan.blocked && plan.references_ready && cost.calls > 0}<p role="alert"
   class="text-xs text-destructive">{plan.storyboard_message || "Generate and review this scene's opening image before rendering video so you can check or tweak it before paying for video."}</p>{/if}
 {#if plan.storyboard_required && plan.references_ready && cost.calls > 0}<div class="flex flex-wrap gap-2">
   {#if onOpenStoryboard}<Button type="button" size="sm" variant="default" disabled={disabled} onclick={onOpenStoryboard}>Open scene image</Button>{/if}
   {#if onask}<Button type="button" size="sm" variant="outline" disabled={disabled} onclick={() => onask?.('Make the opening scene image for this scene first so I can check or tweak it before rendering video.')}>Make scene image in chat</Button>{/if}
 </div>{/if}
 {#if !plan.references_ready}
   <div class="space-y-2">
     <p role="alert" class="text-xs text-destructive">
       {#if plan.reference_block_reason === 'too_many_references'}
         Too many references are attached to this scene (limit {plan.reference_limit ?? 8}). Remove extra props or references before rendering.
       {:else if plan.reference_block_reason === 'excluded_references'}
         One or more attached character or scene pictures are excluded. Restore or replace them before rendering.
       {:else}
         Some character or scene pictures are missing or excluded. Fix them before making this video; saved work is kept.
       {/if}
     </p>
     <div class="flex flex-wrap gap-2">
       {#if onOpenReferences}<Button type="button" size="sm" variant="outline" disabled={disabled} onclick={onOpenReferences}>Open Scene references</Button>{/if}
       {#if onask}<Button
         type="button"
         size="sm"
         variant="outline"
         disabled={disabled}
         onclick={() =>
           onask?.(
             'Help fix the missing or excluded character and scene pictures for this scene. Keep the pictures that are usable.'
           )}>Fix pictures in chat</Button>{/if}
     </div>
   </div>
 {/if}
 <Button type="button" size="sm" variant="outline" href={editSceneHref(scene)}>Trim clips & add music</Button>
 {/if}
 {#if error}<p role="alert" class="text-xs text-destructive">{error}</p>{/if}
</section>
