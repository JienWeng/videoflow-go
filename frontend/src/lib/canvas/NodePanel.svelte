<script lang="ts">
  import { errorMessage } from '$lib/errors';
  import { editOutputHref } from '$lib/editor/links';
  import NodeTools from './NodeTools.svelte';
  import RenderProgress from './RenderProgress.svelte';
  import AssetDescriptionEditor from '$lib/assets/AssetDescriptionEditor.svelte';
  import CharacterReferences from './CharacterReferences.svelte';
  import SceneSpokenScript from '$lib/scenes/SceneSpokenScript.svelte';
  import { changedFields } from '$lib/scenes/drafts';
  import { beforeNavigate } from '$app/navigation';
  import { untrack } from 'svelte';
  import type { Node } from '@xyflow/svelte';
  import { Button } from '$lib/components/ui/button';
  import { Input } from '$lib/components/ui/input';
  import { Label } from '$lib/components/ui/label';
  import { Textarea } from '$lib/components/ui/textarea';
  import { Badge } from '$lib/components/ui/badge';
  import { Separator } from '$lib/components/ui/separator';
  import { toast } from 'svelte-sonner';
  import { Captions, Clapperboard, History, RefreshCw, Sparkles, Star, Trash2, Upload, X } from '@lucide/svelte';
  import { APIError, get, put, patch, post, del, upload, mediaUrl, isImage, selectRenderOutput } from '$lib/api';
  import { uploadProblem } from '$lib/upload-limits';
  import type { Asset, Character, EditRevision, GraphNodeData, RenderJob, RenderOutput, Scene, Shot } from '$lib/api-types';

  type Trait = { name: string; value: string };
  /** One editable form for every node kind; each kind seeds only its own fields. */
  type NodeForm = {
    title?: string;
    summary?: string;
    duration?: number;
    aspect_ratio?: string;
    prompt?: string;
    camera?: string | null;
    movement?: string | null;
    shot_order?: number;
    name?: string;
    description?: string;
    updated_at?: string;
    character_id?: string | null;
    traits?: Trait[];
    review?: string;
    appearance?: string;
    personality?: string;
    visual_rules?: string;
    voice_rules?: string;
    sample_dialogue?: string;
  };
  type CharacterField =
    | 'name'
    | 'description'
    | 'appearance'
    | 'personality'
    | 'visual_rules'
    | 'voice_rules'
    | 'sample_dialogue';
  const CHARACTER_FIELDS: { key: CharacterField; label: string }[] = [
    { key: 'name', label: 'Name' },
    { key: 'description', label: 'Description' },
    { key: 'appearance', label: 'Appearance' },
    { key: 'personality', label: 'Personality' },
    { key: 'visual_rules', label: 'Visual rules (one per line)' },
    { key: 'voice_rules', label: 'Voice rules (one per line)' },
    { key: 'sample_dialogue', label: 'Sample dialogue' }
  ];

  let {
    node,
    onclose,
    onsaved,
    embedded = false,
    onopenscene,
    onopencharacterrefs
  }: {
    node: Node | null;
    onclose: () => void;
    onsaved: () => void;
    embedded?: boolean;
    onopenscene?: (id: string) => void;
    onopencharacterrefs?: (id: string) => void;
  } = $props();

  // The panel's own source of truth for which node it shows. It tracks the
  // `node` prop, EXCEPT when the form is dirty and the user cancels the
  // discard confirm — then the new selection is ignored and the panel keeps
  // the node being edited (we can't revert the parent's selection from here).
  // The panel is a plain fixed-position div (NOT a modal Sheet) so the canvas
  // underneath stays pannable/clickable while it is open.
  let shown = $state<Node | null>(null);

  const kind = $derived(String(shown?.data?.kind ?? ''));
  const data = $derived((shown?.data ?? {}) as GraphNodeData);

  // Editable form state, re-seeded whenever the selected node changes.
  let form = $state<NodeForm>({});
  // True once any form field was touched; reset on seed/save/refine/revert.
  let formDirty = $state(false);
  const markFormDirty = () => (formDirty = true);
  let saving = $state(false);
  let loadingRecord = $state(false),
    recordError = $state(''),
    recordReload = $state(0);
  let recordToken = 0;
  function retryRecord() {
    recordReload += 1;
  }
  let baseline = '';
  function remember() {
    untrack(() => {
      baseline = JSON.stringify(form);
    });
  }
  let refineInstruction = $state('');
  let refining = $state(false);
  let confirmingDelete = $state(false);
  let forceDetachDelete = $state(false);
  let deleting = $state(false);
  let confirmTimer: ReturnType<typeof setTimeout> | undefined;
  let showHistory = $state(false);
  let revisions = $state<EditRevision[]>([]);
  let reverting = $state('');

  // Output node action: make another take or select active take.
  let retrying = $state(false);
  let choosingTake = $state(false);
  let takeSiblings = $state<RenderOutput[]>([]);
  let assetFileOverride = $state<string | null>(null);
  let replacingImage = $state(false);
  let tweakingImage = $state(false);
  let tweakPrompt = $state('');
  let replaceInput = $state<HTMLInputElement | null>(null);

  export function canLeave() {
    if (saving || refining || reverting || deleting || replacingImage || tweakingImage) return false;
    return !formDirty || confirm('Discard unsaved changes?');
  }
  export function hasUnsavedChanges() {
    return formDirty;
  }
  beforeNavigate(({ cancel }) => {
    if (!canLeave()) cancel();
  });
  // Sync the `node` prop into `shown`, guarding unsaved edits on node-switch.
  // Design note: reverting the parent's selection on cancel is impractical
  // (selection lives in +page.svelte and there is no "reselect" callback), so
  // we accept confirm-then-discard semantics: proceed only on OK; on cancel
  // the incoming selection is simply ignored and the panel keeps `shown`.
  $effect(() => {
    const next = node;
    untrack(() => {
      if ((next?.id ?? null) === (shown?.id ?? null) && (formDirty || saving || next === shown)) return;
      if (!embedded && formDirty && shown && !canLeave()) return;
      shown = next;
    });
  });

  // Re-seed the form whenever the shown node changes.
  $effect(() => {
    void recordReload;
    const d = (shown?.data ?? {}) as GraphNodeData;
    const token = ++recordToken;
    recordError = '';
    loadingRecord = false;
    baseline = '';
    refineInstruction = '';
    confirmingDelete = false;
    forceDetachDelete = false;
    showHistory = false;
    revisions = [];
    formDirty = false;
    assetFileOverride = null;
    tweakPrompt = '';
    takeSiblings = [];
    if (shown && String(d.kind) === 'output') {
      const targetOutId = shown.id;
      get<RenderJob[]>('/render-jobs?include=outputs&summary=1')
        .then(jobs => {
          if (token !== recordToken) return;
          const job = jobs.find(j => j.outputs?.some(o => o.id === targetOutId));
          if (!job) return;
          const sid = job.scene_id;
          takeSiblings = sid
            ? jobs.filter(j => j.status === 'succeeded' && j.scene_id === sid).flatMap(j => j.outputs ?? [])
            : (job.outputs ?? []);
        })
        .catch(() => {});
    }
    if (shown && String(d.kind) === 'scene') {
      form = {
        title: String(d.label ?? ''),
        summary: d.summary ?? '',
        duration: d.duration ?? 0,
        aspect_ratio: d.aspect_ratio ?? ''
      };
    } else if (shown && String(d.kind) === 'shot') {
      form = {
        prompt: d.prompt ?? '',
        duration: d.duration ?? 0,
        camera: d.camera ?? '',
        movement: d.movement ?? '',
        shot_order: d.shot_order ?? 0
      };
    } else if (shown && String(d.kind) === 'asset') {
      form = {};
      loadingRecord = true;
      const id = shown.id;
      get<Asset>(`/assets/${id}`)
        .then(a => {
          if (token !== recordToken) return;
          form = {
            name: a.name,
            description: a.description ?? '',
            updated_at: a.updated_at,
            character_id: a.character_id,
            traits: Object.entries(a.metadata_json?.locked_traits ?? {}).map(([name, value]) => ({
              name,
              value: String(value)
            })),
            review: a.metadata_json?.consistency_review
          };
          remember();
        })
        .catch(e => {
          if (token === recordToken) recordError = errorMessage(e);
        })
        .finally(() => {
          if (token === recordToken) loadingRecord = false;
        });
    } else if (shown && String(d.kind) === 'character') {
      form = {};
      loadingRecord = true;
      const id = shown.id;
      get<Character>(`/characters/${id}`)
        .then(c => {
          if (token !== recordToken) return;
          form = {
            name: c.name,
            description: c.description ?? '',
            appearance: c.appearance ?? '',
            personality: c.personality ?? '',
            visual_rules: (c.visual_rules_json ?? []).join('\n'),
            voice_rules: (c.voice_rules_json ?? []).join('\n'),
            sample_dialogue: c.sample_dialogue ?? ''
          };
          remember();
        })
        .catch(e => {
          if (token === recordToken) recordError = errorMessage(e);
        })
        .finally(() => {
          if (token === recordToken) loadingRecord = false;
        });
    } else {
      form = {};
    }
    untrack(() => {
      if (!loadingRecord) remember();
    });
  });

  // Close requested via Escape or the X button. Dirty edits get a confirm;
  // a refused close simply does nothing (the panel never left the DOM).
  function requestClose() {
    if (formDirty && !confirm('Discard unsaved changes?')) return;
    formDirty = false;
    onclose();
  }

  function onWindowKeydown(e: KeyboardEvent) {
    if (e.key !== 'Escape' || !shown) return;
    // Bail when an overlay owns this Escape — e.g. the command palette (a
    // bits-ui Dialog) is open. Otherwise Escape over the palette would also
    // close this docked panel and pop a spurious "Discard unsaved changes?".
    // bits-ui calls preventDefault when it handles Escape to close a dialog;
    // the [role=dialog] check is the belt for any other open modal.
    if (e.defaultPrevented) return;
    if (typeof document !== 'undefined' && document.querySelector('[role="dialog"]')) return;
    requestClose();
  }

  async function fixAndRerender() {
    if (!shown) return;
    retrying = true;
    try {
      await post(`/outputs/${shown.id}/retry`);
      toast.success('New take started. Track it in Videos.');
      onsaved();
    } catch (err) {
      toast.error(errorMessage(err));
    } finally {
      retrying = false;
    }
  }

  async function chooseThisTake() {
    if (!shown || choosingTake) return;
    choosingTake = true;
    try {
      await selectRenderOutput(shown.id);
      takeSiblings = takeSiblings.map(o => ({ ...o, selected: o.id === shown!.id }));
      toast.success('Chosen take updated.');
      onsaved();
    } catch (err) {
      toast.error(errorMessage(err));
    } finally {
      choosingTake = false;
    }
  }

  function discard() {
    if (saving || refining) return;
    if (baseline) form = JSON.parse(baseline);
    formDirty = false;
  }

  async function save() {
    if (!shown) return;
    saving = true;
    try {
      if (kind === 'asset') {
        const traits: Record<string, string> = {};
        for (const row of form.traits ?? []) {
          const name = row.name.trim(),
            value = row.value.trim();
          if (!name || !value) throw Error('Each identity trait needs a name and value');
          if (Object.hasOwn(traits, name)) throw Error('Trait names must be unique');
          traits[name] = value;
        }
        const a = await patch<Asset>(`/assets/${shown.id}`, {
          expected_updated_at: form.updated_at,
          name: form.name,
          description: form.description,
          locked_traits: traits
        });
        form.updated_at = a.updated_at;
      } else if (kind === 'character') {
        if (!form.name?.trim()) throw Error('Character name is required');
        await patch(`/characters/${shown.id}`, {
          ...form,
          name: form.name.trim(),
          visual_rules_json: (form.visual_rules ?? '')
            .split('\n')
            .map(v => v.trim())
            .filter(Boolean),
          voice_rules_json: (form.voice_rules ?? '')
            .split('\n')
            .map(v => v.trim())
            .filter(Boolean)
        });
      } else if (kind === 'scene') {
        await patch(
          `/scenes/${shown.id}`,
          changedFields(
            {
              title: form.title,
              summary: form.summary,
              duration: Number(form.duration),
              aspect_ratio: form.aspect_ratio
            },
            JSON.parse(baseline || '{}')
          )
        );
      } else if (kind === 'shot') {
        await patch(
          `/shots/${shown.id}`,
          changedFields(
            {
              prompt: form.prompt,
              duration: Number(form.duration),
              camera: form.camera,
              movement: form.movement,
              shot_order: Number(form.shot_order)
            },
            JSON.parse(baseline || '{}')
          )
        );
      }
      formDirty = false;
      remember();
      toast.success('Saved');
      onsaved();
    } catch (err) {
      toast.error(errorMessage(err));
    } finally {
      saving = false;
    }
  }

  async function refine() {
    if (!shown || !refineInstruction.trim()) return;
    refining = true;
    try {
      if (kind === 'scene') {
        const r = await post<{ scene: Scene; note?: string }>(`/scenes/${shown.id}/refine`, {
          instruction: refineInstruction.trim()
        });
        form = {
          title: r.scene.title ?? '',
          summary: r.scene.summary ?? '',
          duration: r.scene.duration ?? 0,
          aspect_ratio: r.scene.aspect_ratio ?? ''
        };
        toast.success(r.note || 'Refined');
      } else if (kind === 'shot') {
        const r = await post<{ shot: Shot; note?: string }>(`/shots/${shown.id}/refine`, {
          instruction: refineInstruction.trim()
        });
        form = {
          prompt: r.shot.prompt ?? '',
          duration: r.shot.duration ?? 0,
          camera: r.shot.camera ?? '',
          movement: r.shot.movement ?? '',
          shot_order: r.shot.shot_order ?? 0
        };
        toast.success(r.note || 'Refined');
      }
      refineInstruction = '';
      formDirty = false;
      remember(); // form now mirrors the server-side refined entity
      onsaved();
    } catch (err) {
      toast.error(errorMessage(err));
    } finally {
      refining = false;
    }
  }

  function seedForm(e: Partial<Scene & Shot>) {
    formDirty = false;
    if (kind === 'scene') {
      form = {
        title: e.title ?? '',
        summary: e.summary ?? '',
        duration: e.duration ?? 0,
        aspect_ratio: e.aspect_ratio ?? ''
      };
    } else if (kind === 'shot') {
      form = {
        prompt: e.prompt ?? '',
        duration: e.duration ?? 0,
        camera: e.camera ?? '',
        movement: e.movement ?? '',
        shot_order: e.shot_order ?? 0
      };
    }
  }

  async function toggleHistory() {
    if (!shown) return;
    showHistory = !showHistory;
    if (!showHistory) return;
    try {
      revisions = await get<EditRevision[]>(`/${kind}s/${shown.id}/revisions`);
    } catch (err) {
      toast.error(errorMessage(err));
    }
  }

  async function revert(revisionId: string) {
    if (!shown) return;
    reverting = revisionId;
    try {
      const entity = await post<Partial<Scene & Shot>>(`/revisions/${revisionId}/revert`);
      seedForm(entity);
      remember();
      revisions = await get<EditRevision[]>(`/${kind}s/${shown.id}/revisions`);
      toast.success('Reverted');
      onsaved();
    } catch (err) {
      toast.error(errorMessage(err));
    } finally {
      reverting = '';
    }
  }

  async function deleteAsset() {
    if (!shown) return;
    if (!confirmingDelete) {
      confirmingDelete = true;
      forceDetachDelete = false;
      clearTimeout(confirmTimer);
      confirmTimer = setTimeout(() => {
        confirmingDelete = false;
        forceDetachDelete = false;
      }, 3000);
      return;
    }
    clearTimeout(confirmTimer);
    deleting = true;
    try {
      const r = await del<{ detached_from?: number }>(
        `/assets/${encodeURIComponent(shown.id)}${forceDetachDelete ? '?force=1' : ''}`
      );
      toast.success(
        r.detached_from
          ? `Asset deleted (detached from ${r.detached_from} place${r.detached_from === 1 ? '' : 's'}).`
          : 'Asset deleted.'
      );
      forceDetachDelete = false;
      confirmingDelete = false;
      onsaved();
      onclose();
    } catch (err) {
      if (err instanceof APIError && err.status === 409 && !forceDetachDelete) {
        forceDetachDelete = true;
        confirmingDelete = true;
        clearTimeout(confirmTimer);
        confirmTimer = setTimeout(() => {
          confirmingDelete = false;
          forceDetachDelete = false;
        }, 5000);
        toast.info('This asset is attached in the project. Click Detach & delete to unlink and remove it.');
      } else {
        forceDetachDelete = false;
        confirmingDelete = false;
        toast.error(errorMessage(err));
      }
    } finally {
      deleting = false;
    }
  }

  async function replaceAssetImage(file: File) {
    if (!shown || replacingImage || tweakingImage) return;
    const problem = uploadProblem([file]);
    if (problem) {
      toast.error(problem);
      return;
    }
    replacingImage = true;
    try {
      const formData = new FormData();
      formData.append('file', file);
      const updated = await upload<Asset>(`/assets/${encodeURIComponent(shown.id)}/replace-file`, formData);
      assetFileOverride = updated.file_path ?? null;
      if (updated.updated_at) form.updated_at = updated.updated_at;
      toast.success('Image replaced everywhere this asset is used.');
      onsaved();
    } catch (err) {
      toast.error(errorMessage(err));
    } finally {
      replacingImage = false;
    }
  }

  async function tweakAssetImage() {
    const instruction = tweakPrompt.trim();
    if (!shown || !instruction || replacingImage || tweakingImage) return;
    tweakingImage = true;
    try {
      const updated = await post<Asset>(`/assets/${encodeURIComponent(shown.id)}/tweak`, { instruction });
      assetFileOverride = updated.file_path ?? null;
      if (updated.updated_at) form.updated_at = updated.updated_at;
      tweakPrompt = '';
      toast.success('Image tweaked in place.');
      onsaved();
    } catch (err) {
      toast.error(errorMessage(err));
    } finally {
      tweakingImage = false;
    }
  }

  const videoSrc = $derived(
    kind === 'output'
      ? mediaUrl(data.captioned_path || data.video_path)
      : kind === 'final_video'
        ? mediaUrl(data.file_path)
        : null
  );
  const currentAssetPath = $derived(assetFileOverride ?? data.file_path);
  const imageSrc = $derived(kind === 'asset' && isImage(currentAssetPath) ? mediaUrl(currentAssetPath) : null);
