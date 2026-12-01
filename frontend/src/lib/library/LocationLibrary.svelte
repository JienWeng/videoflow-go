<script lang="ts">
  import { onDestroy, onMount } from 'svelte';
  import { errorMessage } from '$lib/errors';
  import { get, post, patch, del, upload } from '$lib/api';
  import { runBackgroundOp } from '$lib/ops';
  import { UPLOAD_LIMIT_HINT, uploadProblem } from '$lib/upload-limits';
  import { protectDraft } from '$lib/protect-draft';
  import LibraryPreview from './LibraryPreview.svelte';
  import { Button } from '$lib/components/ui/button';
  import { Card, CardContent } from '$lib/components/ui/card';
  import { Skeleton } from '$lib/components/ui/skeleton';
  import * as Dialog from '$lib/components/ui/dialog';
  import { Textarea } from '$lib/components/ui/textarea';
  import { toast } from 'svelte-sonner';
  import { Layers, LoaderCircle, MapPin, Pencil, Sparkles, Trash2, Upload, X } from '@lucide/svelte';
  import type { Asset, AssetUsage, Scene } from '$lib/api-types';

  let {
    embedded = false,
    oncounts
  }: {
    embedded?: boolean;
    oncounts?: (counts: { characters?: number; media?: number; locations?: number }) => void;
  } = $props();

  const opScope = new AbortController();
  onDestroy(() => opScope.abort());

  const isLocation = (a: Asset) => a.type === 'location' || a.type === 'background';

  let assets: Asset[] = $state([]);
  let scenes: Scene[] = $state([]);
  let search = $state('');
  let loaded = $state(false);
  let loadError = $state('');
  let refreshing = $state(false);
  let busy = $state('');

  // --- Create background modal ---
  let createOpen = $state(false);
  let createTab = $state<'generate' | 'upload'>('generate');
  let createError = $state('');
  let genName = $state('');
  let genPrompt = $state('');
  let genAspect = $state('16:9');
  let uploadFiles: FileList | null = $state(null);
  let uploadName = $state('');
  let uploadDesc = $state('');

  function createDraftDirty() {
    return !!(
      createOpen &&
      (genName.trim() || genPrompt.trim() || uploadFiles?.length || uploadName.trim() || uploadDesc.trim())
    );
  }
  protectDraft(createDraftDirty, 'Discard this background draft and leave?');
  export function hasDraft() {
    return createDraftDirty();
  }

  function changeCreateOpen(open: boolean) {
    if (!open && (busy === 'create' || (createDraftDirty() && !window.confirm('Discard this background draft?')))) return;
    if (open && !createOpen) createError = '';
    createOpen = open;
    if (!open) {
      genName = '';
      genPrompt = '';
      genAspect = '16:9';
      uploadFiles = null;
      uploadName = '';
      uploadDesc = '';
    }
  }

  // --- Edit modal ---
  let editTarget = $state<Asset | null>(null);
  let editName = $state('');
  let editDesc = $state('');
  function openEdit(loc: Asset) {
    editTarget = loc;
    editName = loc.name;
    editDesc = loc.description ?? '';
  }

  // --- Apply to scenes modal ---
  let applyTarget = $state<Asset | null>(null);
  let applySceneIds: string[] = $state([]);

  // --- Delete modal ---
  let deleteTarget = $state<Asset | null>(null);
  let deleteUsage = $state<AssetUsage | null>(null);
  let deleteUsageLoading = $state(false);
  let deleteUsageError = $state('');
  let restoringId = $state('');

  let loadSequence = 0;
  async function refresh() {
    const sequence = ++loadSequence;
    try {
      const [nextAssets, nextScenes] = await Promise.all([
        get<Asset[]>('/assets'),
        get<Scene[]>('/scenes')
      ]);
      if (sequence !== loadSequence) return;
      assets = nextAssets;
      scenes = nextScenes;
      const locCount = nextAssets.filter(isLocation).length;
      oncounts?.({ media: nextAssets.length, locations: locCount });
      loadError = '';
    } catch (e) {
      if (sequence === loadSequence) throw e;
    }
  }

  export async function reload() {
    refreshing = true;
    try {
      await refresh();
    } catch (e) {
      loadError = errorMessage(e);
    } finally {
      refreshing = false;
    }
  }

  onMount(() => {
    refresh()
      .catch(e => (loadError = errorMessage(e)))
      .finally(() => (loaded = true));
  });

  const locations = $derived.by(() => {
    const q = search.trim().toLowerCase();
    return assets
      .filter(a => {
        if (!isLocation(a)) return false;
        if (!q) return true;
        return [a.name, a.description].join(' ').toLowerCase().includes(q);
      })
      .slice()
      .sort((a, b) => (b.created_at ?? '').localeCompare(a.created_at ?? ''));
  });

  function scenesUsing(assetId: string): Scene[] {
    return scenes.filter(
      sc =>
        (sc.asset_ids_json ?? []).includes(assetId) ||
        (sc.scene_json?.story_asset_ids ?? []).includes(assetId)
    );
  }

  async function submitCreate(e: Event) {
    e.preventDefault();
    if (busy) return;
    createError = '';
    if (createTab === 'generate') {
      if (!genPrompt.trim()) {
        createError = 'Describe the background or setting first.';
        return;
      }
      busy = 'create';
      try {
        await runBackgroundOp(
          '/assets/generate',
          {
            name: genName.trim() || 'Background',
            prompt: genPrompt.trim(),
            type: 'location',
            aspect_ratio: genAspect
          },
          {
            signal: opScope.signal,
            label: 'Background generation',
            onDone: async () => {
              busy = '';
              genName = '';
              genPrompt = '';
              createOpen = false;
              await refresh();
              toast.success('Background generated and saved to Library.');
            },
            onFail: op => {
              busy = '';
              createError = op.error ?? 'Could not generate background.';
            }
          }
        );
      } catch (err) {
        busy = '';
        createError = errorMessage(err);
      }
      return;
    }

    if (!uploadFiles?.length) {
      createError = 'Choose an image file to upload.';
      return;
    }
    const fileList = Array.from(uploadFiles);
    const problem = uploadProblem(fileList);
    if (problem) {
      createError = problem;
      return;
    }
    busy = 'create';
    try {
      for (const file of fileList) {
        const form = new FormData();
        form.append('file', file);
        form.append('type', 'location');
        if (uploadName.trim() && fileList.length === 1) form.append('name', uploadName.trim());
        if (uploadDesc.trim()) form.append('description', uploadDesc.trim());
        await upload<Asset>('/assets/upload', form);
      }
      uploadFiles = null;
      uploadName = '';
      uploadDesc = '';
      createOpen = false;
      await refresh();
      toast.success(
        fileList.length === 1 ? 'Background uploaded.' : `Uploaded ${fileList.length} backgrounds.`
      );
    } catch (err) {
      createError = errorMessage(err);
    } finally {
      busy = '';
    }
  }

  async function saveEdit(e: Event) {
    e.preventDefault();
    if (!editTarget || busy) return;
    busy = 'edit';
    try {
      await patch<Asset>(`/assets/${encodeURIComponent(editTarget.id)}`, {
        expected_updated_at: editTarget.updated_at,
        name: editName.trim() || editTarget.name,
        description: editDesc
      });
      editTarget = null;
      await refresh();
      toast.success('Background updated.');
    } catch (err) {
      toast.error(errorMessage(err));
    } finally {
      busy = '';
    }
  }

  async function openApplyModal(loc: Asset) {
    applyTarget = loc;
    try {
      scenes = await get<Scene[]>('/scenes');
    } catch {
      /* keep cached list */
    }
    applySceneIds = scenesUsing(loc.id).map(s => s.id);
  }

  function toggleAllApplyScenes() {
    if (applySceneIds.length === scenes.length) applySceneIds = [];
    else applySceneIds = scenes.map(s => s.id);
  }

  async function submitApplyScenes(e: Event) {
    e.preventDefault();
    if (!applyTarget || !applySceneIds.length || busy) return;
    busy = 'apply';
    try {
      await post('/scenes/batch-background', {
        asset_id: applyTarget.id,
        scene_ids: applySceneIds,
        replace_existing: true
      });
      const name = applyTarget.name;
      const n = applySceneIds.length;
      applyTarget = null;
      await refresh();
      toast.success(`Applied “${name}” to ${n} ${n === 1 ? 'scene' : 'scenes'}.`);
    } catch (err) {
      toast.error(errorMessage(err));
    } finally {
      busy = '';
    }
  }

  async function prepareDelete(loc: Asset) {
    deleteTarget = loc;
    deleteUsage = null;
    deleteUsageError = '';
    deleteUsageLoading = true;
    try {
      deleteUsage = await get<AssetUsage>(`/assets/${encodeURIComponent(loc.id)}/usage`);
    } catch (err) {
      deleteUsageError = errorMessage(err);
    } finally {
      deleteUsageLoading = false;
    }
  }
  async function allowReuse(loc: Asset) {
    if (busy || restoringId) return;
    restoringId = loc.id;
    try {
      await post(`/assets/${encodeURIComponent(loc.id)}/review`, {
        approved: true,
        expected_updated_at: loc.updated_at
      });
      await refresh();
      toast.success(`“${loc.name}” can now be reused in scenes.`);
    } catch (err) {
      toast.error(errorMessage(err));
    } finally {
      restoringId = '';
    }
  }

  async function confirmDelete(force = false) {
    if (!deleteTarget || busy) return;
    busy = `delete-${deleteTarget.id}`;
    try {
      const r = await del<{ detached_from?: number }>(`/assets/${encodeURIComponent(deleteTarget.id)}${force ? '?force=1' : ''}`);
      deleteTarget = null;
      await refresh();
      toast.success(
        r.detached_from
          ? `Background deleted (detached from ${r.detached_from} place${r.detached_from === 1 ? '' : 's'}).`
          : 'Background deleted.'
      );
    } catch (err) {
      toast.error(errorMessage(err));
    } finally {
      busy = '';
    }
  }
