<script lang="ts">
  import { errorMessage } from '../errors';
  import { onMount, onDestroy } from 'svelte';
  import { get, post, del, upload, mediaUrl, thumbUrl } from '$lib/api';
  import { runBackgroundOp } from '$lib/ops';
  import { typeLabel } from '$lib/library/catalog';
  import { subscribeJobs } from '$lib/sse';
  import { Button } from '$lib/components/ui/button';
  import { Textarea } from '$lib/components/ui/textarea';
  import { toast } from 'svelte-sonner';
  import {
    ArrowLeftRight,
    Check,
    Layers,
    LoaderCircle,
    MapPin,
    Plus,
    Sparkles,
    TriangleAlert,
    Upload
  } from '@lucide/svelte';
  import type { Asset, Character, SceneReferenceState } from '$lib/api-types';
  import SelfCheck from '$lib/selfcheck/SelfCheck.svelte';

  let {
    sceneId,
    scriptId = null,
    characters = [],
    onchanged,
    onstate
  }: {
    sceneId: string;
    scriptId?: string | null;
    characters?: Character[];
    onchanged?: () => void | Promise<void>;
    onstate?: (value: SceneReferenceState) => void;
  } = $props();

  const opScope = new AbortController();
  const isLocation = (a: Asset) => a.type === 'location' || a.type === 'background';

  let referenceState = $state<SceneReferenceState | null>(null),
    library: Asset[] = $state([]),
    error = $state(''),
    loading = $state(true),
    busy = $state(false),
    picker = $state(false),
    swapOpen = $state(false),
    genOpen = $state(false),
    bgName = $state(''),
    bgPrompt = $state(''),
    bgBusy = $state(false),
    bgDragOver = $state(false),
    uploadingRefId = $state(''),
    restoringId = $state(''),
    query = $state('');

  let alive = true,
    sequence = 0;
  onDestroy(() => {
    alive = false;
    sequence++;
    opScope.abort();
  });

  async function load() {
    const request = ++sequence;
    try {
      const [next, assets] = await Promise.all([
        get<SceneReferenceState>(`/scenes/${sceneId}/references`),
        get<Asset[]>('/assets')
      ]);
      if (!alive || request !== sequence) return;
      referenceState = next;
      onstate?.(next);
      library = assets;
      error = '';
    } catch (e) {
      if (alive && request === sequence) error = errorMessage(e);
    } finally {
      if (alive && request === sequence) loading = false;
    }
  }
  export async function reload() {
    await load();
  }

  onMount(() => {
    void load();
    const focus = () => {
      if (!busy && !bgBusy) void load();
    };
    window.addEventListener('focus', focus);
    const unsubscribe = subscribeJobs(e => {
      if (!busy && !bgBusy && (!e.scene_id || e.scene_id === sceneId)) void load();
    });
    return () => {
      window.removeEventListener('focus', focus);
      unsubscribe();
    };
  });

  const selected = $derived(new Set<string>(referenceState?.asset_ids ?? []));
  const activeLocations = $derived((referenceState?.references ?? []).filter(isLocation));
  const activeLocation = $derived(activeLocations[0] ?? null);
  const libraryLocations = $derived(
    library.filter(a => isLocation(a) && a.metadata_json?.consistency_review !== 'rejected')
  );
  const candidates = $derived(
    library.filter(
      a =>
        ['prop', 'location', 'background'].includes(a.type) &&
        !selected.has(a.id) &&
        a.metadata_json?.consistency_review !== 'rejected' &&
        [a.name, a.description].join(' ').toLowerCase().includes(query.trim().toLowerCase())
    )
  );
  const board = $derived(
    referenceState?.storyboards?.find(a => a.metadata_json?.consistency_review !== 'rejected')
  );
  const group = (asset: Asset) => asset.metadata_json?.variant_group_id ?? asset.id;
  const replacement = (asset: Asset) => {
    if (isLocation(asset) && activeLocation && activeLocation.id !== asset.id) {
      return activeLocation.id;
    }
    return referenceState?.references?.find(a => selected.has(a.id) && group(a) === group(asset))?.id;
  };

  async function change(id: string, attach: boolean, replace?: string) {
    if (busy || !referenceState) return;
    busy = true;
    error = '';
    try {
      const body = { expected_updated_at: referenceState.updated_at, replace_asset_id: replace ?? '' };
      const next = attach
        ? await post<SceneReferenceState>(`/scenes/${sceneId}/references/${id}`, body)
        : await del<SceneReferenceState>(`/scenes/${sceneId}/references/${id}`, body);
      if (!alive) return;
      referenceState = next;
      onstate?.(next);
      await onchanged?.();
    } catch (e) {
      if (alive) {
        error = errorMessage(e);
        await load();
        error = errorMessage(e);
      }
    } finally {
      if (alive) busy = false;
    }
  }

  async function restoreAsset(asset: Asset) {
    if (busy || restoringId) return;
    restoringId = asset.id;
    error = '';
    try {
      await post(`/assets/${encodeURIComponent(asset.id)}/review`, {
        approved: true,
        expected_updated_at: asset.updated_at
      });
      await load();
      await onchanged?.();
      toast.success(`Restored “${asset.name}”.`);
    } catch (e) {
      if (alive) error = errorMessage(e);
    } finally {
      if (alive) restoringId = '';
    }
  }

  async function selectBackground(loc: Asset) {
    await change(loc.id, true, activeLocation && activeLocation.id !== loc.id ? activeLocation.id : undefined);
    if (alive && !error) swapOpen = false;
  }

  async function applyBackgroundToAll() {
    if (!activeLocation || busy || bgBusy) return;
    bgBusy = true;
    try {
      const body = scriptId
        ? { asset_id: activeLocation.id, script_id: scriptId, replace_existing: true }
        : { asset_id: activeLocation.id, all_scenes: true, replace_existing: true };
      const r = await post<{ updated_scene_ids: string[] }>('/scenes/batch-background', body);
      toast.success(
        `Applied “${activeLocation.name}” to ${r.updated_scene_ids.length} ${r.updated_scene_ids.length === 1 ? 'scene' : 'scenes'}.`
      );
      await load();
      await onchanged?.();
    } catch (e) {
      toast.error(errorMessage(e));
    } finally {
      if (alive) bgBusy = false;
    }
  }

  async function uploadBackgroundFile(e: Event) {
    const input = e.currentTarget as HTMLInputElement;
    const file = input.files?.[0];
    input.value = '';
    if (!file || busy || bgBusy || !referenceState) return;
    bgBusy = true;
    try {
      const form = new FormData();
      form.append('file', file);
      form.append('type', 'location');
      const created = await upload<Asset>('/assets/upload', form);
      await change(created.id, true, activeLocation?.id);
      await load();
      toast.success(`Background “${created.name}” uploaded and applied.`);
    } catch (err) {
      toast.error(errorMessage(err));
    } finally {
      if (alive) bgBusy = false;
    }
  }

  async function handleBackgroundDrop(e: DragEvent) {
    bgDragOver = false;
    const file = e.dataTransfer?.files?.[0];
    if (!file || !file.type.startsWith('image/') || busy || bgBusy || !referenceState) return;
    e.preventDefault();
    bgBusy = true;
    try {
      const form = new FormData();
      form.append('file', file);
      form.append('type', 'location');
      const created = await upload<Asset>('/assets/upload', form);
      await change(created.id, true, activeLocation?.id);
      await load();
      toast.success(`Background “${created.name}” uploaded and applied.`);
    } catch (err) {
      toast.error(errorMessage(err));
    } finally {
      if (alive) bgBusy = false;
    }
  }

  async function uploadReplacementForReference(asset: Asset, e: Event) {
    const input = e.currentTarget as HTMLInputElement;
    const file = input.files?.[0];
    input.value = '';
    if (!file || busy || uploadingRefId || !referenceState) return;
    uploadingRefId = asset.id;
    try {
      const form = new FormData();
      form.append('file', file);
      if (asset.type === 'character_reference' && asset.character_id) {
        form.append('character_id', asset.character_id);
        const created = await upload<Asset>('/assets/upload', form);
        toast.success(`Updated reference photo “${created.name}”.`);
      } else {
        form.append('type', asset.type || 'prop');
        const created = await upload<Asset>('/assets/upload', form);
        await change(created.id, true, asset.id);
        toast.success(`Replaced with “${created.name}”.`);
      }
      await load();
      await onchanged?.();
    } catch (err) {
      toast.error(errorMessage(err));
    } finally {
      if (alive) uploadingRefId = '';
    }
  }

  async function generateBackground(e: Event) {
    e.preventDefault();
    if (!bgPrompt.trim() || busy || bgBusy) return;
    bgBusy = true;
    try {
      await runBackgroundOp(
        '/assets/generate',
        {
          name: bgName.trim() || 'Scene background',
          prompt: bgPrompt.trim(),
          type: 'location',
          scene_id: sceneId,
          replace_locations: true
        },
        {
          signal: opScope.signal,
          label: 'Background generation',
          onDone: async () => {
            if (!alive) return;
            bgBusy = false;
            genOpen = false;
            bgName = '';
            bgPrompt = '';
            await load();
            await onchanged?.();
            toast.success('New background generated and applied to this scene.');
          },
          onFail: op => {
            if (!alive) return;
            bgBusy = false;
            toast.error(op.error ?? 'Could not generate background.');
          }
        }
      );
    } catch (err) {
      if (alive) bgBusy = false;
      toast.error(errorMessage(err));
    }
  }

  async function updateScenePhoto() {
    if (busy || bgBusy) return;
    bgBusy = true;
    try {
      await runBackgroundOp(
        `/scenes/${sceneId}/storyboard`,
        undefined,
        {
          signal: opScope.signal,
          label: 'Scene photo',
          onDone: async () => {
            if (!alive) return;
            bgBusy = false;
            await load();
            await onchanged?.();
          },
          onFail: op => {
            if (!alive) return;
            bgBusy = false;
            toast.error(op.error ?? 'Could not update scene photo.');
          }
        }
      );
    } catch (err) {
      if (alive) bgBusy = false;
      toast.error(errorMessage(err));
    }
  }
