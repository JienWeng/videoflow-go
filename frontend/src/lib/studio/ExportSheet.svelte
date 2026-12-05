<script lang="ts">
  import { Button } from '$lib/components/ui/button';
  import * as Sheet from '$lib/components/ui/sheet';
  import type { CompositionManifest as Draft, CompositionRuntime } from '$lib/composition/types';
  import { Download, Square } from '@lucide/svelte';

  let {
    open = $bindable(false),
    draft,
    busy,
    exporting = false,
    dirty,
    advancedDirty,
    revision,
    runtime,
    notice,
    error = '',
    needsApproval = false,
    approving = false,
    recheckingRuntime = false,
    rendered,
    snapshots,
    log,
    fmt,
    onsave,
    onrun,
    oncancelExport,
    onapprove,
    onrecheckRuntime,
    onexportSubtitles
  }: {
    open: boolean;
    draft: Draft;
    busy: boolean;
    exporting?: boolean;
    dirty: boolean;
    advancedDirty: boolean;
    revision: string;
    runtime: CompositionRuntime | null;
    notice: string;
    error?: string;
    needsApproval?: boolean;
    approving?: boolean;
    recheckingRuntime?: boolean;
    rendered: string;
    snapshots: string[];
    log: string;
    fmt: (t: number) => string;
    onsave: () => Promise<string | undefined>;
    onrun: (operation: string) => Promise<void>;
    oncancelExport?: () => Promise<void> | void;
    onapprove?: () => Promise<void> | void;
    onrecheckRuntime?: () => Promise<void> | void;
    onexportSubtitles?: (format: 'srt' | 'vtt', language?: string) => Promise<void> | void;
  } = $props();
  let captionLanguage = $state('');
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
          {#if advancedDirty}
            <p class="text-xs text-amber-700 dark:text-amber-300">Apply unsaved Advanced JSON edits in Properties → Video settings before saving.</p>
          {/if}
        </li>
        <li class="space-y-1">
          <p class="font-medium">2. Make the video file</p>
          <div class="flex flex-wrap items-center gap-2">
            <Button
              disabled={busy || exporting || !draft.clips.length || !runtime?.ready || advancedDirty}
              onclick={async () => {
                const saved = dirty || !revision ? await onsave() : revision;
                if (saved) await onrun('render');
              }}
            >
              <Download class="size-4" />{busy || exporting ? 'Rendering…' : 'Render video'}
            </Button>
            {#if exporting && oncancelExport}
              <Button variant="outline" size="sm" onclick={() => void oncancelExport()}>
                <Square class="size-3.5 fill-current" />Stop export
              </Button>
            {/if}
          </div>
          {#if !draft.clips.length}
            <p class="text-xs text-muted-foreground">Add at least one clip to the timeline before rendering.</p>
          {:else if runtime && !runtime.ready}
            <p class="text-xs text-muted-foreground">Exporter setup below must pass before rendering.</p>
          {/if}
          <p class="text-xs text-muted-foreground">
            Free. Rendering runs on this server and adds the finished video to Videos → Edited videos and your Library.
          </p>
        </li>
        {#if onexportSubtitles && (draft.captions.length || (draft.caption_variants?.length ?? 0) > 0)}
          <li class="space-y-2">
            <p class="font-medium">Subtitles (SRT / VTT)</p>
            <div class="flex flex-wrap items-center gap-2">
              {#if (draft.caption_variants?.length ?? 0) > 0}
                <select
                  aria-label="Subtitle language"
                  class="rounded-md border border-border bg-background px-2 py-1.5 text-xs"
                  bind:value={captionLanguage}
                >
                  <option value="">Default captions</option>
                  {#each draft.caption_variants ?? [] as variant (variant.language)}
                    <option value={variant.language}>{variant.language}</option>
                  {/each}
                </select>
              {/if}
              <Button
                size="sm"
                variant="outline"
                disabled={busy || advancedDirty || (!draft.captions.length && !captionLanguage)}
                onclick={() => void onexportSubtitles('srt', captionLanguage)}
              >
                Download SRT
              </Button>
              <Button
                size="sm"
                variant="outline"
                disabled={busy || advancedDirty || (!draft.captions.length && !captionLanguage)}
                onclick={() => void onexportSubtitles('vtt', captionLanguage)}
              >
                Download VTT
              </Button>
            </div>
          </li>
        {/if}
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
        <p class="mt-1 text-muted-foreground">{!revision || dirty ? 'Save your edit above first. ' : ''}These checks do not change your edit.</p>
      </details>
      {#if error}
        <div role="alert" class="space-y-2 rounded-md border border-destructive/50 bg-destructive/10 p-3 text-xs text-destructive">
          <p>{error}</p>
          {#if needsApproval && onapprove}
            <Button size="sm" variant="outline" disabled={busy || approving} onclick={onapprove}>
              {approving ? 'Approving…' : 'Approve all passed clips & render'}
            </Button>
          {/if}
        </div>
      {/if}
      {#if notice}<p role="status" class="text-sm">{notice}</p>{/if}
      {#if runtime && !runtime.ready}
        <div class="space-y-2 rounded-md border border-amber-500/50 p-3 text-xs">
          <p class="font-medium">Exporter needs setup</p>
          <p class="text-muted-foreground">{runtime.message}</p>
          {#if onrecheckRuntime}
            <Button size="sm" variant="outline" disabled={recheckingRuntime} onclick={onrecheckRuntime}>
              {recheckingRuntime ? 'Checking…' : 'Re-check exporter'}
            </Button>
          {/if}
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
