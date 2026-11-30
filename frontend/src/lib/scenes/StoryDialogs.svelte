<script lang="ts">
  import { mediaUrl } from '$lib/api';
  import type { Asset, Character, Scene, ScriptFit, Shot } from '$lib/api-types';
  import { Button } from '$lib/components/ui/button';
  import * as Dialog from '$lib/components/ui/dialog';
  import ScriptFitReview from '$lib/scenes/ScriptFitReview.svelte';
  import { AlertTriangle, Images, Trash2 } from '@lucide/svelte';

  export interface ConfirmAction {
    title: string;
    message: string;
    run: () => void;
  }

  let {
    lightbox = $bindable<Asset | null>(null),
    storyFits = $bindable<ScriptFit[] | null>(null),
    confirmAction = $bindable<ConfirmAction | null>(null),
    deleteTarget = $bindable<Scene | null>(null),
    renameEpisodeTarget = $bindable<{ id: string; number: number; title: string } | null>(null),
    deleteEpisodeTarget = $bindable<{ id: string; number: number; title: string; sceneCount: number } | null>(null),
    characters,
    shotsByScene,
    busy,
    onapplied,
    onconfirmDelete,
    onconfirmRenameEpisode,
    onconfirmDeleteEpisode
  }: {
    lightbox: Asset | null;
    storyFits: ScriptFit[] | null;
    confirmAction: ConfirmAction | null;
    deleteTarget: Scene | null;
    renameEpisodeTarget?: { id: string; number: number; title: string } | null;
    deleteEpisodeTarget?: { id: string; number: number; title: string; sceneCount: number } | null;
    characters: Character[];
    shotsByScene: Record<string, Shot[]>;
    busy: Record<string, boolean>;
    onapplied: () => void | Promise<void>;
    onconfirmDelete: () => void | Promise<void>;
    onconfirmRenameEpisode?: (id: string, title: string) => void | Promise<void>;
    onconfirmDeleteEpisode?: (id: string, deleteScenes: boolean) => void | Promise<void>;
  } = $props();

  let episodeTitleDraft = $state('');
  let deleteEpisodeScenes = $state(true);
  $effect(() => {
    if (renameEpisodeTarget) episodeTitleDraft = renameEpisodeTarget.title;
  });
  $effect(() => {
    if (deleteEpisodeTarget) deleteEpisodeScenes = true;
  });
</script>

