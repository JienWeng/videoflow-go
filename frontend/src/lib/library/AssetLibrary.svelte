<script lang="ts">
  import { errorMessage } from '$lib/errors';
  import StyleReference from '$lib/brief/StyleReference.svelte';
  let { embedded = false, oncounts }: { embedded?: boolean; oncounts?: (counts: { characters?: number; media?: number; locations?: number }) => void } =
    $props();
  import { nodeTools } from '$lib/canvas/tools';
  import LibraryPreview from './LibraryPreview.svelte';
  import AssetDetailDialog from './AssetDetailDialog.svelte';
  import AssetUploadDialog from './AssetUploadDialog.svelte';
  import { needsAttention, readSelfCheck, selfCheckBadge } from '$lib/selfcheck/selfcheck';
  import { parseDescription } from '$lib/assets/description';
  import { mediaKind, typeLabel, assetReadiness, latestAssetVersions } from './catalog';
  import * as DropdownMenu from '$lib/components/ui/dropdown-menu';
  import { Ellipsis, LayoutGrid, List } from '@lucide/svelte';
  import type { Asset, AssetUsage, Character, Scene, StyleGuide } from '$lib/api-types';
  let readinessFilter = $state(''),
    latestOnly = $state(false);
  let kindFilter = $state(''),
    view = $state<'grid' | 'list'>('grid'),
    refreshing = $state(false);
  async function retryMedia() {
    refreshing = true;
    try {
      await refresh();
      error = '';
    } catch (e) {
      error = errorMessage(e);
    } finally {
      refreshing = false;
    }
  }
  let identityTraits: { name: string; value: string }[] = $state([]);
  let identityBusy = $state(false);
  const editableTypes = ['location', 'prop', 'character_reference', 'other'];
  const normalizeEditableType = (t: string | null | undefined) => (t === 'background' ? 'location' : t || 'other');
  let assetNameDraft = $state(''),
    assetDescriptionDraft = $state(''),
    assetTypeDraft = $state('other');
  function assetDetailsDirty() {
    return (
      !!detail &&
      (assetNameDraft !== detail.name ||
        assetDescriptionDraft !== (detail.description ?? '') ||
        (editableTypes.includes(normalizeEditableType(detail.type)) &&
          assetTypeDraft !== normalizeEditableType(detail.type)) ||
        JSON.stringify(identityTraits) !==
          JSON.stringify(
            Object.entries(detail.metadata_json?.locked_traits ?? {}).map(([name, value]) => ({
              name,
              value: String(value)
            }))
          ))
    );
  }
  let reviewBusy = $state(false);
  let replaceBusy = $state(false);
  let tweakBusy = $state(false);
  let reviewScene = $state('');
  let regenerateTarget = $state<Asset | null>(null),
    regenerating = $state('');
  const versionGroup = (asset: Asset) => asset.metadata_json?.variant_group_id ?? asset.id;
  async function regenerateAsset() {
    const source = regenerateTarget;
    if (!source || regenerating) return;
    regenerateTarget = null;
    regenerating = source.id;
    try {
      await runBackgroundOp(
        `/assets/${source.id}/regenerate`,
        { expected_updated_at: source.updated_at },
        {
          label: 'Asset version',
          onDone: async op => {
            if (!usageAlive) return;
            regenerating = '';
            await refresh();
            if (!usageAlive) return;
            const next = assets.find(a => op.result_json?.asset_ids?.includes(a.id));
            if (next && detail?.id === source.id) openDetail(next);
            toast.success('New version saved and ready to use.');
          },
          onFail: () => {
            if (usageAlive) regenerating = '';
          }
        }
      );
    } catch (e) {
      if (usageAlive) {
        regenerating = '';
        toast.error(errorMessage(e));
      }
    }
  }
  function requestRegeneration(asset: Asset) {
    if (detail && assetDetailsDirty()) {
      toast.error('Save asset details before generating a version.');
      return;
    }
    regenerateTarget = asset;
  }
  let libraryScenes: Scene[] = $state([]),
    usage: Record<string, AssetUsage> = $state({}),
    usageError: Record<string, string> = $state({});
  let usageAlive = true;
  onDestroy(() => (usageAlive = false));
  async function loadUsage(id: string) {
    try {
      const result = await get<AssetUsage | null>(`/assets/${id}/usage`);
      if (!usageAlive) return;
      if (!Array.isArray(result?.uses)) throw Error('Usage information is unavailable. Reload before deleting.');
      usage[id] = result;
      usageError[id] = '';
    } catch (e) {
      if (usageAlive) usageError[id] = errorMessage(e);
    }
  }
  function prepareDelete(asset: Asset) {
    deleteTarget = asset;
    void loadUsage(asset.id);
  }
  function clearSceneFilter() {
    reviewScene = '';
    const url = new URL(page.url);
    url.searchParams.delete('scene_id');
    replaceState(url, { ...page.state });
  }

  async function reviewReference(approved: boolean) {
    if (!detail) return;
    reviewBusy = true;
    try {
      const updated = await post<Asset>(`/assets/${detail.id}/review`, { approved, expected_updated_at: detail.updated_at });
      assets = assets.map(a => (a.id === updated.id ? updated : a));
      detail = updated;
      toast.success(approved ? 'Image available for reuse' : 'Image excluded from generation');
    } catch (e) {
      toast.error(errorMessage(e));
    } finally {
      reviewBusy = false;
    }
  }

  async function replaceImage(asset: Asset, file: File) {
    if (replaceBusy || tweakBusy) return;
    const problem = uploadProblem([file]);
    if (problem) {
      toast.error(problem);
      return;
    }
    replaceBusy = true;
    try {
      const form = new FormData();
      form.append('file', file);
      const updated = await upload<Asset>(`/assets/${encodeURIComponent(asset.id)}/replace-file`, form);
      assets = assets.map(a => (a.id === updated.id ? updated : a));
      if (detail?.id === updated.id) detail = updated;
      toast.success('Image replaced everywhere this asset is used.');
      await refresh();
    } catch (e) {
      toast.error(errorMessage(e));
    } finally {
      replaceBusy = false;
    }
  }

  async function tweakImage(asset: Asset, instruction: string): Promise<boolean> {
    if (replaceBusy || tweakBusy || !instruction.trim()) return false;
    tweakBusy = true;
    try {
      const updated = await post<Asset>(`/assets/${encodeURIComponent(asset.id)}/tweak`, {
        instruction: instruction.trim()
      });
      assets = assets.map(a => (a.id === updated.id ? updated : a));
      if (detail?.id === updated.id) detail = updated;
      toast.success('Image tweaked in place.');
      await refresh();
      return true;
    } catch (e) {
      toast.error(errorMessage(e));
      return false;
    } finally {
      tweakBusy = false;
    }
  }

  function closeDetail() {
    if (identityBusy || reviewBusy || replaceBusy || tweakBusy) return;
    if (detail && assetDetailsDirty() && !window.confirm('Discard unsaved identity changes?')) return;
    detail = null;
  }
  function openDetail(asset: Asset) {
    if (detail && detail.id !== asset.id && assetDetailsDirty() && !window.confirm('Discard unsaved identity changes?'))
      return;
    if (detail?.id !== asset.id) detailedView = false;
    detail = asset;
    assetNameDraft = asset.name;
    assetDescriptionDraft = asset.description ?? '';
    assetTypeDraft = normalizeEditableType(asset.type);
    void loadUsage(asset.id);
    identityTraits = Object.entries(asset.metadata_json?.locked_traits ?? {}).map(([name, value]) => ({
      name,
      value: String(value)
    }));
  }
  async function saveIdentity() {
    if (!detail) return;
    identityBusy = true;
    try {
      const traits: Record<string, string> = {};
      for (const row of identityTraits) {
        if (!row.name.trim() || !row.value.trim()) throw new Error('Each identity trait needs a name and value');
        if (traits[row.name.trim()]) throw new Error('Trait names must be unique');
        traits[row.name.trim()] = row.value.trim();
      }
      const includeType =
        editableTypes.includes(normalizeEditableType(detail.type)) && editableTypes.includes(assetTypeDraft);
      const updated = await patch<Asset>(`/assets/${detail.id}`, {
        expected_updated_at: detail.updated_at,
        name: assetNameDraft,
        description: assetDescriptionDraft,
        ...(includeType ? { type: assetTypeDraft } : {}),
        locked_traits: traits
      });
      assets = assets.map(a => (a.id === updated.id ? updated : a));
      detail = updated;
      assetNameDraft = updated.name;
      assetDescriptionDraft = updated.description ?? '';
      assetTypeDraft = normalizeEditableType(updated.type);
      identityTraits = Object.entries(updated.metadata_json?.locked_traits ?? {}).map(([name, value]) => ({
        name,
        value: String(value)
      }));
      toast.success('Asset details saved');
    } catch (e) {
      toast.error(errorMessage(e));
    } finally {
      identityBusy = false;
    }
  }

  import { protectDraft } from '$lib/protect-draft';
  import { uploadProblem } from '$lib/upload-limits';
  import { onMount, onDestroy } from 'svelte';
  import { replaceState } from '$app/navigation';
  import { page } from '$app/state';
  import { get, post, put, patch, del, upload, mediaUrl, isImage, isVideo, isAudio } from '$lib/api';
  import { runBackgroundOp } from '$lib/ops';
  import { Button } from '$lib/components/ui/button';
  import { Badge } from '$lib/components/ui/badge';
  import { Card, CardContent } from '$lib/components/ui/card';
  import { Skeleton } from '$lib/components/ui/skeleton';
  import * as Dialog from '$lib/components/ui/dialog';
  import { Input } from '$lib/components/ui/input';
  import { Label } from '$lib/components/ui/label';
  import { Textarea } from '$lib/components/ui/textarea';
  import { toast } from 'svelte-sonner';
  import { Upload, Wand2, Trash2, Sparkles } from '@lucide/svelte';

  let assets: Asset[] = $state([]);
  let characters: Character[] = $state([]);
  let error = $state('');
  let busy = $state(false);
  let search = $state('');
  let loaded = $state(false);

  // canonical asset vocabulary — fetched from the backend so the upload dropdown
  // and the type filter never drift from the AssetType enum. Falls back to the
  // known set if the endpoint is unavailable.
  let canonicalTypes: string[] = $state([
    'location',
    'prop',
    'character_reference',
    'storyboard',
    'video',
    'effect',
    'tool',
    'other'
  ]);

  // --- filter + sort ---
  let typeFilter = $state(''); // '' = all
  let sortBy = $state('newest'); // newest | oldest | name | type

  // --- Project style guide ---
  let styleBaseline = JSON.stringify({ style_prompt: '', palette: '', lighting: '', audience: '', tone: '' });
  export function hasDraft() {
    return (
      !!(createOpen && (files?.length || assetType || characterId)) ||
      (!!styleBaseline && JSON.stringify(styleForm) !== styleBaseline) ||
      !!(detail && assetDetailsDirty())
    );
  }
  protectDraft(() => hasDraft() && !createOpen);
  let style = $state<StyleGuide | null>(null);
  let styleLoaded = $state(false);
  let styleEditing = $state(false); // "Create manually" with no row yet
  let styleBusy = $state('');
  let styleSource = $state<Asset | null>(null);
  function deriveStyleFrom(asset: Asset) {
    styleSource = asset;
    reingestOpen = true;
  }
  let styleForm = $state({ style_prompt: '', palette: '', lighting: '', audience: '', tone: '' });
  let reingestOpen = $state(false);
  let deleteTarget = $state<Asset | null>(null);

  // --- lightbox / detail ---
  let detail = $state<Asset | null>(null);
  let detailedView = $state(false);

  // --- describe with AI ---
  let describeTarget = $state<Asset | null>(null);
  let describeText = $state('');
  let describeBusy = $state(false);

  async function loadTypes() {
    try {
      const r = await get<{ types?: string[] } | null>('/assets/types');
      if (Array.isArray(r?.types) && r.types.length) canonicalTypes = r.types;
    } catch {
      /* keep the built-in fallback */
    }
  }

  function seedStyleForm(s: Partial<StyleGuide> | null) {
    styleForm = {
      style_prompt: s?.style_prompt ?? '',
      palette: s?.palette ?? '',
      lighting: s?.lighting ?? '',
      audience: s?.audience ?? '',
      tone: s?.tone ?? ''
    };
    styleBaseline = JSON.stringify(styleForm);
  }

  async function loadStyle() {
    try {
      style = await get<StyleGuide | null>('/style');
      if (style) seedStyleForm(style);
    } catch (e) {
      toast.error(errorMessage(e));
    } finally {
      styleLoaded = true;
    }
  }

  function ingestStyle() {
    styleSource = null;
    reingestOpen = true;
  }

  async function saveStyle() {
    styleBusy = 'save';
    try {
      style = await patch<StyleGuide>('/style', styleForm);
      styleBaseline = JSON.stringify(styleForm);
      styleEditing = false;
      toast.success('Style saved.');
    } catch (e) {
      toast.error(errorMessage(e));
    } finally {
      styleBusy = '';
    }
  }

  async function confirmDeleteAsset(force = false) {
    const a = deleteTarget;
    if (!a) return;
    busy = true;
    try {
      const r = await del<{ detached_from?: number }>(`/assets/${encodeURIComponent(a.id)}${force ? '?force=1' : ''}`);
      deleteTarget = null;
      if (detail?.id === a.id) detail = null;
      toast.success(
        r.detached_from
          ? `Asset deleted (detached from ${r.detached_from} place${r.detached_from === 1 ? '' : 's'}).`
          : 'Asset deleted.'
      );
      await Promise.all([refresh(), loadStyle()]);
    } catch (e) {
      toast.error(errorMessage(e));
    } finally {
      busy = false;
    }
  }

  // ---- describe with AI (structures uploader-provided text into metadata) ----
  function openDescribe(asset: Asset) {
    describeTarget = asset;
    describeText = asset.description ?? '';
  }

  async function runDescribe() {
    const a = describeTarget;
    if (!a) return;
    const text = describeText.trim();
    if (!text) {
      toast.error('Add a few words describing the asset first.');
      return;
    }
    describeBusy = true;
    try {
      const updated = await post<Asset>(`/assets/${a.id}/recognise`, { description: text });
      describeTarget = null;
      if (detail?.id === a.id) detail = updated;
      toast.success('Asset described — name, type and tags updated.');
      await refresh();
    } catch (e) {
      toast.error(errorMessage(e));
    } finally {
      describeBusy = false;
    }
  }

  let createError = $state('');
  let createOpen = $state(false);
  function changeCreateOpen(value: boolean) {
    if (!value && (busy || ((files?.length || assetType || characterId) && !window.confirm('Discard this asset draft?'))))
      return;
    if (value && !createOpen) createError = '';
    createOpen = value;
    if (!value) {
      files = null;
      assetType = '';
      characterId = '';
    }
  }
  protectDraft(() => createOpen && !!(files?.length || assetType || characterId), 'Discard this asset draft and leave?');
  let files: FileList | null = $state(null);
  let assetType = $state('');
  let characterId = $state('');

  let loadSequence = 0;
  export async function reload() {
    await retryMedia();
  }
  async function refresh() {
    const sequence = ++loadSequence;
    try {
      const [nextAssets, nextCharacters, nextScenes] = await Promise.all([
        get<Asset[]>('/assets'),
        get<Character[]>('/characters'),
        get<Scene[]>('/scenes')
      ]);
      if (sequence !== loadSequence) return;
      assets = nextAssets;
      characters = nextCharacters;
      libraryScenes = nextScenes;
      oncounts?.({
        characters: characters.length,
        media: assets.length,
        locations: assets.filter(a => a.type === 'location' || a.type === 'background').length
      });
    } catch (e) {
      if (sequence === loadSequence) throw e;
    }
  }
  onMount(() => {
    refresh()
      .then(() => {
        const params = new URL(window.location.href).searchParams;
        reviewScene = params.get('scene_id') ?? '';
        const id = params.get('asset_id');
        if (id) {
          const asset = assets.find(a => a.id === id);
          if (asset) openDetail(asset);
        }
      })
      .catch(e => (error = e.message))
      .finally(() => (loaded = true));
    loadStyle();
    loadTypes();
  });

  async function doUpload(e: Event) {
    e.preventDefault();
    if (!files?.length || busy) return;
    const problem = uploadProblem(Array.from(files));
    if (problem) {
      createError = problem;
      return;
    }
    busy = true;
    createError = '';
    try {
      const fileList = Array.from(files);
      let uploadedCount = 0;
      for (const f of fileList) {
        const form = new FormData();
        form.append('file', f);
        if (assetType) form.append('type', assetType);
        if (characterId) form.append('character_id', characterId);
        await upload<Asset | Asset[]>('/assets/upload', form);
        uploadedCount++;
      }
      files = null;
      assetType = '';
      characterId = '';
      createOpen = false;
      search = '';
      typeFilter = '';
      kindFilter = '';
      readinessFilter = '';
      latestOnly = false;
      sortBy = 'newest';
      toast.success(`Uploaded ${uploadedCount} file${uploadedCount === 1 ? '' : 's'}.`);
      await refresh();
    } catch (e) {
      createError = errorMessage(e);
      if (!createOpen) toast.error(errorMessage(e));
    } finally {
      busy = false;
    }
  }

  // Map any stored type onto the canonical vocabulary for coherent filtering —
  // legacy/unknown values collapse to "other" (mirrors the backend canonicaliser).
  const canonical = (t: string | null | undefined) => {
    const mapped = t === 'background' ? 'location' : t;
    return mapped && canonicalTypes.includes(mapped) ? mapped : 'other';
  };

  // Distinct types actually present (canonicalised), for the filter chips.
  const presentTypes = $derived(
    Array.from(new Set(assets.map(a => canonical(a.type)))).sort(
      (x, y) => canonicalTypes.indexOf(x) - canonicalTypes.indexOf(y)
    )
  );

  let filtered = $derived.by(() => {
    const scene = libraryScenes.find(s => s.id === reviewScene);
    const associated = new Set<string>([
      ...(scene?.asset_ids_json ?? []),
      ...(scene?.scene_json?.story_asset_ids ?? []),
      ...(scene?.character_ids_json ?? []).flatMap(
        id => characters.find(c => c.id === id)?.reference_asset_ids_json ?? []
      )
    ]);
    let out = reviewScene
      ? assets.filter(a => associated.has(a.id) || a.metadata_json?.scene_id === reviewScene)
      : assets;
    if (latestOnly) out = latestAssetVersions(out);
    if (readinessFilter) out = out.filter(a => assetReadiness(a) === readinessFilter);
    if (kindFilter) out = out.filter(a => mediaKind(a) === kindFilter);
    if (search.trim()) {
      const q = search.trim().toLowerCase();
      out = out.filter(a => [a.name, a.type, a.description, ...(a.tags_json ?? [])].join(' ').toLowerCase().includes(q));
    }
    if (typeFilter) out = out.filter(a => canonical(a.type) === typeFilter);

    const sorted = out.slice();
    if (sortBy === 'newest') sorted.sort((a, b) => (b.created_at ?? '').localeCompare(a.created_at ?? ''));
    else if (sortBy === 'oldest') sorted.sort((a, b) => (a.created_at ?? '').localeCompare(b.created_at ?? ''));
    else if (sortBy === 'name') sorted.sort((a, b) => (a.name ?? a.id).localeCompare(b.name ?? b.id));
    else if (sortBy === 'type') sorted.sort((a, b) => canonical(a.type).localeCompare(canonical(b.type)));
    return sorted;
  });