</script>

<details class="mt-5 border-t border-border" open>
  <summary class="min-h-11 cursor-pointer py-3 text-sm font-semibold">
    Scene references
    {#if referenceState?.references?.length}
      <span class="ml-2 font-normal text-muted-foreground">{referenceState.references.length}</span>
    {/if}
  </summary>

  <section aria-label="Scene reference workspace" class="space-y-4 pb-4 text-sm">
    {#if loading}
      <p class="text-muted-foreground" role="status">Loading scene references…</p>
    {/if}
    {#if error}
      <div role="alert">
        <p class="break-words text-destructive">{error}</p>
        <Button variant="outline" size="sm" disabled={busy || bgBusy} onclick={load}>Reload references</Button>
      </div>
    {/if}

    {#if referenceState}
      <!-- First-class Background / Location control card -->
      <!-- svelte-ignore a11y_no_static_element_interactions -->
      <div
        class="rounded-lg border p-3 space-y-3 transition-colors {bgDragOver ? 'border-primary bg-primary/5' : 'border-border bg-muted/20'}"
        ondragover={e => {
          if (e.dataTransfer?.types?.includes('Files')) {
            e.preventDefault();
            bgDragOver = true;
          }
        }}
        ondragleave={() => (bgDragOver = false)}
        ondrop={handleBackgroundDrop}
      >
        <div class="flex flex-wrap items-center justify-between gap-2">
          <div class="flex items-center gap-1.5 text-xs font-semibold uppercase tracking-wide text-muted-foreground">
            <MapPin class="size-3.5" />Background / Location
          </div>
          <a class="text-xs underline underline-offset-4 text-muted-foreground" href="/library?tab=locations">
            Manage all backgrounds
          </a>
        </div>

        {#if activeLocation}
          <div class="flex flex-wrap items-center gap-3">
            <img
              class="h-16 w-24 shrink-0 rounded-md border border-border object-cover"
              src={thumbUrl(activeLocation.file_path, 240) ?? mediaUrl(activeLocation.file_path) ?? ''}
              alt={activeLocation.name}
            />
            <div class="min-w-0 flex-1 basis-44">
              <p class="truncate font-medium">{activeLocation.name}</p>
              <p class="line-clamp-2 text-xs text-muted-foreground">
                {activeLocation.description || 'Active background for this scene'}
              </p>
            </div>
            {#if selected.has(activeLocation.id)}
              <Button
                variant="ghost"
                size="sm"
                disabled={busy || bgBusy}
                onclick={() => change(activeLocation.id, false)}
              >
                Remove
              </Button>
            {/if}
          </div>
        {:else}
          <p class="text-xs text-muted-foreground">
            No background selected yet. Choose from Library, upload your own photo, or generate one.
          </p>
        {/if}

        <div class="flex flex-wrap items-center gap-2">
          <Button
            variant="outline"
            size="sm"
            disabled={busy || bgBusy}
            aria-expanded={swapOpen}
            onclick={() => (swapOpen = !swapOpen)}
          >
            <ArrowLeftRight class="mr-1 size-3" />
            {activeLocation ? 'Swap background' : 'Choose background'}
          </Button>

          {#if activeLocation}
            <Button variant="outline" size="sm" disabled={busy || bgBusy} onclick={applyBackgroundToAll}>
              {#if bgBusy}
                <LoaderCircle class="mr-1 size-3 animate-spin" />
              {:else}
                <Layers class="mr-1 size-3" />
              {/if}
              Apply to all scenes
            </Button>
          {/if}

          <label
            class="inline-flex h-8 cursor-pointer items-center gap-1.5 rounded-md border border-input bg-background px-3 text-xs font-medium hover:bg-accent {busy || bgBusy ? 'pointer-events-none opacity-50' : ''}"
          >
            <Upload class="size-3" />Upload photo
            <input
              type="file"
              accept="image/*"
              class="sr-only"
              disabled={busy || bgBusy}
              onchange={uploadBackgroundFile}
            />
          </label>

          <Button
            variant="ghost"
            size="sm"
            disabled={busy || bgBusy}
            aria-expanded={genOpen}
            onclick={() => (genOpen = !genOpen)}
          >
            <Sparkles class="mr-1 size-3" />Generate new
          </Button>
        </div>

        {#if swapOpen}
          <div class="border-t border-border pt-3 space-y-2">
            {#if libraryLocations.length}
              <div class="grid max-h-60 grid-cols-2 gap-2 overflow-y-auto sm:grid-cols-3">
                {#each libraryLocations as loc (loc.id)}
                  {@const isCurrent = activeLocation?.id === loc.id}
                  <button
                    type="button"
                    disabled={busy || bgBusy || isCurrent}
                    onclick={() => selectBackground(loc)}
                    class="group overflow-hidden rounded-md border text-left transition {isCurrent
                      ? 'border-primary ring-1 ring-primary'
                      : 'border-border hover:border-foreground/50'}"
                  >
                    <img
                      class="aspect-video w-full object-cover"
                      src={thumbUrl(loc.file_path, 320) ?? mediaUrl(loc.file_path) ?? ''}
                      alt={loc.name}
                    />
                    <div class="p-1.5">
                      <p class="truncate text-xs font-medium">{loc.name}</p>
                      <p class="text-[11px] text-muted-foreground">
                        {isCurrent ? 'Current background' : activeLocation ? 'Click to swap' : 'Click to use'}
                      </p>
                    </div>
                  </button>
                {/each}
              </div>
            {:else}
              <p class="text-xs text-muted-foreground">
                No backgrounds in the Library yet. Upload a photo or click Generate new above.
              </p>
            {/if}
          </div>
        {/if}

        {#if genOpen}
          <form class="space-y-2 border-t border-border pt-3" onsubmit={generateBackground}>
            <input
              bind:value={bgName}
              disabled={busy || bgBusy}
              placeholder="Background name (e.g. Cozy kitchen)"
              class="w-full rounded-md border border-input bg-background px-3 py-1.5 text-xs"
            />
            <Textarea
              bind:value={bgPrompt}
              rows={2}
              disabled={busy || bgBusy}
              placeholder="Describe the setting (lighting, props, atmosphere, no people)…"
              class="text-xs"
            />
            <div class="flex justify-end gap-2">
              <Button type="button" variant="ghost" size="sm" disabled={bgBusy} onclick={() => (genOpen = false)}>
                Cancel
              </Button>
              <Button type="submit" size="sm" disabled={bgBusy || !bgPrompt.trim()}>
                {bgBusy ? 'Generating…' : 'Generate & apply'}
              </Button>
            </div>
          </form>
        {/if}
      </div>

      <p class="max-w-prose text-xs leading-relaxed text-muted-foreground">
        Shared from your project Library. Characters follow this scene’s cast; backgrounds and props are selected here. Images are usable once saved unless excluded.
      </p>

      {#if referenceState.missing_character_ids?.length}
        <p role="status" class="text-xs">
          Add reference images for
          {#each referenceState.missing_character_ids as id, i}
            {#if i}, {/if}
            <a class="underline underline-offset-4" href={`/characters/${encodeURIComponent(id)}`}>
              {characters.find(c => c.id === id)?.name ?? 'this character'}
            </a>
          {/each}.
        </p>
      {/if}

      {#if referenceState.reference_block_reason === 'too_many_references'}
        <div role="alert" class="rounded-md border border-amber-500/50 bg-amber-500/10 p-2.5 text-xs text-amber-800 dark:text-amber-200">
          This scene has {referenceState.references?.length ?? 0} references, above the {referenceState.reference_limit ?? 8}-image limit. Remove extra props or uncast extras below before rendering video.
        </div>
      {:else if referenceState.reference_block_reason === 'excluded_references'}
        <div role="alert" class="rounded-md border border-amber-500/50 bg-amber-500/10 p-2.5 text-xs text-amber-800 dark:text-amber-200">
          One or more references are excluded. Click <b>Allow reuse</b> on any excluded card below, replace it, or remove it.
        </div>
      {/if}

      {#if referenceState.missing_asset_ids?.length}
        <div role="alert" class="text-xs">
          <p>
            Some saved references are unavailable. Remove missing scene references or repair the character’s images in Library.
          </p>
          {#each referenceState.missing_asset_ids as id}
            {#if selected.has(id)}
              <Button variant="ghost" size="sm" disabled={busy} onclick={() => change(id, false)}>
                Remove missing reference
              </Button>
            {/if}
          {/each}
        </div>
      {/if}

      {#if referenceState.references?.length}
        <ul class="grid grid-cols-1 gap-2.5 sm:grid-cols-2">
          {#each referenceState.references as asset (asset.id)}
            {@const approved = asset.metadata_json?.consistency_review !== 'rejected'}
            {@const isPortrait = asset.type === 'character_reference'}
            <li class="flex flex-col gap-2.5 rounded-lg border border-border bg-card/60 p-3">
              <div class="flex items-start gap-3">
                <a
                  class="flex min-w-0 flex-1 items-start gap-3 group"
                  href={`/library?tab=media&asset_id=${encodeURIComponent(asset.id)}&scene_id=${encodeURIComponent(sceneId)}`}
                >
                  <img
                    class="size-16 shrink-0 rounded-md border border-border object-cover {isPortrait ? 'object-top' : 'object-center'}"
                    src={thumbUrl(asset.file_path, 240) ?? mediaUrl(asset.file_path) ?? ''}
                    alt={asset.name}
                    loading="lazy"
                  />
                  <div class="min-w-0 flex-1">
                    <p class="truncate text-sm font-medium group-hover:underline">{asset.name}</p>
                    <p class="text-xs text-muted-foreground">{typeLabel(asset.type)}</p>
                    <p class="mt-0.5 text-[11px] text-muted-foreground">{approved ? 'Ready' : 'Excluded'} · {selected.has(asset.id) ? 'Scene pick' : 'From cast'}</p>
                  </div>
                </a>
              </div>
              <div class="flex flex-wrap items-center gap-1.5">
                <label class="inline-flex h-7 cursor-pointer items-center gap-1 rounded-md border border-input bg-background px-2 text-xs hover:bg-accent {busy || uploadingRefId ? 'pointer-events-none opacity-50' : ''}">
                  <Upload class="size-3" />{uploadingRefId === asset.id ? 'Uploading…' : isPortrait ? 'Upload photo' : 'Replace'}
                  <input
                    type="file"
                    accept="image/*"
                    class="sr-only"
                    disabled={busy || !!uploadingRefId}
                    onchange={e => uploadReplacementForReference(asset, e)}
                  />
                </label>
                {#if !approved}
                  <Button
                    variant="outline"
                    size="sm"
                    class="h-7 px-2 text-xs"
                    disabled={busy || !!restoringId}
                    onclick={() => restoreAsset(asset)}
                  >
                    {restoringId === asset.id ? 'Restoring…' : 'Allow reuse'}
                  </Button>
                {/if}
                {#if isLocation(asset)}
                  <Button variant="outline" size="sm" class="h-7 px-2 text-xs" disabled={busy} onclick={() => (swapOpen = true)}>
                    <ArrowLeftRight class="mr-1 size-3" />Swap
                  </Button>
                {/if}
                {#if selected.has(asset.id)}
                  <Button
                    variant="ghost"
                    size="sm"
                    class="ml-auto h-7 px-2 text-xs text-muted-foreground hover:text-destructive"
                    disabled={busy}
                    onclick={() => change(asset.id, false)}
                    aria-label={`Remove ${asset.name} from scene`}
                  >
                    Remove
                  </Button>
                {/if}
              </div>
              {#if Object.keys(asset.metadata_json?.locked_traits ?? {}).length}
                <p class="text-xs text-muted-foreground">
                  Locked:
                  {Object.entries(asset.metadata_json?.locked_traits ?? {})
                    .map(([key, value]) => `${key}: ${value}`)
                    .join(' · ')}
                </p>
              {/if}
              {#if asset.type === 'character_reference'}
                <SelfCheck
                  kind="character_sheet"
                  id={asset.id}
                  record={asset.metadata_json}
                  compact
                  onchange={load}
                />
              {/if}
            </li>
          {/each}
        </ul>
      {:else if !loading}
        <p class="text-xs text-muted-foreground">No references selected yet.</p>
      {/if}

      <div class="flex flex-wrap items-center gap-2">
        <Button
          variant="outline"
          size="sm"
          disabled={busy}
          aria-expanded={picker}
          onclick={() => (picker = !picker)}
        >
          <Plus class="mr-1 size-3" />Choose props &amp; assets
        </Button>
        <Button variant="ghost" size="sm" href={`/library?tab=media&scene_id=${encodeURIComponent(sceneId)}`}>
          View all scene media
        </Button>
      </div>

      {#if picker}
        <div class="space-y-2 border-t border-border pt-3">
          <label for={`reference-search-${sceneId}`} class="block text-xs font-medium">
            Find a prop or background
          </label>
          <input
            id={`reference-search-${sceneId}`}
            class="w-full rounded-md border border-input bg-background px-3 py-2"
            placeholder="Search project Library…"
            bind:value={query}
          />
          <ul class="max-h-64 divide-y divide-border overflow-y-auto">
            {#each candidates as asset (asset.id)}
              <li class="flex items-center justify-between gap-3 py-2">
                <span class="min-w-0 break-words">
                  {asset.name}
                  <span class="block text-xs text-muted-foreground">{typeLabel(asset.type)} · Available</span>
                </span>
                <Button
                  variant="outline"
                  size="sm"
                  disabled={busy}
                  onclick={() => change(asset.id, true, replacement(asset))}
                  aria-label={`${replacement(asset) ? 'Replace with' : 'Use'} ${asset.name} in scene`}
                >
                  {replacement(asset) ? 'Replace in scene' : 'Use in scene'}
                </Button>
              </li>
            {:else}
              <li class="py-3 text-xs text-muted-foreground">
                No matching unused props or backgrounds. Upload or generate one in Library or below.
              </li>
            {/each}
          </ul>
        </div>
      {/if}

      {#if referenceState.storyboards?.length}
        <div class="flex flex-wrap items-center gap-2 text-xs text-muted-foreground" role="status">
          {#if referenceState.storyboard_ready}
            <Check class="size-4 shrink-0" />
            <span>Scene photo matches the current references.</span>
            <a
              class="underline underline-offset-4"
              href={`/library?tab=media&asset_id=${encodeURIComponent(referenceState.active_storyboard_id)}&scene_id=${encodeURIComponent(sceneId)}`}
            >
              View scene photo
            </a>
          {:else}
            <TriangleAlert class="size-4 shrink-0" />
            <span>
              {board
                ? 'This scene changed since its scene photo was made.'
                : 'A scene photo is made before video rendering.'}
            </span>
            <Button variant="outline" size="sm" disabled={busy || bgBusy} onclick={updateScenePhoto}>
              Update scene photo
            </Button>
          {/if}
        </div>
      {/if}

      {#if referenceState.storyboard_ready && referenceState.active_storyboard_id}
        {@const active = referenceState.storyboards?.find(a => a.id === referenceState?.active_storyboard_id)}
        <SelfCheck
          kind="scene_picture"
          id={referenceState.active_storyboard_id}
          record={active?.metadata_json}
          onchange={load}
        />
      {/if}
    {/if}
  </section>
</details>
