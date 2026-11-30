<script lang="ts">
  import { Button } from '$lib/components/ui/button';
  import * as Sheet from '$lib/components/ui/sheet';
  import type { CompositionManifest as Draft, CompositionRuntime } from '$lib/composition/types';
  import { Download } from '@lucide/svelte';

  let {
    open = $bindable(false),
    draft,
    busy,
    dirty,
    advancedDirty,
    revision,
    runtime,
    notice,
    rendered,
    snapshots,
    log,
    fmt,
    onsave,
    onrun
  }: {
    open: boolean;
    draft: Draft;
    busy: boolean;
    dirty: boolean;
    advancedDirty: boolean;
    revision: string;
    runtime: CompositionRuntime | null;
    notice: string;
    rendered: string;
    snapshots: string[];
    log: string;
    fmt: (t: number) => string;
    onsave: () => Promise<string | undefined>;
    onrun: (operation: string) => Promise<void>;
  } = $props();
</script>

<Sheet.Root bind:open>
  <Sheet.Content side="right" class="w-full max-w-md sm:max-w-md gap-0 bg-background p-0">
    <Sheet.Header class="border-b border-border px-4 py-3 pr-12">
      <Sheet.Title class="text-base font-semibold">Export video</Sheet.Title>
      <Sheet.Description class="sr-only">Save, verify, and render your composition video.</Sheet.Description>
    </Sheet.Header>
    <div class="min-h-0 flex-1 space-y-4 overflow-y-auto p-4">
      <p class="text-muted-foreground">
        {draft.width} × {draft.height} · {draft.fps} fps · {fmt(draft.duration)} · {draft.clips.length} clip{draft.clips.length === 1 ? '' : 's'}, {draft.audio.length} audio, {draft.captions.length} caption{draft.captions.length === 1 ? '' : 's'}
      </p>
      <ol class="space-y-3">
        <li class="space-y-1">
          <p class="font-medium">1. Save this edit</p>
          <Button variant={revision && !dirty ? 'outline' : 'default'} disabled={busy || advancedDirty} onclick={onsave}>
            {revision && !dirty ? 'Saved ✓' : 'Save edit'}
          </Button>
        </li>
        <li class="space-y-1">
          <p class="font-medium">2. Make the video file</p>
          <Button
            disabled={busy || !draft.clips.length || !runtime?.ready}
            onclick={async () => {
              const saved = dirty || !revision ? await onsave() : revision;
              if (saved) await onrun('render');
            }}
          >
            <Download class="size-4" />{busy ? 'Rendering…' : 'Render video'}
          </Button>
          <p class="text-xs text-muted-foreground">
            Free. Rendering runs on this server and adds the finished video to Videos → Edited videos and your Library.
          </p>
        </li>
      </ol>
      <details class="text-xs">
        <summary class="cursor-pointer text-muted-foreground">Check before rendering (optional)</summary>
        <div class="mt-2 flex flex-wrap gap-2">
          {#each [
            { id: 'snapshot', name: 'Preview frames' },
            { id: 'check', name: 'Test playback' },
            { id: 'lint', name: 'Check structure' }
          ] as op}
            <Button
              size="sm"
              variant="outline"
              disabled={busy || !revision || dirty || !runtime?.ready}
              onclick={() => onrun(op.id)}
            >
              {op.name}
            </Button>
          {/each}
        </div>
        <p class="mt-1 text-muted-foreground">Save first. These don't change your edit.</p>
      </details>
      <p role="status" class="text-sm">{notice}</p>
      {#if runtime && !runtime.ready}
        <div class="rounded-md border border-amber-500/50 p-3 text-xs">
          <p class="font-medium">Exporter needs setup</p>
          <p class="text-muted-foreground">{runtime.message}</p>
        </div>
      {/if}
      {#if rendered}
        <div class="space-y-2">
          <h3 class="font-medium">Your video</h3>
          <video controls src={rendered} class="mx-auto max-h-[55vh] max-w-full rounded-md bg-black">
            <track kind="captions" />
          </video>
          <a class="inline-flex items-center gap-2 underline underline-offset-4" href={rendered} download>
            Download video
          </a>
        </div>
      {/if}
      {#if snapshots.length}
        <div class="space-y-2">
          <h3 class="font-medium">Preview frames</h3>
          <div class="grid grid-cols-3 gap-2">
            {#each snapshots as snapshot}
              <img src={snapshot} alt="Frame from your edit" class="rounded" />
            {/each}
          </div>
        </div>
      {/if}
      {#if log}
        <details>
          <summary class="cursor-pointer text-xs text-muted-foreground">Technical details</summary>
          <pre class="mt-2 max-h-60 overflow-auto whitespace-pre-wrap rounded bg-muted p-2 text-xs">{log}</pre>
        </details>
      {/if}
    </div>
  </Sheet.Content>
</Sheet.Root>