</script>

<div class="px-4 py-6 sm:px-8">
  <div class="mb-4 flex items-center justify-between gap-3">
    <div>
      {#if embedded}
        <h2 class="text-lg font-semibold">Backgrounds</h2>
      {:else}
        <h1 class="text-2xl font-semibold">Backgrounds</h1>
      {/if}
      <p class="mt-1 text-sm text-muted-foreground">
        {loadError
          ? 'Collection unavailable'
          : loaded
            ? `${locations.length} ${locations.length === 1 ? 'background' : 'backgrounds'}`
            : 'Loading backgrounds…'}
      </p>
    </div>

    <Dialog.Root open={createOpen} onOpenChange={changeCreateOpen}>
      <Dialog.Trigger>
        {#snippet child({ props })}
          <Button {...props} disabled={!loaded || !!busy}>New background</Button>
        {/snippet}
      </Dialog.Trigger>
      <Dialog.Content
        class="max-h-[90dvh] overflow-y-auto sm:max-w-lg"
        showCloseButton={false}
        overlayClass="bg-black/55 supports-backdrop-filter:backdrop-blur-none"
        onEscapeKeydown={e => {
          e.preventDefault();
          changeCreateOpen(false);
        }}
        onInteractOutside={e => {
          e.preventDefault();
          changeCreateOpen(false);
        }}
      >
        <Dialog.Header>
          <Dialog.Title>New background</Dialog.Title>
          <Dialog.Description>
            Generate an environment or upload a photo once, then assign or swap it across any scenes.
          </Dialog.Description>
        </Dialog.Header>

        <div class="mt-2 flex gap-2 border-b border-border pb-3" role="tablist">
          <Button
            type="button"
            variant={createTab === 'generate' ? 'secondary' : 'ghost'}
            size="sm"
            disabled={!!busy}
            onclick={() => {
              createTab = 'generate';
              createError = '';
            }}
          >
            <Sparkles class="mr-1.5 size-4" />Generate with AI
          </Button>
          <Button
            type="button"
            variant={createTab === 'upload' ? 'secondary' : 'ghost'}
            size="sm"
            disabled={!!busy}
            onclick={() => {
              createTab = 'upload';
              createError = '';
            }}
          >
            <Upload class="mr-1.5 size-4" />Upload photo
          </Button>
        </div>

        <form class="mt-3 space-y-4" onsubmit={submitCreate}>
          {#if createError}
            <p role="alert" class="text-sm text-destructive">{createError}</p>
          {/if}

          {#if createTab === 'generate'}
            <div class="space-y-3">
              <div>
                <label class="mb-1 block text-xs text-muted-foreground" for="loc-gen-name">Background name</label>
                <input
                  id="loc-gen-name"
                  bind:value={genName}
                  disabled={!!busy}
                  placeholder="e.g. Sunlit classroom, Cyberpunk diner"
                  class="w-full rounded-md border border-input bg-background px-3 py-2 text-sm"
                />
              </div>
              <div>
                <label class="mb-1 block text-xs text-muted-foreground" for="loc-gen-prompt">Visual description</label>
                <Textarea
                  id="loc-gen-prompt"
                  bind:value={genPrompt}
                  rows={3}
                  disabled={!!busy}
                  placeholder="Warm sunlit wooden classroom with tall windows, chalkboard, potted plants, no characters…"
                />
              </div>
              <div>
                <label class="mb-1 block text-xs text-muted-foreground" for="loc-gen-aspect">Aspect ratio</label>
                <select
                  id="loc-gen-aspect"
                  bind:value={genAspect}
                  disabled={!!busy}
                  class="w-full rounded-md border border-input bg-background px-3 py-2 text-sm"
                >
                  <option value="16:9">16:9 (Wide / Landscape)</option>
                  <option value="9:16">9:16 (Vertical / Mobile)</option>
                  <option value="1:1">1:1 (Square)</option>
                  <option value="4:3">4:3</option>
                  <option value="3:4">3:4</option>
                </select>
              </div>
            </div>
          {:else}
            <div class="space-y-3">
              <div>
                <label class="mb-1 block text-xs text-muted-foreground" for="loc-up-file">Background image(s)</label>
                <p class="mb-2 text-xs text-muted-foreground">{UPLOAD_LIMIT_HINT}</p>
                <input
                  id="loc-up-file"
                  type="file"
                  accept="image/*"
                  multiple
                  bind:files={uploadFiles}
                  disabled={!!busy}
                  class="block w-full rounded-md border border-input bg-background px-2 py-1.5 text-sm"
                />
              </div>
              <div>
                <label class="mb-1 block text-xs text-muted-foreground" for="loc-up-name">Name (optional)</label>
                <input
                  id="loc-up-name"
                  bind:value={uploadName}
                  disabled={!!busy}
                  placeholder="e.g. Rooftop garden"
                  class="w-full rounded-md border border-input bg-background px-3 py-2 text-sm"
                />
              </div>
              <div>
                <label class="mb-1 block text-xs text-muted-foreground" for="loc-up-desc">Description (optional)</label>
                <Textarea
                  id="loc-up-desc"
                  bind:value={uploadDesc}
                  rows={2}
                  disabled={!!busy}
                  placeholder="Architecture, time of day, lighting, landmarks…"
                />
              </div>
            </div>
          {/if}

          <div class="flex justify-end gap-2">
            <Button type="button" variant="outline" size="sm" disabled={!!busy} onclick={() => changeCreateOpen(false)}>
              Cancel
            </Button>
            <Button type="submit" size="sm" disabled={!!busy}>
              {#if busy === 'create'}
                <LoaderCircle class="mr-1.5 size-4 animate-spin" />
                {createTab === 'generate' ? 'Generating…' : 'Uploading…'}
              {:else}
                {createTab === 'generate' ? 'Generate background' : 'Upload background'}
              {/if}
            </Button>
          </div>
        </form>

        <Button
          type="button"
          variant="ghost"
          size="icon-sm"
          class="absolute right-2 top-2"
          aria-label="Close"
          disabled={!!busy}
          onclick={() => changeCreateOpen(false)}
        >
          <X class="size-4" />
        </Button>
      </Dialog.Content>
    </Dialog.Root>
  </div>

  <div class="mb-5">
    <input
      type="search"
      aria-label="Search backgrounds"
      placeholder="Search backgrounds by name or description…"
      bind:value={search}
      class="min-h-11 w-full max-w-md rounded-lg border border-input bg-background px-3 text-sm"
    />
  </div>

  {#if loadError}
    <div role="alert" class="mb-4 space-y-2 rounded-lg border border-destructive p-4 text-sm">
      <p>Could not load backgrounds: {loadError}</p>
      <Button variant="outline" disabled={refreshing} onclick={reload}>
        {refreshing ? 'Loading…' : 'Try again'}
      </Button>
    </div>
  {/if}

  {#if !loaded}
    <div class="grid grid-cols-1 gap-4 min-[480px]:grid-cols-2 lg:grid-cols-3 xl:grid-cols-4">
      {#each Array(3) as _, i (i)}
        <div class="space-y-2 rounded-lg border border-border p-3">
          <Skeleton class="aspect-[4/3] w-full rounded-md" />
          <Skeleton class="h-4 w-28" />
          <Skeleton class="h-3 w-44" />
        </div>
      {/each}
    </div>
  {:else if !loadError && !locations.length && search.trim()}
    <div class="py-16 text-center space-y-3">
      <MapPin class="mx-auto size-9 text-muted-foreground" />
      <h3 class="mt-2 font-semibold">No backgrounds match “{search.trim()}”</h3>
      <Button variant="outline" size="sm" onclick={() => (search = '')}>Clear search</Button>
    </div>
  {:else if !loadError && !locations.length}
    <div class="py-16 text-center">
      <MapPin class="mx-auto size-9 text-muted-foreground" />
      <h3 class="mt-4 font-semibold">Add your first background</h3>
      <p class="mt-2 text-sm text-muted-foreground">
        Upload or generate reusable sets and locations, then attach or swap them across any scene.
      </p>
    </div>
  {:else}
    <div class="grid grid-cols-1 gap-4 min-[480px]:grid-cols-2 lg:grid-cols-3 xl:grid-cols-4">
      {#each locations as loc (loc.id)}
        {@const usedIn = scenesUsing(loc.id)}
        {@const excluded = loc.metadata_json?.consistency_review === 'rejected'}
        <Card class="self-start py-0">
          <CardContent class="p-0">
            <LibraryPreview asset={loc} class="aspect-[4/3]" />
            <div class="p-4">
              <div class="flex items-start justify-between gap-2">
                <h3 class="truncate text-base font-semibold">{loc.name}</h3>
                {#if excluded}
                  <span class="shrink-0 rounded bg-destructive/15 px-1.5 py-0.5 text-[11px] font-medium text-destructive">
                    Excluded
                  </span>
                {/if}
              </div>
              <p class="mt-1 line-clamp-2 min-h-8 text-xs leading-relaxed text-muted-foreground">
                {loc.description || 'Reusable scene background.'}
              </p>
              <p class="mt-2 text-xs text-muted-foreground">
                {usedIn.length === 0
                  ? 'Not assigned to scenes yet'
                  : `Used in ${usedIn.length} ${usedIn.length === 1 ? 'scene' : 'scenes'}: ${usedIn
                      .slice(0, 2)
                      .map(s => s.title)
                      .join(', ')}${usedIn.length > 2 ? ` +${usedIn.length - 2}` : ''}`}
              </p>
              <div class="mt-4 flex flex-wrap items-center gap-2">
                <Button
                  variant="outline"
                  size="sm"
                  disabled={!!busy || excluded}
                  title={excluded ? 'Excluded from generation — click Allow reuse first' : undefined}
                  onclick={() => openApplyModal(loc)}
                >
                  <Layers class="mr-1 size-3" />Use in scenes
                </Button>
                {#if excluded}
                  <Button
                    variant="outline"
                    size="sm"
                    disabled={!!busy || !!restoringId}
                    onclick={() => allowReuse(loc)}
                  >
                    {restoringId === loc.id ? 'Restoring…' : 'Allow reuse'}
                  </Button>
                {/if}
                <Button variant="ghost" size="sm" disabled={!!busy} onclick={() => openEdit(loc)}>
                  <Pencil class="mr-1 size-3" />Edit
                </Button>
                <Button
                  variant="ghost"
                  size="sm"
                  class="text-destructive hover:text-destructive"
                  disabled={!!busy}
                  onclick={() => prepareDelete(loc)}
                >
                  <Trash2 class="size-3" />Delete
                </Button>
              </div>
            </div>
          </CardContent>
        </Card>
      {/each}
    </div>
  {/if}
</div>

<!-- Apply to scenes dialog -->
<Dialog.Root open={applyTarget !== null} onOpenChange={open => !open && !busy && (applyTarget = null)}>
  <Dialog.Content>
    <Dialog.Header>
      <Dialog.Title>Use “{applyTarget?.name}” in scenes</Dialog.Title>
      <Dialog.Description>
        Selected scenes switch their active background to this location so visual continuity stays consistent.
      </Dialog.Description>
    </Dialog.Header>
    <form class="space-y-4" onsubmit={submitApplyScenes}>
      {#if !scenes.length}
        <p class="text-sm text-muted-foreground">No scenes in this project yet. Create a story first.</p>
      {:else}
        <div class="flex items-center justify-between">
          <span class="text-xs text-muted-foreground">{applySceneIds.length} of {scenes.length} selected</span>
          <Button type="button" variant="ghost" size="sm" onclick={toggleAllApplyScenes}>
            {applySceneIds.length === scenes.length ? 'Clear all' : 'Select all scenes'}
          </Button>
        </div>
        <div class="max-h-60 space-y-2 overflow-y-auto rounded-md border border-border p-3">
          {#each scenes as sc (sc.id)}
            <label class="flex items-center gap-2 text-sm">
              <input type="checkbox" bind:group={applySceneIds} value={sc.id} />
              <span class="truncate">{sc.title}</span>
            </label>
          {/each}
        </div>
      {/if}
      <Dialog.Footer>
        <Button type="button" variant="outline" size="sm" disabled={!!busy} onclick={() => (applyTarget = null)}>
          Cancel
        </Button>
        <Button type="submit" size="sm" disabled={!!busy || !applySceneIds.length}>
          {busy === 'apply' ? 'Applying…' : 'Apply background'}
        </Button>
      </Dialog.Footer>
    </form>
  </Dialog.Content>
</Dialog.Root>

<!-- Edit background dialog -->
<Dialog.Root open={editTarget !== null} onOpenChange={open => !open && !busy && (editTarget = null)}>
  <Dialog.Content>
    <Dialog.Header>
      <Dialog.Title>Edit background details</Dialog.Title>
      <Dialog.Description>Update the name or setting description used in prompts.</Dialog.Description>
    </Dialog.Header>
    <form class="space-y-3" onsubmit={saveEdit}>
      <div>
        <label class="mb-1 block text-xs text-muted-foreground" for="loc-edit-name">Name</label>
        <input
          id="loc-edit-name"
          bind:value={editName}
          disabled={!!busy}
          class="w-full rounded-md border border-input bg-background px-3 py-2 text-sm"
        />
      </div>
      <div>
        <label class="mb-1 block text-xs text-muted-foreground" for="loc-edit-desc">Description</label>
        <Textarea id="loc-edit-desc" bind:value={editDesc} rows={3} disabled={!!busy} />
      </div>
      <Dialog.Footer>
        <Button type="button" variant="outline" size="sm" disabled={!!busy} onclick={() => (editTarget = null)}>
          Cancel
        </Button>
        <Button type="submit" size="sm" disabled={!!busy}>
          {busy === 'edit' ? 'Saving…' : 'Save'}
        </Button>
      </Dialog.Footer>
    </form>
  </Dialog.Content>
</Dialog.Root>

<!-- Delete confirm dialog -->
<Dialog.Root open={deleteTarget !== null} onOpenChange={open => !open && !busy && (deleteTarget = null)}>
  <Dialog.Content>
    <Dialog.Header>
      <Dialog.Title>Delete background?</Dialog.Title>
      <Dialog.Description>
        {#if deleteUsageLoading}
          Checking where “{deleteTarget?.name}” is used…
        {:else if deleteUsageError}
          <span class="text-destructive">{deleteUsageError}</span>
        {:else if deleteUsage && !deleteUsage.can_delete}
          “{deleteTarget?.name}” is attached to {deleteUsage.uses.map(u => u.name).join(', ')}. Detaching it will unlink it from those references and remove it from the Library; existing rendered videos keep their files.
        {:else}
          “{deleteTarget?.name}” will be removed from the Library. Existing rendered videos keep their files.
        {/if}
      </Dialog.Description>
    </Dialog.Header>
    <Dialog.Footer>
      <Button type="button" variant="outline" size="sm" disabled={!!busy} onclick={() => (deleteTarget = null)}>
        Cancel
      </Button>
      {#if deleteUsageError && deleteTarget}
        <Button type="button" variant="outline" size="sm" disabled={deleteUsageLoading} onclick={() => deleteTarget && void prepareDelete(deleteTarget)}>
          Retry
        </Button>
      {/if}
      {#if deleteUsage && !deleteUsage.can_delete}
        <Button
          type="button"
          variant="destructive"
          size="sm"
          disabled={!!busy}
          onclick={() => confirmDelete(true)}
        >
          <Trash2 class="mr-1 size-3" />{busy === `delete-${deleteTarget?.id}` ? 'Detaching & deleting…' : 'Detach & delete'}
        </Button>
      {:else}
        <Button
          type="button"
          variant="destructive"
          size="sm"
          disabled={!!busy || deleteUsageLoading || !deleteUsage?.can_delete}
          onclick={() => confirmDelete(false)}
        >
          <Trash2 class="mr-1 size-3" />{busy === `delete-${deleteTarget?.id}` ? 'Deleting…' : 'Delete'}
        </Button>
      {/if}
    </Dialog.Footer>
  </Dialog.Content>
</Dialog.Root>