</script>

<svelte:head>{#if !embedded}<title>Assets · VideoFlow</title>{/if}</svelte:head>

<div class="px-4 py-6 sm:px-8">
  <div class="mb-4 flex items-center justify-between gap-3">
    <div>{#if embedded}<h2 class="text-lg font-semibold">Media</h2>{:else}<h1
      class="text-2xl font-semibold">Assets</h1>{/if}<p
      class="mt-1 text-sm text-muted-foreground">{error
          ? 'Collection unavailable'
          : loaded
            ? `${assets.length} ${assets.length === 1 ? 'file' : 'files'}`
            : 'Loading collection…'}</p></div>
    <AssetUploadDialog
      open={createOpen}
      {embedded}
      {loaded}
      {busy}
      {createError}
      bind:files
      bind:assetType
      bind:characterId
      {canonicalTypes}
      {characters}
      onopenChange={changeCreateOpen}
      onsubmit={doUpload}
    />
  </div>





  <div
    class="mb-4 flex flex-wrap items-center gap-2"
    role="group"
    aria-label="Media kinds">{#each [
        { value: '', label: 'All files' },
        { value: 'image', label: 'Images' },
        { value: 'video', label: 'Video' },
        { value: 'audio', label: 'Audio' },
        { value: 'other', label: 'Other' }
      ] as kind}<Button
      variant={kindFilter===kind.value?'secondary':'ghost'}
      size="sm"
      aria-pressed={kindFilter===kind.value}
      onclick={()=>kindFilter=kind.value}>{kind.label}</Button>{/each}</div>
  <div class="mb-5 flex flex-wrap items-center gap-3"><input
    type="search"
    aria-label="Search media"
    placeholder="Search files, descriptions or tags…"
    bind:value={search}
    class="min-h-11 min-w-0 flex-1 basis-60 rounded-lg border border-input bg-background px-3 text-sm"/>
    <select
      aria-label="Asset type"
      bind:value={typeFilter}
      class="min-h-11 max-w-full rounded-lg border border-input bg-background px-3 text-sm"><option
        value="">All asset types</option>{#each presentTypes as type}<option value={type}>{typeLabel(type)}</option>{/each}</select>
    <select
      aria-label="Sort media"
      bind:value={sortBy}
      class="min-h-11 rounded-lg border border-input bg-background px-3 text-sm"><option
        value="newest">Newest first</option><option value="oldest">Oldest first</option><option
        value="name">Name A–Z</option><option value="type">Asset type</option></select>
    <div
      role="group"
      aria-label="Media view"
      class="flex rounded-lg border border-border p-1"><Button
      variant={view==='grid'?'secondary':'ghost'}
      size="icon"
      class="size-9"
      aria-label="Grid view"
      aria-pressed={view==='grid'}
      onclick={()=>view='grid'}><LayoutGrid class="size-4"/></Button><Button
      variant={view==='list'?'secondary':'ghost'}
      size="icon"
      class="size-9"
      aria-label="List view"
      aria-pressed={view==='list'}
      onclick={()=>view='list'}><List class="size-4"/></Button></div>
  </div>
  <details class="mb-4 rounded-lg border border-border px-3 py-2"><summary
    class="cursor-pointer py-1 text-sm">Production filters{readinessFilter||latestOnly?' · Active':''}</summary><div
    class="flex flex-wrap items-center gap-3 pt-3 pb-1"><select
    aria-label="Asset readiness"
    bind:value={readinessFilter}
    class="min-h-11 rounded-lg border border-input bg-background px-3 text-sm"><option
      value="">Any readiness</option><option value="has-file">Has file</option><option
      value="missing">Missing media</option><option
      value="excluded">Excluded from generation</option></select><label
      class="flex min-h-11 items-center gap-2 text-sm"><input type="checkbox"
      bind:checked={latestOnly}/>Latest version per asset</label><p
      class="text-xs text-muted-foreground">Version filtering only changes this view. Scenes keep their selected references.</p></div></details>
  {#if error}<div
    role="alert"
    class="mb-4 space-y-2 rounded-lg border border-destructive p-4 text-sm"><p>Could not load media: {error}</p>{#if assets.length}<p>Showing the last loaded files.</p>{/if}<Button
      variant="outline"
      disabled={refreshing}
      onclick={retryMedia}>{refreshing?'Loading…':'Try again'}</Button></div>{/if}
  {#if reviewScene}<p class="mb-4 text-sm">Media for {libraryScenes.find(s=>s.id===reviewScene)?.title??'this scene'}. <a
    class="inline-flex min-h-11 items-center underline underline-offset-4"
    href={`/?view=story&scene_id=${encodeURIComponent(reviewScene)}`}>Open scene studio</a> <button
    class="min-h-11 underline"
    onclick={clearSceneFilter}>Show all media</button></p>{/if}
  {#if !loaded}<div
    class="grid grid-cols-1 gap-5 min-[480px]:grid-cols-2 lg:grid-cols-3 xl:grid-cols-4">{#each Array(4) as _}<Skeleton
    class="aspect-[4/3] w-full rounded-xl"/>{/each}</div>
  {:else if !assets.length&&!error}<div class="py-16 text-center"><Upload
    class="mx-auto size-9 text-muted-foreground"/><h3
    class="mt-4 font-semibold">Build your media library</h3><p
    class="mx-auto mt-2 max-w-sm text-sm leading-relaxed text-muted-foreground">Upload reference images, video, audio or documents. Generated media will appear here too.</p></div>
  {:else if assets.length&&!filtered.length}<div role="status" class="py-16 text-center"><h3
    class="font-semibold">No matching media</h3><p class="mt-2 text-sm text-muted-foreground">Try another search or clear the filters.</p><Button
    variant="outline"
    class="mt-4"
    onclick={() => {
      search = '';
      typeFilter = '';
      kindFilter = '';
      readinessFilter = '';
      latestOnly = false;
    }}>Clear filters</Button></div>
  {:else if loaded&&assets.length}<p role="status" class="mb-4 text-xs text-muted-foreground">Showing {filtered.length} of {assets.length} files</p>{/if}
  <div
    role="region"
    aria-label="Media collection"
    class={view==='grid'?'grid grid-cols-1 gap-5 min-[480px]:grid-cols-2 lg:grid-cols-3 xl:grid-cols-4':'flex flex-col gap-3'}>
    {#each filtered as asset (asset.id)}
      {@const name=asset.name||asset.file_path?.split('/').pop()||'Untitled file'}
      {@const kind=mediaKind(asset)}
      <Card class="py-0"><CardContent class={view==='list'?'flex min-w-0 items-center p-0':'p-0'}>
        <button
          type="button"
          class={view === 'list'
            ? 'block w-28 shrink-0 text-left focus-visible:outline-2 focus-visible:outline-ring'
            : 'block w-full text-left focus-visible:outline-2 focus-visible:outline-ring'}
          aria-label={'Preview '+name}
          onclick={()=>openDetail(asset)}><LibraryPreview {asset} class="aspect-[4/3]"/></button>
        <div class="min-w-0 flex-1 p-4"><div class="flex items-start gap-2"><div class="min-w-0 flex-1"><h3
          class="truncate text-sm font-semibold" title={name}>{name}</h3><p
          class="mt-1 text-xs text-muted-foreground">{typeLabel(kind)}{#if canonical(asset.type)!==kind&&canonical(asset.type)!=='other'} · {typeLabel(canonical(asset.type))}{/if}</p></div>
          <DropdownMenu.Root><DropdownMenu.Trigger
            class="inline-flex size-9 shrink-0 items-center justify-center rounded-lg hover:bg-accent focus-visible:outline-2 focus-visible:outline-ring"
            aria-label={'Actions for '+name}><Ellipsis class="size-4"/></DropdownMenu.Trigger><DropdownMenu.Content align="end">
            <DropdownMenu.Item onclick={()=>openDetail(asset)}>Open detail</DropdownMenu.Item><DropdownMenu.Item
              disabled={busy}
              onclick={()=>openDescribe(asset)}>Describe with AI</DropdownMenu.Item>{#if isImage(asset.file_path)}<DropdownMenu.Item
              disabled={busy||!!styleBusy}
              onclick={()=>deriveStyleFrom(asset)}>Derive visual style</DropdownMenu.Item>{/if}<DropdownMenu.Separator/><DropdownMenu.Item
              disabled={busy}
              onclick={()=>prepareDelete(asset)}>Delete asset</DropdownMenu.Item>
          </DropdownMenu.Content></DropdownMenu.Root>
        </div>
        {#if asset.description&&view==='grid'}<p
          class="mt-2 line-clamp-2 text-xs leading-relaxed text-muted-foreground">{parseDescription(asset.description).summary}</p>{/if}
        {#if assetReadiness(asset)==='missing'}<p class="mt-2 text-xs text-muted-foreground">Missing media</p>{/if}
        {#if asset.metadata_json?.variant_group_id}<p
          class="mt-2 text-xs text-muted-foreground">{assets.filter(a=>versionGroup(a)===versionGroup(asset)).length} versions · Open detail to compare</p>{/if}
        {#if asset.metadata_json?.consistency_review||asset.tags_json?.length}<div
          class="mt-3 flex flex-wrap gap-1">{#if asset.metadata_json?.consistency_review}<Badge
          variant="outline">{asset.metadata_json.consistency_review==='rejected'?'Excluded':'Ready to use'}</Badge>{/if}{#if needsAttention(readSelfCheck(asset.metadata_json))}<Badge
          variant="outline" class="border-amber-500/50 text-amber-700 dark:text-amber-400">{selfCheckBadge(readSelfCheck(asset.metadata_json)).label}</Badge>{/if}{#each (asset.tags_json??[]).slice(0,3) as tag}<Badge
          variant="secondary">{tag}</Badge>{/each}{#if (asset.tags_json?.length ?? 0)>3}<span
          class="px-1 text-xs text-muted-foreground">+{(asset.tags_json?.length ?? 0)-3}</span>{/if}</div>{/if}
        </div>
      </CardContent></Card>
    {/each}
  </div>
  <details class="mt-8 rounded-lg border border-border p-3"><summary class="cursor-pointer text-sm font-medium">Project style</summary>
  <div class="pt-3">
    <div class="space-y-3">


      {#if !styleLoaded}
        <p class="text-sm text-muted-foreground">Loading…</p>
      {:else if !style && !styleEditing}
        <p class="text-sm text-muted-foreground mb-2">Choose how to set the project style.</p>
        <div class="flex gap-2">
          <Button
            size="sm"
            disabled={!!styleBusy}
            onclick={ingestStyle}
          >
            <Wand2 class="size-3 mr-1" />Analyze a reference
          </Button>
          <Button variant="outline" size="sm" onclick={() => (styleEditing = true)}>
            Create manually
          </Button>
        </div>

      {:else}
        <div class="grid gap-3">
          <div class="grid gap-1.5">
            <Label for="style-prompt">Style prompt</Label>
            <Textarea id="style-prompt" rows={3} bind:value={styleForm.style_prompt}
              placeholder="e.g. warm watercolor children's book illustration, soft edges…" />
          </div>
          <div class="grid grid-cols-2 gap-3 md:grid-cols-4">
            <div class="grid gap-1.5">
              <Label for="style-palette">Palette</Label>
              <Input id="style-palette" bind:value={styleForm.palette} />
            </div>
            <div class="grid gap-1.5">
              <Label for="style-lighting">Lighting</Label>
              <Input id="style-lighting" bind:value={styleForm.lighting} />
            </div>
            <div class="grid gap-1.5">
              <Label for="style-audience">Audience</Label>
              <Input id="style-audience" bind:value={styleForm.audience} />
            </div>
            <div class="grid gap-1.5">
              <Label for="style-tone">Tone</Label>
              <Input id="style-tone" bind:value={styleForm.tone} />
            </div>
          </div>


          <div class="flex gap-2">
            <Button size="sm" disabled={!!styleBusy} onclick={saveStyle}>
              {styleBusy === 'save' ? 'Saving…' : 'Save'}
            </Button>
            <Button variant="outline" size="sm" disabled={!!styleBusy} onclick={() => {styleSource=null;reingestOpen=true}}>
              <Wand2 class="size-3 mr-1" />Analyze a reference
            </Button>
          </div>
        </div>
      {/if}
    </div>
  </div>
  </details>
</div>

<!-- Asset detail / lightbox -->
<AssetDetailDialog
  {detail}
  bind:detailedView
  {assets}
  {characters}
  {usage}
  {usageError}
  bind:assetTypeDraft
  bind:assetNameDraft
  bind:assetDescriptionDraft
  bind:identityTraits
  {identityBusy}
  {reviewBusy}
  {regenerating}
  {replaceBusy}
  {tweakBusy}
  {styleBusy}
  {editableTypes}
  {canonical}
  {normalizeEditableType}
  {assetDetailsDirty}
  {versionGroup}
  onclose={closeDetail}
  onopenDetail={openDetail}
  onreviewReference={reviewReference}
  onrequestRegeneration={requestRegeneration}
  onreplaceImage={replaceImage}
  ontweakImage={tweakImage}
  onloadUsage={loadUsage}
  onsaveIdentity={saveIdentity}
  onopenDescribe={openDescribe}
  onderiveStyleFrom={deriveStyleFrom}
  onprepareDelete={prepareDelete}
/>

<!-- Describe with AI -->
<Dialog.Root open={describeTarget !== null} onOpenChange={(open) => !open && (describeTarget = null)}>
  <Dialog.Content>
    <Dialog.Header>
      <Dialog.Title>Describe with AI</Dialog.Title>
      <Dialog.Description>
        The assistant structures the text you provide into a name, type and searchable
        tags. It reads your words, not the pixels — describe what's in the asset.
      </Dialog.Description>
    </Dialog.Header>
    <div class="grid gap-1.5">
      <Label for="describe-text">What is this asset?</Label>
      <Textarea id="describe-text" rows={4} bind:value={describeText}
        placeholder="e.g. a red lipstick bullet on a black background, product shot" />
    </div>
    <Dialog.Footer>
      <Button variant="outline" size="sm" onclick={() => (describeTarget = null)}>Cancel</Button>
      <Button size="sm" disabled={describeBusy} onclick={runDescribe}>
        <Sparkles class="size-3 mr-1" />{describeBusy ? 'Structuring…' : 'Structure metadata'}
      </Button>
    </Dialog.Footer>
  </Dialog.Content>
</Dialog.Root>

<Dialog.Root open={reingestOpen} onOpenChange={(open) => !open && (reingestOpen = false)}>
 <Dialog.Content
   class="max-h-[90dvh] overflow-y-auto sm:max-w-xl"><Dialog.Header><Dialog.Title>Style reference</Dialog.Title><Dialog.Description>Extract editable visual direction from an image, video or public link.</Dialog.Description></Dialog.Header><StyleReference
     initialAssetID={styleSource?.id??''}
     onsaved={async()=>{reingestOpen=false;styleSource=null;await loadStyle()}}/></Dialog.Content>
</Dialog.Root>

<Dialog.Root open={deleteTarget !== null} onOpenChange={(open) => !open && (deleteTarget = null)}>
  <Dialog.Content>
    <Dialog.Header>
      <Dialog.Title>Delete asset?</Dialog.Title>
      <Dialog.Description>
        {#if deleteTarget && usage[deleteTarget.id] && !usage[deleteTarget.id].can_delete}
          "{deleteTarget.name || deleteTarget.id}" is still attached in {usage[deleteTarget.id].uses.length} place{usage[deleteTarget.id].uses.length === 1 ? '' : 's'} ({usage[deleteTarget.id].uses.slice(0, 3).map(u => u.name).join(', ')}{usage[deleteTarget.id].uses.length > 3 ? ', …' : ''}). You can detach it from active scenes/characters/shots and delete it now; existing rendered videos keep their saved files.
        {:else}
          Delete "{deleteTarget?.name || deleteTarget?.id}" from the project Library? Existing rendered videos keep their saved files.
        {/if}
      </Dialog.Description>
    </Dialog.Header>
    <Dialog.Footer>
      <Button variant="outline" size="sm" onclick={() => (deleteTarget = null)}>Cancel</Button>
      {#if deleteTarget&&usageError[deleteTarget.id]}<p role="alert"
        class="text-sm text-destructive">{usageError[deleteTarget.id]}</p>{/if}
      {#if deleteTarget && usage[deleteTarget.id] && !usage[deleteTarget.id].can_delete}
        <Button
          variant="destructive"
          size="sm"
          disabled={busy || !!usageError[deleteTarget.id]}
          onclick={() => confirmDeleteAsset(true)}>
          <Trash2 class="size-3 mr-1" />{busy ? 'Detaching & deleting…' : 'Detach & delete'}
        </Button>
      {:else}
        <Button
          variant="destructive"
          size="sm"
          disabled={busy||!deleteTarget||!usage[deleteTarget.id]?.can_delete||!!usageError[deleteTarget.id]}
          onclick={() => confirmDeleteAsset(false)}>
          <Trash2 class="size-3 mr-1" />{busy ? 'Deleting…' : 'Delete'}
        </Button>
      {/if}
    </Dialog.Footer>
  </Dialog.Content>
</Dialog.Root>

<Dialog.Root
  open={regenerateTarget!==null}
  onOpenChange={open=>{if(!open)regenerateTarget=null}}><Dialog.Content><Dialog.Header><Dialog.Title>Generate a new asset version?</Dialog.Title><Dialog.Description>Use the saved description and identity locks for “{regenerateTarget?.name}”. Codex is used first when supported; generation may use account quota or provider credits. Existing scene references stay unchanged.</Dialog.Description></Dialog.Header><Dialog.Footer><Button
    variant="outline"
    onclick={()=>regenerateTarget=null}>Cancel</Button><Button disabled={!!regenerating}
    onclick={regenerateAsset}>Generate version</Button></Dialog.Footer></Dialog.Content></Dialog.Root>