<Dialog.Root open={lightbox !== null} onOpenChange={open => !open && (lightbox = null)}>
  <Dialog.Content class="max-w-4xl">
    <Dialog.Header>
      <Dialog.Title class="flex items-center gap-2"><Images class="size-4" />Storyboard</Dialog.Title>
    </Dialog.Header>
    {#if lightbox}
      <img class="w-full rounded-lg" src={mediaUrl(lightbox.file_path)} alt="Storyboard" />
    {/if}
  </Dialog.Content>
</Dialog.Root>

<Dialog.Root open={storyFits !== null} onOpenChange={open => !open && (storyFits = null)}>
  <Dialog.Content class="max-h-[85vh] overflow-y-auto sm:max-w-2xl">
    <Dialog.Header>
      <Dialog.Title>Fit script to clips</Dialog.Title>
      <Dialog.Description>These scenes had lines that couldn't be said in their shots.</Dialog.Description>
    </Dialog.Header>
    {#if storyFits}
      <ScriptFitReview
        fits={storyFits}
        {characters}
        {onapplied}
        ondismiss={() => (storyFits = null)}
      />
    {/if}
  </Dialog.Content>
</Dialog.Root>

<!-- Destructive-action confirm (regenerate shots / re-expand / regenerate storyboard) -->
<Dialog.Root open={confirmAction !== null} onOpenChange={open => !open && (confirmAction = null)}>
  <Dialog.Content>
    <Dialog.Header>
      <Dialog.Title class="flex items-center gap-2">
        <AlertTriangle class="size-4 text-amber-500" />{confirmAction?.title}
      </Dialog.Title>
      <Dialog.Description>{confirmAction?.message}</Dialog.Description>
    </Dialog.Header>
    <Dialog.Footer>
      <Button variant="outline" size="sm" onclick={() => (confirmAction = null)}>Cancel</Button>
      <Button
        size="sm"
        onclick={() => {
          const a = confirmAction;
          confirmAction = null;
          a?.run();
        }}
      >
        Continue
      </Button>
    </Dialog.Footer>
  </Dialog.Content>
</Dialog.Root>

<Dialog.Root open={deleteTarget !== null} onOpenChange={open => !open && (deleteTarget = null)}>
  <Dialog.Content>
    <Dialog.Header>
      <Dialog.Title>
        Delete scene and its {(deleteTarget && shotsByScene[deleteTarget.id]?.length) ?? 0} shots?
      </Dialog.Title>
      <Dialog.Description>
        "{deleteTarget?.title}" and all of its shots will be permanently deleted.
        Rendered videos are kept.
      </Dialog.Description>
    </Dialog.Header>
    <Dialog.Footer>
      <Button variant="outline" size="sm" onclick={() => (deleteTarget = null)}>Cancel</Button>
      <Button variant="destructive" size="sm" disabled={busy[`delete-${deleteTarget?.id}`]} onclick={onconfirmDelete}>
        <Trash2 class="size-3 mr-1" />{busy[`delete-${deleteTarget?.id}`] ? 'Deleting…' : 'Delete'}
      </Button>
    </Dialog.Footer>
  </Dialog.Content>
</Dialog.Root>

<Dialog.Root open={renameEpisodeTarget !== null} onOpenChange={open => !open && (renameEpisodeTarget = null)}>
  <Dialog.Content>
    <Dialog.Header>
      <Dialog.Title>Rename episode {renameEpisodeTarget?.number ?? ''}</Dialog.Title>
      <Dialog.Description>Update the saved episode title shown in the story selector and Videos view.</Dialog.Description>
    </Dialog.Header>
    <form
      class="space-y-3"
      onsubmit={e => {
        e.preventDefault();
        if (renameEpisodeTarget && episodeTitleDraft.trim()) {
          void onconfirmRenameEpisode?.(renameEpisodeTarget.id, episodeTitleDraft.trim());
        }
      }}
    >
      <input
        aria-label="Episode title"
        maxlength="200"
        bind:value={episodeTitleDraft}
        class="w-full rounded-md border border-input bg-background px-3 py-2 text-sm"
        disabled={!!(renameEpisodeTarget && busy[`rename-script-${renameEpisodeTarget.id}`])}
      />
      <Dialog.Footer>
        <Button type="button" variant="outline" size="sm" onclick={() => (renameEpisodeTarget = null)}>Cancel</Button>
        <Button
          type="submit"
          size="sm"
          disabled={!episodeTitleDraft.trim() || !!(renameEpisodeTarget && busy[`rename-script-${renameEpisodeTarget.id}`])}
        >
          {renameEpisodeTarget && busy[`rename-script-${renameEpisodeTarget.id}`] ? 'Saving…' : 'Save title'}
        </Button>
      </Dialog.Footer>
    </form>
  </Dialog.Content>
</Dialog.Root>

<Dialog.Root open={deleteEpisodeTarget !== null} onOpenChange={open => !open && (deleteEpisodeTarget = null)}>
  <Dialog.Content>
    <Dialog.Header>
      <Dialog.Title>Delete episode “{deleteEpisodeTarget?.title}”?</Dialog.Title>
      <Dialog.Description>
        Remove this saved story script from the project. Existing rendered video files are kept.
      </Dialog.Description>
    </Dialog.Header>
    {#if deleteEpisodeTarget && deleteEpisodeTarget.sceneCount > 0}
      <label class="flex items-start gap-2 rounded-md border border-border px-3 py-2 text-xs">
        <input type="checkbox" class="mt-0.5" bind:checked={deleteEpisodeScenes} />
        <span>Also delete its {deleteEpisodeTarget.sceneCount} scene{deleteEpisodeTarget.sceneCount === 1 ? '' : 's'} and their shots</span>
      </label>
    {/if}
    <Dialog.Footer>
      <Button type="button" variant="outline" size="sm" onclick={() => (deleteEpisodeTarget = null)}>Cancel</Button>
      <Button
        type="button"
        variant="destructive"
        size="sm"
        disabled={!!(deleteEpisodeTarget && busy[`delete-script-${deleteEpisodeTarget.id}`])}
        onclick={() => {
          if (deleteEpisodeTarget) void onconfirmDeleteEpisode?.(deleteEpisodeTarget.id, deleteEpisodeScenes);
        }}
      >
        <Trash2 class="size-3 mr-1" />{deleteEpisodeTarget && busy[`delete-script-${deleteEpisodeTarget.id}`] ? 'Deleting…' : 'Delete episode'}
      </Button>
    </Dialog.Footer>
  </Dialog.Content>
</Dialog.Root>
