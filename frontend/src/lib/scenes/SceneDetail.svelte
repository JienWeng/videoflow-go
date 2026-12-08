<script lang="ts">
  import ProductionControls from '$lib/production/ProductionControls.svelte';
  let productionPlanId = $state(''),
    productionBlocked = $state(true),
    productionNewVersion = $state(false),
    productionQuote = $state({ calls: 0, seconds: 0, storyboards: 0 });
  import { page } from '$app/state';
  import { tick, untrack } from 'svelte';
  import SceneStyle from './SceneStyle.svelte';
  import SceneReferences from './SceneReferences.svelte';
  import SceneSpokenScript from './SceneSpokenScript.svelte';
  import VideoPreview from '$lib/components/VideoPreview.svelte';
  import { sceneStages } from './stages';
  import type { SceneRenderRequest, SceneStep, StoryboardTweakOptions } from './types';
  import type { Asset, AssetPlan, Character, RenderOutput, SceneProgress, SceneReferenceState, Scene, Shot, StyleGuide } from '$lib/api-types';
  import { mediaUrl, thumbUrl } from '$lib/api';
  import { Button } from '$lib/components/ui/button';
  import { Badge } from '$lib/components/ui/badge';
  import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '$lib/components/ui/table';
  import {
    Wand2,
    Save,
    LayoutGrid,
    Video,
    Images,
    Trash2,
    Sparkles,
    ImagePlus,
    Lightbulb,
    VolumeX,
    Check,
    Maximize2,
    Clock,
    Film,
    Plus,
    ChevronUp,
    ChevronDown,
    Upload
  } from '@lucide/svelte';

  // The full detail of the selected scene. The parent owns all state + handlers
  // (keyed maps shared with the list); we bind into them so nothing is lost.
  let {
    s,
    steps,
    characters,
    style,
    busy,
    opBusy,
    sceneDirty = false,
    shotDirty = (_sh: Shot) => false,
    storyboard = null,
    preview = null,
    videoOutput = null,
    videoOutputs = [],
    shots = [],
    // bindable per-scene state maps
    castSelection = $bindable(),
    sceneRefine = $bindable(),
    shotRefine = $bindable(),
    autoProps = $bindable(),
    assetInstr = $bindable(),
    assetMax = $bindable(),
    generatedAssets = $bindable(),
    assetPlans = $bindable(),
    planSelected = $bindable(),
    // handlers
    onExpand,
    onSave,
    onRefineScene,
    onToggleCast,
    onGenerateShots,
    onAddShot,
    onMoveShot,
    onSaveShot,
    onRefineShot,
    onDeleteShot,
    onSuggestAssets,
    onGenerateAssets,
    onGenerateSelectedAssets,
    onGenerateStoryboard,
    onTweakStoryboard,
    onSelectStoryboard,
    onUploadStoryboard,
    onRenderScene,
    onSelectTake,
    progress = null,
    onDelete,
    onLightbox,
    onReferencesChanged,
    renderError = '',
    onDismissRenderError
  }: {
    s: Scene;
    steps: SceneStep[];
    characters: Character[];
    style: StyleGuide | null;
    busy: Record<string, boolean>;
    opBusy: Record<string, boolean>;
    sceneDirty?: boolean;
    shotDirty?: (shot: Shot) => boolean;
    storyboard?: Asset | null;
    preview?: Asset | null;
    videoOutput?: RenderOutput | null;
    videoOutputs?: RenderOutput[];
    shots?: Shot[];
    castSelection: Record<string, string[]>;
    sceneRefine: Record<string, string>;
    shotRefine: Record<string, string>;
    autoProps: Record<string, boolean>;
    assetInstr: Record<string, string>;
    assetMax: Record<string, number>;
    generatedAssets: Record<string, Asset[]>;
    assetPlans: Record<string, AssetPlan | null>;
    planSelected: Record<string, boolean[]>;
    onExpand: (s: Scene) => void;
    onSave: (s: Scene) => void;
    onRefineScene: (s: Scene) => void;
    onToggleCast: (sceneId: string, characterId: string) => void;
    onGenerateShots: (s: Scene) => void;
    onAddShot: (s: Scene) => void;
    onMoveShot: (s: Scene, shot: Shot, dir: -1 | 1) => void;
    onSaveShot: (shot: Shot) => void;
    onRefineShot: (s: Scene, shot: Shot) => void;
    onDeleteShot: (s: Scene, shot: Shot) => void;
    onSuggestAssets: (s: Scene) => void;
    onGenerateAssets: (s: Scene) => void;
    onGenerateSelectedAssets: (s: Scene) => void;
    onGenerateStoryboard: (s: Scene) => void;
    onTweakStoryboard?: (s: Scene, opts: StoryboardTweakOptions) => Promise<void> | void;
    onSelectStoryboard?: (s: Scene, assetId: string) => Promise<void> | void;
    onUploadStoryboard?: (s: Scene, file: File) => Promise<void> | void;
    onRenderScene: (request: SceneRenderRequest) => void;
    onSelectTake?: (outputId: string) => Promise<void> | void;
    progress?: SceneProgress | null;
    onDelete: (s: Scene) => void;
    onLightbox: (asset: Asset | null) => void;
    onReferencesChanged: () => Promise<void>;
    renderError?: string;
    onDismissRenderError?: () => void;
  } = $props();

  // Stage disclosure follows saved work; generation controls live inside each stage.
  let referenceInfo = $state<SceneReferenceState | null>(null);
  let spokenDirty = $state(false);
  let tweakInstr = $state<Record<string, string>>({});
  let uploadInput = $state<HTMLInputElement>();
  let heroTweakOpen = $state(false);
  let photoDragOver = $state(false);
  function handlePhotoDrop(e: DragEvent) {
    photoDragOver = false;
    const file = e.dataTransfer?.files?.[0];
    if (!file || !file.type.startsWith('image/') || opBusy[`sb-${s.id}`] || !onUploadStoryboard) return;
    e.preventDefault();
    void onUploadStoryboard(s, file);
  }
  // The scene's clips use its connected pictures: it has, and needs, no storyboard.
  const usesReferences = $derived(!!progress?.reference_mode);
  let references: SceneReferences | undefined;
  let scenePanel = $state<HTMLElement>();
  const currentStoryboard = $derived(
    referenceInfo?.storyboards?.find(a => a.id === referenceInfo?.active_storyboard_id) ?? storyboard
  );
  let lastStoryboardId = untrack(() => storyboard?.id);
  $effect(() => {
    const id = storyboard?.id;
    const sid = s.id;
    if (id !== lastStoryboardId) {
      lastStoryboardId = id;
      if (sid && references) untrack(() => void references?.reload());
    }
  });
  let showAll = $state(false);
  let opened = $state<Record<string, boolean>>({});
  const sections = $derived(
    sceneStages({
      expanded: !!steps.find(st => st.key === 'expand')?.done,
      shots: shots.length,
      storyboard: !!storyboard,
      rendered: !!steps.find(st => st.key === 'render')?.done,
      assets: (generatedAssets[s.id] ?? []).length,
      all: showAll,
      references: usesReferences
    })
  );
  const section = (key: string) => sections.find(st => st.key === key)!;
  const isOpen = (key: string) => opened[key] ?? section(key).open;
  let focusedShot = '';
  $effect(() => {
    const id = page.url.searchParams.get('shot_id');
    if (id && shots.some(shot => shot.id === id) && focusedShot !== id) {
      focusedShot = id;
      opened = { ...opened, shots: true };
      void tick().then(() => {
        const row = document.getElementById('scene-shot-' + id);
        row?.scrollIntoView({ block: 'center' });
        row?.focus();
      });
    }
  });
  const STAGE_FOR: Record<string, string> = {
    generate_shots: 'shots',
    generate_assets: 'assets',
    storyboard: 'storyboard',
    render_scene: 'render',
    retry_render: 'render'
  };
  async function openStage(key: string) {
    if (key === 'references') {
      await tick();
      const refsEl = scenePanel?.querySelector<HTMLElement>('[data-stage="references"]');
      refsEl?.scrollIntoView({ block: 'start' });
      refsEl?.querySelector('summary')?.focus({ preventScroll: true });
      return;
    }
    if (!section(key).visible) showAll = true;
    opened = { ...opened, [key]: true };
    await tick();
    const stage = scenePanel?.querySelector<HTMLElement>(`[data-stage="${key}"]`);
    stage?.scrollIntoView({ block: 'start' });
    stage?.querySelector('summary')?.focus({ preventScroll: true });
  }
  let appliedFocus = '';
  $effect(() => {
    const focus = page.url.searchParams.get('focus') ?? '';
    if (focus && focus !== appliedFocus && ['storyboard', 'references', 'shots', 'render'].includes(focus)) {
      appliedFocus = focus;
      untrack(() => void openStage(focus));
    }
  });
  async function refreshSceneLook() {
    await onReferencesChanged();
    await references?.reload();
  }
  const remember = (key: string, event: Event) => (opened[key] = (event.currentTarget as HTMLDetailsElement).open);

  const firstNotDone = $derived(steps.findIndex(st => !st.done));
  const laterDone = $derived(firstNotDone !== -1 && steps.some((st, i) => i > firstNotDone && st.done));
  const currentIdx = $derived(laterDone ? -1 : firstNotDone);
  const current = $derived(currentIdx === -1 ? null : steps[currentIdx]);
  const nextStage = $derived(
    current?.key === 'expand'
      ? { key: 'scene', label: 'Review story & cast' }
      : current?.key === 'shots'
        ? { key: 'shots', label: 'Set up shots' }
        : !usesReferences && (current?.key === 'storyboard' || referenceInfo?.storyboard_ready === false)
          ? { key: 'storyboard', label: 'Review storyboard' }
          : { key: 'render', label: current ? 'Review render plan' : 'View video options' }
  );
