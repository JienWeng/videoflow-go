<script lang="ts">
  import type { Character } from '$lib/api-types';
  import { Button } from '$lib/components/ui/button';
  import * as Dialog from '$lib/components/ui/dialog';
  import { UPLOAD_LIMIT_HINT } from '$lib/upload-limits';
  import { X } from '@lucide/svelte';
  import { typeLabel } from './catalog';

  let {
    open,
    embedded,
    loaded,
    busy,
    createError,
    files = $bindable<FileList | null>(null),
    assetType = $bindable(''),
    characterId = $bindable(''),
    canonicalTypes,
    characters,
    onopenChange,
    onsubmit
  }: {
    open: boolean;
    embedded: boolean;
    loaded: boolean;
    busy: boolean;
    createError: string;
    files: FileList | null;
    assetType: string;
    characterId: string;
    canonicalTypes: string[];
    characters: Character[];
    onopenChange: (value: boolean) => void;
    onsubmit: (e: Event) => void;
  } = $props();
</script>

<Dialog.Root {open} onOpenChange={onopenChange}>
  <Dialog.Trigger>
    {#snippet child({ props })}
      <Button {...props} disabled={!loaded || busy}>{embedded ? 'Upload media' : 'Add assets'}</Button>
    {/snippet}
  </Dialog.Trigger>
  <Dialog.Content
    class="max-h-[90dvh] overflow-y-auto sm:max-w-lg"
    showCloseButton={false}
    overlayClass="bg-black/55 supports-backdrop-filter:backdrop-blur-none"
    onEscapeKeydown={e => {
      e.preventDefault();
      onopenChange(false);
    }}
    onInteractOutside={e => {
      e.preventDefault();
      onopenChange(false);
    }}
  >
    <Dialog.Header>
      <Dialog.Title>{embedded ? 'Upload media' : 'Add assets'}</Dialog.Title>
      <Dialog.Description class="sr-only">Upload files and optionally link them to a character.</Dialog.Description>
    </Dialog.Header>
    <form class="space-y-4" {onsubmit}>
      {#if createError}
        <p role="alert" class="text-sm text-destructive">{createError}</p>
      {/if}
      <div class="grid gap-4">
        <div class="min-w-[160px] flex-1">
          <label class="mb-1 block text-xs text-muted-foreground" for="file">Files</label>
          <p id="upload-limit" class="mb-2 text-xs text-muted-foreground">
            Images, video, audio and other reference files. {UPLOAD_LIMIT_HINT}
          </p>
          <input
            id="file"
            aria-describedby="upload-limit"
            type="file"
            multiple
            bind:files
            disabled={busy}
            class="block w-full rounded-md border border-input bg-background px-2 py-1.5 text-sm"
          />
        </div>
        <div class="min-w-[160px] flex-1">
          <label class="mb-1 block text-xs text-muted-foreground" for="type">Asset type</label>
          <select
            id="type"
            bind:value={assetType}
            disabled={busy}
            class="w-full rounded-md border border-input bg-background px-2 py-1.5 text-sm"
          >
            <option value="">Detect automatically</option>
            {#each canonicalTypes as t}
              <option value={t}>{typeLabel(t)}</option>
            {/each}
          </select>
        </div>
        <div class="min-w-[160px] flex-1">
          <label class="mb-1 block text-xs text-muted-foreground" for="char">Character (optional)</label>
          <select
            id="char"
            bind:value={characterId}
            disabled={busy}
            class="w-full rounded-md border border-input bg-background px-2 py-1.5 text-sm"
          >
            <option value="">No character</option>
            {#each characters as c}
              <option value={c.id}>{c.name}</option>
            {/each}
          </select>
        </div>
        <div class="flex justify-end gap-2">
          <Button type="button" variant="outline" disabled={busy} onclick={() => onopenChange(false)}>Cancel</Button>
          <Button type="submit" disabled={busy || !files?.length} size="sm">
            {busy ? 'Uploading…' : embedded ? 'Upload files' : 'Add assets'}
          </Button>
        </div>
      </div>
    </form>
    <Button
      type="button"
      variant="ghost"
      size="icon-sm"
      class="absolute right-2 top-2"
      aria-label="Close"
      disabled={busy}
      onclick={() => onopenChange(false)}
    >
      <X class="size-4" />
    </Button>
  </Dialog.Content>
</Dialog.Root>