</script>

<svelte:window onkeydown={onWindowKeydown} />

{#if shown}
  <!-- Docked overlay card: absolutely positioned INSIDE the canvas pane (its
    parent is `relative`), top-right with a small inset and a capped height.
    Deliberately NOT a viewport-fixed full-height slab — that used to cover the
    chat composer + selection chips and the minimap. As an in-pane card the
    canvas stays pannable behind/around it, the chat stays reachable, and
    clicking another node just switches the panel. -->
  <aside
    class={embedded
      ? 'relative flex h-full min-h-0 flex-col gap-4 text-sm'
      : 'bg-popover text-popover-foreground absolute right-3 top-3 z-40 flex max-h-[calc(100%-12rem)] w-[340px] max-w-[calc(100%-1.5rem)] flex-col gap-4 rounded-lg border border-border text-sm shadow-xl'}
    aria-label="{kind} details"
    data-testid="node-panel"
  >
    <header class="flex flex-col gap-1.5 p-4 pb-0">
      <h2 class="font-semibold capitalize">{kind.replace('_', ' ')}</h2>
      <p class="text-muted-foreground truncate">{data.label}</p>
    </header>
    <Button
      variant="ghost"
      size="icon-sm"
      class="absolute top-2 right-2"
      onclick={requestClose}
    >
      <X />
      <span class="sr-only">Close</span>
    </Button>

    <div class="flex min-h-0 flex-col gap-4 overflow-y-auto px-4 pb-4">
      {#if shown}<NodeTools {kind} id={shown.id} {data}/>{/if}
      {#if kind === 'scene'}
        <div class="grid gap-1.5">
          <Label for="np-title">Title</Label>
          <Input id="np-title" bind:value={form.title} oninput={markFormDirty} />
        </div>
        <div class="grid gap-1.5">
          <Label for="np-summary">Summary</Label>
          <Textarea id="np-summary" rows={4} bind:value={form.summary} oninput={markFormDirty} />
        </div>
        <div class="grid grid-cols-2 gap-3">
          <div class="grid gap-1.5">
            <Label for="np-duration">Duration (s)</Label>
            <Input id="np-duration" type="number" bind:value={form.duration} oninput={markFormDirty} />
          </div>
          <div class="grid gap-1.5">
            <Label for="np-aspect">Aspect ratio</Label>
            <Input id="np-aspect" bind:value={form.aspect_ratio} oninput={markFormDirty} />
          </div>
        </div>
        <div class="flex gap-2">
          <Input placeholder="Tell AI what to change…" bind:value={refineInstruction} />
          <Button variant="outline" onclick={refine} disabled={refining || !refineInstruction.trim()}>
            <Sparkles class="size-4 mr-1" />{refining ? 'Refining…' : 'AI refine'}
          </Button>
        </div>
        <div class="flex items-center gap-2">
          <Button variant="outline" onclick={discard} disabled={saving||!formDirty}>Cancel</Button>
          <Button class="flex-1" onclick={save} disabled={saving||!formDirty}>{saving ? 'Saving…' : 'Save'}</Button>
          {#if formDirty}
            <Badge variant="outline" class="text-muted-foreground">unsaved</Badge>
          {/if}
        </div>
        {#if shown}<SceneSpokenScript sceneId={shown.id} onchanged={onsaved} />{/if}
      {:else if kind === 'shot'}
        <div class="grid gap-1.5">
          <Label for="np-prompt">Prompt</Label>
          <Textarea id="np-prompt" rows={5} bind:value={form.prompt} oninput={markFormDirty} />
        </div>
        <div class="grid grid-cols-2 gap-3">
          <div class="grid gap-1.5">
            <Label for="np-shot-duration">Duration (s)</Label>
            <Input id="np-shot-duration" type="number" bind:value={form.duration} oninput={markFormDirty} />
          </div>
          <div class="grid gap-1.5">
            <Label for="np-order">Order</Label>
            <Input id="np-order" type="number" bind:value={form.shot_order} oninput={markFormDirty} />
          </div>
        </div>
        <div class="grid gap-1.5">
          <Label for="np-camera">Camera</Label>
          <Input id="np-camera" bind:value={form.camera} oninput={markFormDirty} />
        </div>
        <div class="grid gap-1.5">
          <Label for="np-movement">Movement</Label>
          <Input id="np-movement" bind:value={form.movement} oninput={markFormDirty} />
        </div>
        <div class="flex gap-2">
          <Input placeholder="Tell AI what to change…" bind:value={refineInstruction} />
          <Button variant="outline" onclick={refine} disabled={refining || !refineInstruction.trim()}>
            <Sparkles class="size-4 mr-1" />{refining ? 'Refining…' : 'AI refine'}
          </Button>
        </div>
        <div class="flex items-center gap-2">
          <Button variant="outline" onclick={discard} disabled={saving||!formDirty}>Cancel</Button>
          <Button class="flex-1" onclick={save} disabled={saving||!formDirty}>{saving ? 'Saving…' : 'Save'}</Button>
          {#if formDirty}
            <Badge variant="outline" class="text-muted-foreground">unsaved</Badge>
          {/if}
        </div>
      {:else if kind === 'output'}
        {#if videoSrc}
          <!-- svelte-ignore a11y_media_has_caption -->
          <!-- Capped height so portrait videos don't push the actions below the fold. -->
          <video controls src={videoSrc} class="mx-auto max-h-64 w-full rounded-md border border-border object-contain"></video>
        {:else}
          <p class="text-sm text-muted-foreground">No video file available.</p>
        {/if}


        <div class="text-xs text-muted-foreground">
          {#if data.captioned_path}<p class="truncate">Captioned: {data.captioned_path}</p>{/if}
          {#if data.video_path}<p class="truncate">Video: {data.video_path}</p>{/if}
        </div>

        {#if takeSiblings.length > 1 && shown}
          {@const isSelected = takeSiblings.some(o => o.id === shown!.id && o.selected)}
          <div class="flex items-center justify-between gap-2 rounded-md border border-border/70 bg-muted/20 p-2 text-xs">
            <span class="text-muted-foreground">{takeSiblings.length} takes for this scene</span>
            {#if isSelected}
              <Badge class="gap-1"><Star class="size-3 fill-current" />Chosen take</Badge>
            {:else}
              <Button size="sm" variant="outline" disabled={choosingTake} onclick={() => void chooseThisTake()}>
                <Star class="size-3 mr-1" />{choosingTake ? 'Saving…' : 'Choose this take'}
              </Button>
            {/if}
          </div>
        {/if}

        <Separator />

        <div class="grid gap-1.5">
          <Label>Not happy with this take?</Label>
          <p class="text-xs text-muted-foreground">Make a new version from the same scene setup. This is a paid video call.</p>
          <Button
            variant="outline"
            size="sm"
            class="justify-self-start"
            disabled={retrying}
            onclick={() => {
              if (window.confirm('Make another take of this scene? This uses one paid video call with the same settings.'))
                void fixAndRerender();
            }}>
            <RefreshCw class="size-4 mr-1 {retrying ? 'animate-spin' : ''}" />{retrying ? 'Submitting…' : 'Make another take'}
          </Button>
        </div>

        <Separator />

        <div class="grid gap-1.5">
          <Label>Captions</Label>
          <Button variant="outline" size="sm" href={editOutputHref(shown.id)}>
            <Captions class="size-4 mr-1" />
            Add captions in Edit video
          </Button>
          <p class="text-xs text-muted-foreground">
            Edit video makes captions from the script, timed to the clip's sound.
          </p>
        </div>
      {:else if kind === 'asset'}
        {#if form.character_id&&data.asset_type==='character_reference'&&onopencharacterrefs}<Button
          variant="outline"
          onclick={()=>onopencharacterrefs?.(form.character_id ?? '')}>Character reference images</Button>{/if}
        {#if imageSrc}
          <img src={imageSrc} alt={String(data.label ?? '')} class="w-full rounded-md border border-border object-cover" />
          <div class="rounded-md border border-border/70 bg-muted/20 p-2.5 space-y-2">
            <div class="flex items-center justify-between gap-2">
              <div>
                <div class="text-xs font-medium">Update image</div>
                <div class="text-[11px] text-muted-foreground">Keeps scene &amp; canvas links</div>
              </div>
              <input
                bind:this={replaceInput}
                type="file"
                accept="image/png,image/jpeg,image/gif,image/webp"
                class="hidden"
                onchange={(e) => {
                  const f = e.currentTarget.files?.[0];
                  e.currentTarget.value = '';
                  if (f) void replaceAssetImage(f);
                }}
              />
              <Button
                variant="outline"
                size="sm"
                class="h-7 px-2 text-xs"
                disabled={replacingImage || tweakingImage || deleting || saving}
                onclick={() => replaceInput?.click()}
              >
                <Upload class="size-3.5 mr-1" />{replacingImage ? 'Replacing…' : 'Replace'}
              </Button>
            </div>
            <div class="flex gap-1.5">
              <Input
                class="h-7 text-xs"
                placeholder="AI tweak (e.g. warmer sunset light)…"
                disabled={replacingImage || tweakingImage || deleting || saving}
                bind:value={tweakPrompt}
                onkeydown={(e) => e.key === 'Enter' && tweakPrompt.trim() && void tweakAssetImage()}
              />
              <Button
                variant="outline"
                size="sm"
                class="h-7 px-2 text-xs shrink-0"
                disabled={replacingImage || tweakingImage || deleting || saving || !tweakPrompt.trim()}
                onclick={() => void tweakAssetImage()}
              >
                <Sparkles class="size-3.5 mr-1" />{tweakingImage ? 'Tweaking…' : 'AI tweak'}
              </Button>
            </div>
          </div>
        {/if}
        <div class="grid gap-2 text-sm">
          <div class="flex justify-between gap-2">
            <span class="text-muted-foreground">Type</span>
            <span>{data.asset_type}</span>
          </div>
          <div class="flex justify-between gap-2">
            <span class="text-muted-foreground">File</span>
            <span class="truncate">{currentAssetPath}</span>
          </div>
        </div>
        {#if loadingRecord}<p role="status">Loading identity…</p>{:else if recordError}<div role="alert" class="flex flex-wrap items-center gap-2 text-sm text-destructive"><span>{recordError}</span><Button size="sm" variant="outline" onclick={retryRecord}>Retry</Button></div>{:else}
          <div class="space-y-3"><Label for="np-asset-name">Asset name</Label><Input
            id="np-asset-name"
            bind:value={form.name}
            oninput={markFormDirty}/><AssetDescriptionEditor
            bind:value={form.description}
            onchange={markFormDirty}/><h3 class="font-medium">Identity locks</h3><p
              class="text-xs text-muted-foreground">Keep defining details consistent, such as color: red or vehicle: car.</p>
          {#each form.traits??[] as trait,i}<div class="grid grid-cols-[1fr_1fr_auto] gap-2"><Input
            aria-label={'Trait name '+(i+1)}
            bind:value={trait.name}
            oninput={markFormDirty}
            placeholder="Color" /><Input
            aria-label={'Trait value '+(i+1)}
            bind:value={trait.value}
            oninput={markFormDirty}
            placeholder="Red" /><Button
            variant="ghost"
            aria-label={'Remove trait '+(i+1)}
            onclick={()=>{form.traits?.splice(i,1);markFormDirty()}}><X class="size-4" /></Button></div>{/each}
          <Button
            variant="outline"
            disabled={(form.traits?.length??0)>=32}
            onclick={()=>{(form.traits ??= []).push({name:'',value:''});markFormDirty()}}>Add identity trait</Button>
          <div class="flex gap-2"><Button onclick={save} disabled={saving||!formDirty}>{saving?'Saving…':'Save asset details'}</Button><Button
            variant="outline"
            onclick={discard}
            disabled={!formDirty||saving}>Cancel</Button></div></div>
        {/if}

        <Button variant="destructive" class="hover:text-foreground" onclick={deleteAsset} disabled={deleting}>
          <Trash2 class="size-4 mr-1" />
          {deleting ? 'Deleting…' : forceDetachDelete ? 'Detach & delete' : confirmingDelete ? 'Confirm delete' : 'Delete asset'}
        </Button>
      {:else if kind === 'final_video'}
        <!-- svelte-ignore a11y_media_has_caption -->
        <video controls src={videoSrc} class="mx-auto max-h-64 w-full rounded-md border border-border object-contain"></video>
        <div class="space-y-1 text-sm">
          <p class="font-medium">Joined from, in order</p>
          <ol class="list-decimal space-y-0.5 pl-5 text-muted-foreground">{#each data.scene_titles ?? [] as title}<li>{title}</li>{/each}</ol>
          <p class="text-xs text-muted-foreground">Exported {new Date(data.created_at ?? "").toLocaleString()}. Only the newest export of an episode is shown here; older ones are in Videos.</p>
        </div>
      {:else if kind === 'render_job'}
        <RenderProgress id={shown.id} initialStatus={String(data.status??'pending')}/>
      {:else if kind === 'character'}
        <CharacterReferences characterId={shown!.id} disabled={formDirty||saving||loadingRecord||!!recordError} onchanged={onsaved}/>
        {#if loadingRecord}<p role="status">Loading character…</p>{:else if recordError}<div role="alert" class="flex flex-wrap items-center gap-2 text-sm text-destructive"><span>{recordError}</span><Button size="sm" variant="outline" onclick={retryRecord}>Retry</Button></div>{:else}
          {#each CHARACTER_FIELDS as field}
            <div class="grid gap-1.5"><Label for={'np-character-'+field.key}>{field.label}</Label><Textarea
              id={'np-character-'+field.key}
              rows={field.key==='name'?1:3}
              bind:value={form[field.key]}
              oninput={markFormDirty} /></div>
          {/each}
          <div class="flex gap-2"><Button
            class="flex-1"
            onclick={save}
            disabled={saving||!formDirty}>{saving?'Saving…':'Save character'}</Button><Button
            variant="outline"
            disabled={saving||!formDirty}
            onclick={discard}>Cancel</Button></div>
        {/if}

      {/if}

      {#if kind === 'scene' || kind === 'shot'}
        <div class="grid gap-2 border-t border-border pt-3">
          <Button variant="ghost" size="sm" class="justify-start" onclick={toggleHistory}>
            <History class="size-4 mr-1" />
            {showHistory ? 'Hide history' : 'History'}
          </Button>
          {#if showHistory}
            {#if revisions.length === 0}
              <p class="px-2 text-xs text-muted-foreground">No edits recorded yet.</p>
            {:else}
              {#each revisions as rev (rev.id)}
                <div class="flex items-center justify-between gap-2 rounded-md border border-border px-2 py-1.5">
                  <div class="min-w-0 text-xs">
                    <p class="truncate font-medium">Saved version of this {kind}</p>
                    <p class="text-muted-foreground">
                      {new Date(rev.created_at).toLocaleString()}
                    </p>
                  </div>
                  <Button
                    variant="outline"
                    size="sm"
                    onclick={() => revert(rev.id)}
                    disabled={reverting !== ''}
                  >
                    {reverting === rev.id ? 'Reverting…' : 'Revert'}
                  </Button>
                </div>
              {/each}
            {/if}
          {/if}
        </div>
      {/if}
    </div>
  </aside>
{/if}