</script>

<div class="p-4 sm:p-5" bind:this={scenePanel}>
  <input
    bind:this={uploadInput}
    type="file"
    accept="image/png,image/jpeg,image/webp"
    class="hidden"
    onchange={e => {
      const inputEl = e.currentTarget as HTMLInputElement;
      const file = inputEl.files?.[0];
      inputEl.value = '';
      if (file) void onUploadStoryboard?.(s, file);
    }}
  />
  <!-- Status and identity stay visible; each stage owns its actions. -->
  <div class="flex flex-wrap items-start gap-4">
    {#if storyboard || !usesReferences}
      <!-- svelte-ignore a11y_no_static_element_interactions -->
      <div
        class="w-44 shrink-0 space-y-1.5"
        ondragover={e => {
          if (e.dataTransfer?.types?.includes('Files') && onUploadStoryboard) {
            e.preventDefault();
            photoDragOver = true;
          }
        }}
        ondragleave={() => (photoDragOver = false)}
        ondrop={handlePhotoDrop}
      >
        {#if currentStoryboard}
          <button type="button"
            class="group relative block aspect-video w-full overflow-hidden rounded-lg border transition-colors focus:outline-none focus:ring-2 focus:ring-ring {photoDragOver ? 'border-primary ring-2 ring-primary' : 'border-border'}"
            title="View opening scene image" onclick={() => onLightbox(currentStoryboard)}>
            <img class="size-full object-cover transition-transform group-hover:scale-105"
              src={thumbUrl(currentStoryboard?.file_path, 480) ?? mediaUrl(currentStoryboard?.file_path)} alt="Storyboard" loading="lazy" />
            <span class="absolute inset-0 flex items-center justify-center bg-black/0 group-hover:bg-black/40 transition-colors">
              <Maximize2 class="size-4 text-white opacity-0 group-hover:opacity-100 transition-opacity" />
            </span>
          </button>
        {:else}
          <div class="flex aspect-video w-full flex-col items-center justify-center gap-1 rounded-lg border border-dashed p-2 text-center text-[11px] text-muted-foreground {photoDragOver ? 'border-primary bg-primary/10' : 'border-border bg-muted/20'}">
            <Film class="size-4 opacity-60" />
            <span>Drop or upload image</span>
          </div>
        {/if}
        <div class="flex flex-wrap gap-1">
          {#if currentStoryboard && onTweakStoryboard}
            <Button size="sm" variant="outline" class="h-7 flex-1 px-2 text-[11px]"
              disabled={opBusy[`sb-${s.id}`]}
              onclick={() => (heroTweakOpen = !heroTweakOpen)}>
              <Sparkles class="mr-1 size-3" />Tweak
            </Button>
          {:else}
            <Button size="sm" variant="outline" class="h-7 flex-1 px-2 text-[11px]"
              disabled={referenceInfo?.references_ready===false || opBusy[`sb-${s.id}`] || !(shots?.length)}
              onclick={() => onGenerateStoryboard(s)}>
              <Images class="mr-1 size-3" />Make photo
            </Button>
          {/if}
          {#if onUploadStoryboard}
            <Button size="sm" variant="ghost" class="h-7 px-2 text-[11px]" title="Upload replacement scene image"
              disabled={opBusy[`sb-${s.id}`]}
              onclick={() => uploadInput?.click()}>
              <Upload class="size-3" />
            </Button>
          {/if}
        </div>
        {#if !currentStoryboard && !opBusy[`sb-${s.id}`] && (!(shots?.length) || referenceInfo?.references_ready === false)}
          <p class="text-[11px] text-muted-foreground">
            {!(shots?.length)
              ? 'Generate or add shots below before making the scene photo.'
              : 'Fix missing or excluded references below first.'}
          </p>
        {/if}
      </div>
    {:else if preview}
      <img
        class="size-20 shrink-0 rounded-lg border border-border object-cover {preview.type === 'character_reference' ? 'object-top' : 'object-center'}"
        src={thumbUrl(preview.file_path, 240) ?? mediaUrl(preview.file_path)}
        alt=""
        title={`Connected picture: ${preview.name ?? ''}`}
        loading="lazy" />
    {:else}
      <div class="flex size-20 shrink-0 items-center justify-center rounded-lg border border-dashed border-border bg-muted/30 text-muted-foreground/50">
        <Film class="size-5" />
      </div>
    {/if}

    <div class="min-w-0 flex-1 basis-52">
      <div class="flex items-center gap-2 mb-2">
        <h2 class="font-semibold text-base truncate" title={s.title}>{s.title || 'Untitled scene'}</h2>
        <Badge variant="secondary" class="shrink-0 gap-1"><Clock class="size-3" />{s.duration}s</Badge>
        {#if sceneDirty}
          <Badge variant="outline" class="shrink-0 border-amber-500/50 text-amber-800 dark:text-amber-300">Unsaved</Badge>
        {/if}
        <Button variant="ghost" size="icon" class="ml-auto size-8 text-muted-foreground hover:text-destructive"
          title="Delete scene" disabled={busy[`delete-${s.id}`]} onclick={() => onDelete(s)}>
          <Trash2 class="size-4" />
        </Button>
      </div>

      {#if progress}
        <div
          data-tour="scene-next"
          class="rounded-lg border px-3 py-2.5 {progress.stage==='needs_attention'?'border-amber-500/60 bg-amber-500/5':'border-border bg-muted/20'}"
          role="status"
          aria-label="Scene progress">
          <p class="text-sm font-medium">{progress.label}<span
            class="ml-2 text-xs font-normal text-muted-foreground">Step {Math.min(progress.step + 1, 4)} of 4</span></p>
          <p class="mt-1 max-w-prose text-xs text-muted-foreground">{progress.detail}</p>
          <div class="mt-2 flex flex-wrap gap-2">
            {#if progress.next.action === 'open_videos'}<Button size="sm" href="/render">{progress.next.label}</Button>
            {:else if progress.next.action === 'open_editor'}<Button
              size="sm"
              href={`/?view=edit&scene_id=${encodeURIComponent(s.id)}`}>{progress.next.label}</Button>
            {:else if progress.next.action === 'ask_assistant'}<Button
              size="sm"
              onclick={() =>
                window.dispatchEvent(
                  new CustomEvent('videoflow-ask-assistant', {
                    detail: { text: `Why is “${s.title}” stuck, and what should I do next?` }
                  })
                )}>{progress.next.label}</Button>
            {:else}<Button size="sm" onclick={() => openStage(STAGE_FOR[progress.next.action] ?? nextStage.key)}>{progress.next.label}</Button>{/if}
            {#if videoOutput}<Button
              size="sm"
              variant="outline"
              href={`/?view=edit&source=${encodeURIComponent('output-' + videoOutput.id)}&panel=voice`}>Fix voice</Button>{/if}
            {#if progress.stage === 'needs_attention' && progress.next.action !== 'ask_assistant'}<Button
              size="sm"
              variant="ghost"
              onclick={() =>
                window.dispatchEvent(
                  new CustomEvent('videoflow-ask-assistant', {
                    detail: { text: `Why did “${s.title}” stop, what is already saved, and what should I do next?` }
                  })
                )}>Ask the assistant</Button>{/if}
          </div>
        </div>
      {:else}
        <Button size="sm" onclick={() => openStage(nextStage.key)}>{nextStage.label}</Button>
      {/if}
    </div>

    {#if videoOutput}
      <div class="shrink-0">
        <VideoPreview
          path={videoOutput.captioned_path || videoOutput.video_path}
          poster={videoOutput.thumbnail_path || videoOutput.video_path}
          title={`Play ${s.title}`}
        />
      </div>
    {/if}
  </div>
  {#if heroTweakOpen && currentStoryboard && onTweakStoryboard}
    <form
      class="mt-3 flex flex-wrap items-center gap-2 rounded-lg border border-border bg-muted/20 p-2.5"
      onsubmit={async e => {
        e.preventDefault();
        const instruction = (tweakInstr[s.id] ?? '').trim();
        if (!instruction || opBusy[`sb-${s.id}`]) return;
        tweakInstr[s.id] = '';
        heroTweakOpen = false;
        await onTweakStoryboard?.(s, { instruction, edit_current: true, source_asset_id: currentStoryboard.id });
      }}
    >
      <input
        bind:value={tweakInstr[s.id]}
        disabled={opBusy[`sb-${s.id}`]}
        placeholder="Describe what to change on this scene image (keeps framing & style)…"
        class="min-w-[220px] flex-1 rounded-md border border-input bg-background px-2.5 py-1.5 text-sm"
      />
      <Button size="sm" type="submit" disabled={opBusy[`sb-${s.id}`] || !(tweakInstr[s.id] ?? '').trim()}>
        <Sparkles class="mr-1 size-3" />{opBusy[`sb-${s.id}`] ? 'Tweaking…' : 'Apply tweak'}
      </Button>
      <Button size="sm" type="button" variant="ghost" onclick={() => (heroTweakOpen = false)}>Cancel</Button>
    </form>
  {/if}

  <SceneStyle scene={s} projectStyle={style} disabled={sceneDirty}
    cast={characters.filter((character: {id: string}) => (s.character_ids_json ?? []).includes(character.id))}
    onchanged={refreshSceneLook} onstoryboard={() => openStage('storyboard')}/>
  <div data-stage="references">
    <SceneReferences bind:this={references} sceneId={s.id} scriptId={s.script_id} {characters} onchanged={onReferencesChanged} onstate={value=>referenceInfo=value}/>
  </div>
  <SceneSpokenScript sceneId={s.id} version={s.updated_at} {characters} onchanged={onReferencesChanged} ondirty={v => (spokenDirty = v)}/>

  <div class="mt-5 space-y-3">
    <div class="flex flex-wrap items-center justify-between gap-2"><Button
      variant="ghost"
      size="sm"
      aria-expanded={showAll}
      onclick={()=>showAll=!showAll}>{showAll?'Hide future stages':'Show all stages'}</Button></div>
    <!-- Scene -->
    {#if section('scene').visible}<details
      class="border-t border-border pt-2"
      open={isOpen('scene')}
      ontoggle={event=>remember('scene',event)}
      data-stage="scene">
      <summary class="min-h-11 cursor-pointer py-3 text-sm font-semibold">{section('scene').label}</summary><div class="pb-4">
      <div class="flex flex-wrap gap-4 items-end mb-2">
        <div style="flex:2;min-width:160px">
          <label class="block text-xs text-muted-foreground mb-1" for="title-{s.id}">Title</label>
          <input id="title-{s.id}" bind:value={s.title}
            class="w-full rounded-md border border-input bg-background px-2 py-1.5 text-sm" />
        </div>
        <div style="flex:0 0 90px;min-width:90px">
          <label class="block text-xs text-muted-foreground mb-1" for="dur-{s.id}">Duration</label>
          <input id="dur-{s.id}" type="number" min="3" bind:value={s.duration}
            class="w-full rounded-md border border-input bg-background px-2 py-1.5 text-sm" />
        </div>
        <div style="flex:0 0 100px;min-width:100px">
          <label class="block text-xs text-muted-foreground mb-1" for="ar-{s.id}">Aspect</label>
          <select id="ar-{s.id}" bind:value={s.aspect_ratio}
            class="w-full rounded-md border border-input bg-background px-2 py-1.5 text-sm">
            <option>9:16</option><option>16:9</option><option>1:1</option><option>4:5</option><option>3:4</option><option>4:3</option><option>21:9</option>
          </select>
        </div>
        <div>
          <Button variant={sceneDirty ? 'default' : 'secondary'} size="sm"
            disabled={busy[`save-${s.id}`] || !sceneDirty} onclick={() => onSave(s)}>
            <Save class="size-3 mr-1" />{busy[`save-${s.id}`] ? 'Saving…' : sceneDirty ? 'Save scene *' : 'Saved'}
          </Button>
        </div>
      </div>

      <label class="block text-xs text-muted-foreground mb-1" for="sum-{s.id}">Summary</label>
      <textarea id="sum-{s.id}" bind:value={s.summary}
        class="w-full rounded-md border border-input bg-background px-2 py-1.5 text-sm min-h-[70px] resize-y mb-3"></textarea>

      <div class="flex gap-2 mb-3">
        <input
          bind:value={sceneRefine[s.id]}
          placeholder="Tell AI what to change…"
          class="flex-1 rounded-md border border-input bg-background px-2 py-1.5 text-sm"
        />
        <Button variant="outline" size="sm"
          disabled={busy[`refine-${s.id}`] || !(sceneRefine[s.id] ?? '').trim()} onclick={() => onRefineScene(s)}>
          <Sparkles class="size-3 mr-1" />{busy[`refine-${s.id}`] ? 'Refining…' : 'AI refine'}
        </Button>
      </div>

      <div class="text-xs text-muted-foreground mb-1">Cast for expansion:</div>
      <div class="flex flex-wrap gap-3 mb-2">
        {#each characters as c}
          <label class="inline-flex items-center gap-1.5 text-sm cursor-pointer">
            <input
              type="checkbox"
              class="w-auto"
              checked={(castSelection[s.id] ?? s.character_ids_json ?? []).includes(c.id)}
              onchange={() => onToggleCast(s.id, c.id)}
            />
            {c.name}
          </label>
        {/each}
      </div>
      <Button variant="outline" size="sm" disabled={busy[`expand-${s.id}`]} onclick={() => onExpand(s)}>
        <Wand2
          class="size-3 mr-1" />{busy[`expand-${s.id}`]
              ? 'Expanding…'
              : steps.find(st => st.key === 'expand')?.done
                ? 'Re-expand scene (AI)'
                : 'Expand scene (AI)'}
      </Button>
    </div></details>{/if}

    <!-- Shots -->
    {#if section('shots').visible}<details
      class="border-t border-border pt-2"
      open={isOpen('shots')}
      ontoggle={event=>remember('shots',event)}
      data-stage="shots">
      <summary class="min-h-11 cursor-pointer py-3 text-sm font-semibold">{section('shots').label}</summary><div class="pb-4">
      <div class="flex flex-wrap items-center gap-2 mb-2">
        <Button variant="outline" size="sm" disabled={opBusy[`shots-${s.id}`]} onclick={() => onGenerateShots(s)}>
          <LayoutGrid class="size-3 mr-1" />{opBusy[`shots-${s.id}`] ? 'Generating…' : shots.length?'Regenerate shots (AI)':'Generate shots (AI)'}
        </Button>
        <Button variant="outline" size="sm" disabled={busy[`add-${s.id}`]} onclick={() => onAddShot(s)}>
          <Plus class="size-3 mr-1" />{busy[`add-${s.id}`] ? 'Adding…' : 'Add shot'}
        </Button>
        <label class="inline-flex items-center gap-1 text-xs text-muted-foreground cursor-pointer select-none">
          <input
            type="checkbox"
            class="w-auto"
            checked={autoProps[s.id] ?? true}
            onchange={(e) => (autoProps[s.id] = (e.currentTarget as HTMLInputElement).checked)}
          />
          auto props
        </label>
      </div>

      {#if shots?.length}
        <div class="flex gap-2 items-center">
          <Sparkles class="size-3.5 text-muted-foreground shrink-0" />
          <input
            bind:value={shotRefine[s.id]}
            placeholder="Shot refine instruction — then click the sparkles on a shot row…"
            class="flex-1 rounded-md border border-input bg-background px-2 py-1.5 text-xs"
          />
        </div>
        <div class="mt-2 overflow-x-auto">
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead class="w-16">#</TableHead>
                <TableHead class="w-1/2">prompt</TableHead>
                <TableHead>camera</TableHead>
                <TableHead>movement</TableHead>
                <TableHead class="w-16">s</TableHead>
                <TableHead></TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {#each shots as shot, i (shot.id)}
                <TableRow id={'scene-shot-'+shot.id} tabindex={-1}>
                  <TableCell>
                    <div class="flex items-center gap-0.5">
                      <span class="w-4 text-right">{shot.shot_order + 1}</span>
                      <div class="flex flex-col">
                        <button type="button" title="Move up"
                          class="text-muted-foreground/60 hover:text-foreground disabled:opacity-30"
                          disabled={i === 0 || busy[`reorder-${s.id}`]}
                          onclick={() => onMoveShot(s, shot, -1)}>
                          <ChevronUp class="size-3" />
                        </button>
                        <button type="button" title="Move down"
                          class="text-muted-foreground/60 hover:text-foreground disabled:opacity-30"
                          disabled={i === shots.length - 1 || busy[`reorder-${s.id}`]}
                          onclick={() => onMoveShot(s, shot, 1)}>
                          <ChevronDown class="size-3" />
                        </button>
                      </div>
                    </div>
                  </TableCell>
                  <TableCell>
                    <div class="relative">
                      <textarea class="w-full rounded border border-input bg-background px-2 py-1 text-xs min-h-[46px] resize-y"
                        bind:value={shot.prompt}></textarea>
                      {#if !/「[^」]+」/.test(shot.prompt ?? '')}
                        <VolumeX
                          class="absolute top-1 right-1 size-3.5 text-muted-foreground/60 pointer-events-none"
                          title="No spoken line — every shot should speak"
                        />
                      {/if}
                    </div>
                  </TableCell>
                  <TableCell>
                    <input class="w-full rounded border border-input bg-background px-2 py-1 text-xs"
                      bind:value={shot.camera} />
                  </TableCell>
                  <TableCell>
                    <input class="w-full rounded border border-input bg-background px-2 py-1 text-xs"
                      bind:value={shot.movement} />
                  </TableCell>
                  <TableCell>
                    <input type="number" min="1" max="15"
                      class="w-16 rounded border border-input bg-background px-2 py-1 text-xs"
                      bind:value={shot.duration} />
                  </TableCell>
                  <TableCell>
                    <div class="flex items-center gap-0.5">
                      <Button variant={shotDirty(shot) ? 'default' : 'outline'} size="sm"
                        disabled={busy[`save-${shot.id}`] || !shotDirty(shot)} onclick={() => onSaveShot(shot)}>
                        {busy[`save-${shot.id}`] ? 'Saving…' : shotDirty(shot) ? 'Save *' : 'Saved'}
                      </Button>
                      <Button variant="ghost" size="icon" class="size-7" title="AI refine this shot"
                        disabled={busy[`refine-${shot.id}`] || !(shotRefine[s.id] ?? '').trim()} onclick={() => onRefineShot(s, shot)}>
                        <Sparkles class="size-3.5" />
                      </Button>
                      <Button variant="ghost" size="icon" class="size-7 text-destructive hover:text-destructive"
                        title="Delete shot" disabled={busy[`delete-${shot.id}`]} onclick={() => onDeleteShot(s, shot)}>
                        <Trash2 class="size-3.5" />
                      </Button>
                    </div>
                  </TableCell>
                </TableRow>
              {/each}
            </TableBody>
          </Table>
        </div>
        <div class="text-xs text-muted-foreground mt-1">
          Shot durations sum to {shots.reduce((t, sh) => t + (sh.duration || 0), 0)}s
          (3–15s per render).
        </div>
      {:else}
        <p class="text-xs text-muted-foreground">Generate shots with AI or add one manually.</p>
      {/if}
    </div></details>{/if}

    <!-- Assets -->
    {#if section('assets').visible}<details
      class="border-t border-border pt-2"
      open={isOpen('assets')}
      ontoggle={event=>remember('assets',event)}
      data-stage="assets">
      <summary class="min-h-11 cursor-pointer py-3 text-sm font-semibold">{section('assets').label}</summary><div class="pb-4">
      <div class="text-xs text-muted-foreground mb-1">Generate backgrounds &amp; props for this scene:</div>
      <div class="flex flex-wrap gap-2 items-center">
        <input
          bind:value={assetInstr[s.id]}
          placeholder="e.g. 需要一个红色杯子 / a red cup"
          class="flex-1 min-w-[200px] rounded-md border border-input bg-background px-2 py-1.5 text-sm"
        />
        <input type="number" min="1" max="8" title="Max assets"
          value={assetMax[s.id] ?? 4}
          onchange={(e) => (assetMax[s.id] = Number((e.currentTarget as HTMLInputElement).value) || 4)}
          class="w-16 rounded-md border border-input bg-background px-2 py-1.5 text-sm"
        />
        <Button variant="outline" size="sm" disabled={busy[`plan-${s.id}`]} onclick={() => onSuggestAssets(s)}>
          <Lightbulb class="size-3 mr-1" />{busy[`plan-${s.id}`] ? 'Suggesting…' : 'Suggest'}
        </Button>
        <Button variant="outline" size="sm" disabled={opBusy[`assets-${s.id}`]} onclick={() => onGenerateAssets(s)}>
          <ImagePlus class="size-3 mr-1" />{opBusy[`assets-${s.id}`] ? 'Generating…' : 'Generate assets'}
        </Button>

      </div>
      {#if assetPlans[s.id]?.assets?.length}
        {@const plan = assetPlans[s.id]!}
        {@const selectedItems = plan.assets.filter((_, i) => planSelected[s.id]?.[i])}
        {@const reuseCount = selectedItems.filter(a => a.reuse).length}
        {@const genCount = selectedItems.length - reuseCount}
        <div class="mt-2 rounded-md border border-border p-2 space-y-2">
          <div class="text-xs font-medium">Suggested assets</div>
          <div class="flex flex-wrap gap-2">
            {#each plan.assets as a, i (i)}
              <label class="flex w-[230px] cursor-pointer items-start gap-2 rounded-md border border-border p-2 text-xs">
                <input type="checkbox" class="mt-0.5 w-auto" bind:checked={planSelected[s.id][i]} />
                <span class="min-w-0">
                  <span class="flex items-center gap-1.5">
                    <span class="font-medium truncate">{a.name}</span>
                    <Badge variant="secondary" class="text-[10px] px-1.5 py-0">{a.asset_type}</Badge>
                    {#if a.reuse}
                      <Badge variant="secondary" class="text-[10px] px-1.5 py-0 text-muted-foreground">reuses existing</Badge>
                    {/if}
                  </span>
                  <span class="block text-muted-foreground mt-0.5">{a.description}</span>
                  {#if a.shot_orders?.length}
                    <span class="block text-muted-foreground mt-0.5">
                      shots {a.shot_orders.map(o => `#${o + 1}`).join(', ')}
                    </span>
                  {/if}
                </span>
              </label>
            {/each}
          </div>
          {#if plan.reasoning}
            <p class="text-xs text-muted-foreground">{plan.reasoning}</p>
          {/if}
          <Button size="sm" disabled={opBusy[`assets-${s.id}`] || !selectedItems.length}
            onclick={() => onGenerateSelectedAssets(s)}>
            <ImagePlus class="size-3 mr-1" />
            {opBusy[`assets-${s.id}`]
              ? 'Generating…'
              : reuseCount
                ? `Generate ${genCount} + reuse ${reuseCount}`
                : `Generate selected (${genCount})`}
          </Button>
        </div>
      {/if}
      {#if generatedAssets[s.id]?.length}
        <div class="flex flex-wrap gap-2 mt-2">
          {#each generatedAssets[s.id] as a (a.id)}
            <div class="w-[120px]">
              {#if mediaUrl(a.file_path)}
                <img class="w-full aspect-square object-cover rounded-md border border-border"
                  src={thumbUrl(a.file_path, 240) ?? mediaUrl(a.file_path)} alt={a.name} loading="lazy" />
              {/if}
              <div class="text-xs text-muted-foreground truncate mt-0.5" title={a.name}>{a.name}</div>
            </div>
          {/each}
        </div>
      {/if}
    </div></details>{/if}

    <!-- Storyboard -->
    {#if section('storyboard').visible}<details
      class="border-t border-border pt-2"
      open={isOpen('storyboard')}
      ontoggle={event=>remember('storyboard',event)}
      data-stage="storyboard">
      <summary class="min-h-11 cursor-pointer py-3 text-sm font-semibold">{section('storyboard').label}</summary><div class="space-y-3 pb-4">
      {#if currentStoryboard}
        {@const isTweaked = !!currentStoryboard.metadata_json?.user_tweaked}
        {@const isUploaded = !!currentStoryboard.metadata_json?.uploaded}
        <div class="flex flex-wrap items-center gap-2 text-xs">
          {#if referenceInfo?.storyboard_ready}
            <Badge variant="secondary" class="gap-1"><Check class="size-3" />Ready for video</Badge>
          {:else}
            <Badge variant="outline" class="border-amber-500/50 text-amber-800 dark:text-amber-300">Outdated — refresh or tweak</Badge>
          {/if}
          {#if isUploaded}
            <Badge variant="outline">Uploaded</Badge>
          {:else if isTweaked}
            <Badge variant="outline">Tweaked</Badge>
          {/if}
        </div>
        <button type="button"
          class="group relative block max-w-[420px] w-full overflow-hidden rounded-lg border border-border focus:outline-none focus:ring-2 focus:ring-ring"
          title="Click to enlarge" onclick={() => onLightbox(currentStoryboard)}>
          <img class="w-full transition-transform group-hover:scale-[1.02]" src={thumbUrl(currentStoryboard?.file_path, 640) ?? mediaUrl(currentStoryboard?.file_path)} alt="Storyboard" loading="lazy" />
          <span
            class="absolute right-2 top-2 flex items-center gap-1 rounded-md bg-black/60 px-2 py-1 text-xs text-white opacity-0 group-hover:opacity-100 transition-opacity">
            <Maximize2 class="size-3" />Enlarge
          </span>
        </button>
        {#if currentStoryboard.metadata_json?.tweak_instruction}
          <p class="text-xs text-muted-foreground">Last tweak: {currentStoryboard.metadata_json.tweak_instruction}</p>
        {/if}
        <div class="space-y-2 max-w-[540px]">
          <label class="block text-xs font-medium" for="tweak-sb-{s.id}">Tweak scene image (uses 1 picture call, keeps framing &amp; style)</label>
          <div class="flex flex-wrap gap-2">
            <input
              id="tweak-sb-{s.id}"
              bind:value={tweakInstr[s.id]}
              disabled={opBusy[`sb-${s.id}`]}
              placeholder="e.g. warmer sunset lighting, closer camera, move cup to left…"
              class="flex-1 min-w-[220px] rounded-md border border-input bg-background px-2.5 py-1.5 text-sm"
            />
            <Button
              size="sm"
              disabled={opBusy[`sb-${s.id}`] || !(tweakInstr[s.id] ?? '').trim()}
              onclick={async () => {
                const instruction = (tweakInstr[s.id] ?? '').trim();
                if (!instruction) return;
                tweakInstr[s.id] = '';
                await onTweakStoryboard?.(s, { instruction, edit_current: true, source_asset_id: currentStoryboard.id });
              }}>
              <Sparkles class="size-3 mr-1" />{opBusy[`sb-${s.id}`] ? 'Working…' : 'Tweak scene image'}
            </Button>
          </div>
          <div class="flex flex-wrap items-center gap-2">
            <Button variant="outline" size="sm"
              disabled={referenceInfo?.references_ready===false||opBusy[`sb-${s.id}`] || !(shots?.length)}
              onclick={() => onGenerateStoryboard(s)}>
              <Images class="size-3 mr-1" />{opBusy[`sb-${s.id}`] ? 'Generating…' : 'Regenerate fresh'}
            </Button>
            {#if onUploadStoryboard}
              <Button variant="outline" size="sm" disabled={opBusy[`sb-${s.id}`]} onclick={() => uploadInput?.click()}>
                <Upload class="size-3 mr-1" />Upload image
              </Button>
            {/if}
          </div>
          {#if !opBusy[`sb-${s.id}`] && (!(shots?.length) || referenceInfo?.references_ready === false)}
            <p class="text-xs text-muted-foreground">
              {!(shots?.length) ? 'Add or generate shots above before regenerating the scene image.' : 'Fix missing or excluded references above before regenerating.'}
            </p>
          {/if}
        </div>
        {#if (referenceInfo?.storyboards?.length ?? 0) > 1}
          {@const versions = referenceInfo?.storyboards ?? []}
          <div class="space-y-1.5">
            <div class="text-xs font-medium text-muted-foreground">Versions ({versions.length} · switching is free)</div>
            <div class="flex flex-wrap gap-2">
              {#each versions as v (v.id)}
                {@const isActive = v.id === currentStoryboard?.id}
                {@const isRejected = v.metadata_json?.consistency_review === 'rejected'}
                <button
                  type="button"
                  disabled={isActive || isRejected || opBusy[`sb-${s.id}`]}
                  title={isRejected ? 'Rejected version' : isActive ? 'Active scene image' : 'Use this version for video (free)'}
                  class="relative h-16 w-24 overflow-hidden rounded-md border text-left transition-all {isActive ? 'border-primary ring-2 ring-primary/40' : 'border-border hover:border-foreground/50'} {isRejected ? 'opacity-40 cursor-not-allowed' : ''}"
                  onclick={() => void onSelectStoryboard?.(s, v.id)}>
                  <img class="size-full object-cover" src={thumbUrl(v.file_path, 240) ?? mediaUrl(v.file_path)} alt={v.name} loading="lazy" />
                  {#if isActive}
                    <span class="absolute bottom-1 left-1 rounded bg-primary px-1.5 py-0.5 text-[10px] font-medium text-primary-foreground">Active</span>
                  {/if}
                </button>
              {/each}
            </div>
          </div>
        {/if}
      {:else if !usesReferences}
        <div class="flex flex-wrap items-center gap-2">
          <input
            bind:value={tweakInstr[s.id]}
            disabled={opBusy[`sb-${s.id}`]}
            placeholder="Optional visual note (e.g. wide golden-hour framing)…"
            class="flex-1 min-w-[200px] max-w-[360px] rounded-md border border-input bg-background px-2.5 py-1.5 text-sm"
          />
          <Button variant="default" size="sm"
            disabled={referenceInfo?.references_ready===false||opBusy[`sb-${s.id}`] || !(shots?.length)}
            onclick={async () => {
              const instruction = (tweakInstr[s.id] ?? '').trim();
              if (instruction) {
                tweakInstr[s.id] = '';
                await onTweakStoryboard?.(s, { instruction, edit_current: false });
              } else {
                onGenerateStoryboard(s);
              }
            }}>
            <Images class="size-3 mr-1" />{opBusy[`sb-${s.id}`] ? 'Generating…' : 'Generate scene image'}
          </Button>
          {#if onUploadStoryboard}
            <Button variant="outline" size="sm" disabled={opBusy[`sb-${s.id}`]} onclick={() => uploadInput?.click()}>
              <Upload class="size-3 mr-1" />Upload image
            </Button>
          {/if}
        </div>
        <p class="text-xs text-muted-foreground">Generate and review a scene opening image before rendering video so you can tweak framing cheaply without burning video credits.</p>
        {#if !opBusy[`sb-${s.id}`] && (!(shots?.length) || referenceInfo?.references_ready === false)}
          <p class="text-xs text-muted-foreground">
            {!(shots?.length) ? 'Add or generate shots above before generating the scene image.' : 'Fix missing or excluded references above before generating.'}
          </p>
        {/if}
      {:else}
        <p class="text-xs text-muted-foreground">Not needed: this scene's clips use its connected pictures. A storyboard is only used when Pictures is set to first frame under Video.</p>
      {/if}
    </div></details>{/if}
    {#if section('render').visible}{@const anyShotDirty = shots.some(shot => shotDirty(shot))}
      {@const renderBlockers = [
        ...(sceneDirty ? ['Unsaved scene edits'] : []),
        ...(anyShotDirty ? ['Unsaved shot edits'] : []),
        ...(spokenDirty ? ['Unsaved spoken script edits'] : []),
        ...(!shots.length ? ['No shots in this scene yet'] : []),
        ...(referenceInfo?.references_ready === false ? ['Missing or excluded scene references'] : []),
        ...(productionBlocked ? ['Video & sound checklist above needs attention'] : [])
      ]}
      <details
      class="border-t border-border pt-2"
      open={isOpen('render')}
      ontoggle={event=>remember('render',event)}
      data-stage="render"><summary class="min-h-11 cursor-pointer py-3 text-sm font-semibold">Video</summary><div class="space-y-3 pb-4"><ProductionControls
      scene={s.id}
      {characters}
      storyboardKey={currentStoryboard?.id ?? ''}
      onOpenStoryboard={() => openStage('storyboard')}
      onOpenReferences={() => openStage('references')}
      onOpenShots={() => openStage('shots')}
      onask={text =>
        window.dispatchEvent(
          new CustomEvent('videoflow-ask-assistant', { detail: { text } })
        )}
      bind:newVersion={productionNewVersion}
      onplan={(id,cost)=>{productionPlanId=id;productionQuote=cost}}
      onstate={state=>productionBlocked=state.blocking||state.loading}/>
      {#if renderError}
        <div role="alert" class="flex flex-wrap items-center justify-between gap-2 rounded-md border border-destructive/50 bg-destructive/5 px-3 py-2 text-xs text-destructive">
          <span>{renderError}</span>
          {#if onDismissRenderError}
            <Button type="button" size="sm" variant="ghost" onclick={onDismissRenderError}>Dismiss</Button>
          {/if}
        </div>
      {/if}
      <div class="flex flex-wrap gap-2"><Button
      disabled={productionBlocked ||
      referenceInfo?.references_ready === false ||
      !shots.length ||
      busy[`render-${s.id}`] ||
      sceneDirty ||
      spokenDirty ||
      anyShotDirty}
      onclick={() => {
        const request = {
          ...s,
          production_plan_id: productionPlanId,
          new_version: productionNewVersion,
          confirmed_calls: productionQuote.calls,
          confirmed_seconds: productionQuote.seconds,
          confirmed_storyboard_calls: productionQuote.storyboards
        };
        productionNewVersion = false;
        onRenderScene(request);
      }}>{busy[`render-${s.id}`]?'Preparing…':'Render video'}</Button><Button
      variant="outline"
      href={`/?view=edit&scene_id=${encodeURIComponent(s.id)}`}>Edit this scene's video</Button><Button
        variant="ghost" href="/render">All videos</Button><Button
      variant="ghost"
      href={`/library?tab=media&scene_id=${encodeURIComponent(s.id)}`}>Images</Button></div><p
        class="text-xs text-muted-foreground">Rendering uses credits. You'll see the cost above before anything is sent.</p>
      {#if videoOutputs.length > 1}
        <div class="space-y-1.5 rounded-md border border-border/70 bg-muted/20 p-2.5 text-xs">
          <div class="font-medium text-muted-foreground">Rendered takes ({videoOutputs.length} · switching is free)</div>
          <div class="flex flex-wrap gap-1.5">
            {#each videoOutputs as take, idx (take.id)}
              <Button
                type="button"
                size="sm"
                variant={take.selected ? 'default' : 'outline'}
                class="h-7 px-2 text-[11px]"
                disabled={take.selected}
                onclick={() => void onSelectTake?.(take.id)}
              >
                Take {videoOutputs.length - idx}{take.selected ? ' · Chosen' : ''}
              </Button>
            {/each}
          </div>
        </div>
      {/if}
      {#if renderBlockers.length && !busy[`render-${s.id}`]}
        <div class="space-y-1.5 rounded-md border border-border/70 bg-muted/20 p-2.5 text-xs">
          <p class="font-medium text-muted-foreground">Can't render yet:</p>
          <ul class="list-disc pl-4 space-y-1 text-muted-foreground">
            {#if sceneDirty}
              <li>Unsaved scene changes <button type="button" class="ml-1 underline text-foreground" onclick={() => onSave(s)}>Save scene</button></li>
            {/if}
            {#if anyShotDirty}
              <li>Unsaved shot changes <button type="button" class="ml-1 underline text-foreground" onclick={() => openStage('shots')}>Review &amp; save shots</button></li>
            {/if}
            {#if spokenDirty}
              <li>Unsaved spoken script changes above — click Save above before rendering.</li>
            {/if}
            {#if !shots.length}
              <li>No shots yet <button type="button" class="ml-1 underline text-foreground" onclick={() => openStage('shots')}>Open shots</button></li>
            {/if}
            {#if referenceInfo?.references_ready === false}
              <li>Scene references need attention <button type="button" class="ml-1 underline text-foreground" onclick={() => openStage('references')}>Open references</button></li>
            {/if}
            {#if productionBlocked}
              <li>Resolve the Video &amp; sound item above before rendering.</li>
            {/if}
          </ul>
        </div>
      {/if}
      </div></details>{/if}
  </div>
</div>
