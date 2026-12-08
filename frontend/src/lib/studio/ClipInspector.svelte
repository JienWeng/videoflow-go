<script lang="ts">
  import { Button } from '$lib/components/ui/button';
  import { defaults } from '$lib/composition/edits';
  import type { ClipAdjustments, CompositionManifest as Draft, CompositionSource } from '$lib/composition/types';
  import { Copy, Mic, Scissors, Trash2, Upload } from '@lucide/svelte';

  let {
    draft = $bindable(),
    selTrack,
    selIndex,
    advanced = $bindable(''),
    advancedDirty = $bindable(false),
    visualSources = [],
    busy = false,
    assetName,
    fitLength,
    invalidate,
    adjust,
    splitSelected,
    duplicateSelected,
    move,
    deleteSelected,
    onReplaceMedia,
    onUploadReplace,
    onReplaceClipVoice,
    onDeselect,
    dimensions,
    applyAdvanced
  }: {
    draft: Draft;
    selTrack: 'clips' | 'audio' | 'captions' | '';
    selIndex: number;
    advanced: string;
    advancedDirty: boolean;
    visualSources?: CompositionSource[];
    busy?: boolean;
    assetName: (id: string) => string;
    fitLength: () => void;
    invalidate: () => void;
    adjust: (index: number, key: string, value: string) => void;
    splitSelected: () => void;
    duplicateSelected: () => void;
    move: (index: number, direction: number) => void;
    deleteSelected: () => void;
    onReplaceMedia?: (index: number, assetId: string) => void;
    onUploadReplace?: (index: number, file: File) => void;
    onReplaceClipVoice?: (clipId: string) => void;
    onDeselect?: () => void;
    dimensions: (value: string) => void;
    applyAdvanced: () => void;
  } = $props();

  const labelCls = 'grid gap-1 text-xs font-medium';
  const fieldCls =
    'w-full min-w-0 min-h-9 rounded-md border border-border bg-background px-2 py-1.5 text-sm font-normal text-foreground tabular-nums';
  const rangeCls = 'w-full accent-primary';
  const kbdCls = 'rounded border border-border px-1 text-[11px]';
</script>

<div class="min-h-0 flex-1 space-y-4 overflow-y-auto p-3">
  {#if selTrack && selIndex >= 0 && onDeselect}
    <div class="flex items-center justify-between gap-2 border-b border-border/60 pb-2 text-xs">
      <span class="text-muted-foreground">Press Esc or click empty track to deselect</span>
      <Button size="sm" variant="ghost" class="h-7 shrink-0 px-2 text-xs" onclick={onDeselect}>Video settings</Button>
    </div>
  {/if}
  {#if selTrack === 'clips' && selIndex >= 0}
    <div>
      <p class="text-xs text-muted-foreground">Video clip</p>
      <h3 class="truncate font-medium" title={assetName(draft.clips[selIndex].asset_id)}>
        {assetName(draft.clips[selIndex].asset_id)}
      </h3>
    </div>
    {#if onReplaceMedia || onUploadReplace || (onReplaceClipVoice && String(draft.clips[selIndex].asset_id).startsWith('output-'))}
      <div class="space-y-2 rounded-md border border-border bg-muted/20 p-2.5">
        <p class="text-[11px] font-semibold uppercase tracking-wide text-muted-foreground">Swap clip media or voice</p>
        {#if onReplaceMedia && visualSources.length}
          <label class={labelCls}>
            Replace media in slot
            <select
              class={fieldCls}
              disabled={busy}
              value={draft.clips[selIndex].asset_id}
              onchange={e => {
                const nextId = e.currentTarget.value;
                if (nextId && nextId !== draft.clips[selIndex].asset_id) {
                  onReplaceMedia?.(selIndex, nextId);
                }
              }}
            >
              {#each visualSources as src (src.id)}
                <option value={src.id}>{src.name} ({src.media_kind})</option>
              {/each}
            </select>
          </label>
        {/if}
        <div class="flex flex-wrap gap-1.5">
          {#if onUploadReplace}
            <label
              class="inline-flex h-8 flex-1 cursor-pointer items-center justify-center gap-1.5 rounded-md border border-input bg-background px-2.5 text-xs font-medium hover:bg-accent {busy ? 'pointer-events-none opacity-50' : ''}"
            >
              <Upload class="size-3.5" />Upload file
              <input
                type="file"
                accept="image/*,video/*"
                class="sr-only"
                disabled={busy}
                onchange={e => {
                  const inputEl = e.currentTarget as HTMLInputElement;
                  const file = inputEl.files?.[0];
                  inputEl.value = '';
                  if (file) onUploadReplace?.(selIndex, file);
                }}
              />
            </label>
          {/if}
          {#if onReplaceClipVoice && String(draft.clips[selIndex].asset_id).startsWith('output-')}
            <Button
              size="sm"
              variant="secondary"
              class="flex-1"
              disabled={busy}
              onclick={() => onReplaceClipVoice?.(draft.clips[selIndex].id)}
            >
              <Mic class="mr-1 size-3.5" />Replace clip voice
            </Button>
          {/if}
        </div>
      </div>
    {/if}
    <div class="grid grid-cols-3 gap-2">
      <label class={labelCls}>
        Starts
        <input
          class={fieldCls}
          type="number"
          min="0"
          step="0.1"
          bind:value={draft.clips[selIndex].start}
          oninput={() => {
            fitLength();
            invalidate();
          }}
        />
      </label>
      <label class={labelCls}>
        Length
        <input
          class={fieldCls}
          type="number"
          min="0.1"
          step="0.1"
          bind:value={draft.clips[selIndex].duration}
          oninput={() => {
            const c = draft.clips[selIndex];
            if (c.transition_duration && c.transition_duration > c.duration) {
              c.transition_duration = Math.max(0.1, Math.min(2, Math.floor(c.duration * 100) / 100));
            }
            fitLength();
            invalidate();
          }}
        />
      </label>
      <label class={labelCls}>
        Skip
        <input
          class={fieldCls}
          type="number"
          min="0"
          step="0.1"
          title="Seconds skipped at the start of the source"
          bind:value={draft.clips[selIndex].trim}
          oninput={invalidate}
        />
      </label>
    </div>
    <div class="grid grid-cols-2 gap-2">
      <label class={labelCls}>
        Speed · {(draft.clips[selIndex].speed || 1).toFixed(2)}×
        <input
          class={fieldCls}
          type="number"
          min="0.5"
          max="2"
          step="0.05"
          value={draft.clips[selIndex].speed || 1}
          oninput={e => {
            const raw = Number(e.currentTarget.value);
            const clamped = Number.isFinite(raw) ? Math.max(0.5, Math.min(2, raw)) : 1;
            const c = draft.clips[selIndex];
            c.speed = clamped;
            if ((c.original_duration ?? 0) > 0) {
              const maxDur = Math.max(0.1, ((c.original_duration ?? 0) - (c.trim || 0)) / clamped);
              if (c.duration > maxDur) {
                c.duration = Math.floor(maxDur * 100) / 100;
                if (c.transition_duration && c.transition_duration > c.duration) {
                  c.transition_duration = Math.max(0.1, Math.min(2, Math.floor(c.duration * 100) / 100));
                }
              }
            }
            fitLength();
            invalidate();
          }}
        />
      </label>
      <label class={labelCls}>
        Transition in
        <select
          class={fieldCls}
          value={draft.clips[selIndex].transition || 'none'}
          onchange={e => {
            const v = e.currentTarget.value as '' | 'none' | 'crossfade' | 'fade_black';
            const c = draft.clips[selIndex];
            c.transition = v === 'none' ? '' : v;
            if (v === 'none') {
              c.transition_duration = undefined;
            } else if (!c.transition_duration || c.transition_duration > c.duration) {
              c.transition_duration = Math.max(0.1, Math.min(0.5, Math.floor(c.duration * 100) / 100));
            }
            invalidate();
          }}
        >
          <option value="none">Cut (none)</option>
          <option value="crossfade">Crossfade</option>
          <option value="fade_black">Fade through black</option>
        </select>
      </label>
    </div>
    {#if draft.clips[selIndex].transition === 'crossfade' || draft.clips[selIndex].transition === 'fade_black'}
      <label class={labelCls}>
        Transition duration (s)
        <input
          class={fieldCls}
          type="number"
          min="0.1"
          max={Math.min(2, draft.clips[selIndex].duration || 2)}
          step="0.1"
          value={draft.clips[selIndex].transition_duration ?? 0.5}
          oninput={e => {
            const raw = Number(e.currentTarget.value);
            const maxTd = Math.max(0.1, Math.min(2, draft.clips[selIndex].duration || 2));
            draft.clips[selIndex].transition_duration = Number.isFinite(raw)
              ? Math.max(0.1, Math.min(maxTd, raw))
              : Math.min(0.5, maxTd);
            invalidate();
          }}
        />
      </label>
    {/if}
    <div class="flex flex-wrap gap-1">
      <Button size="sm" variant="outline" onclick={splitSelected}><Scissors class="size-3.5" />Split</Button>
      <Button size="sm" variant="outline" onclick={duplicateSelected}><Copy class="size-3.5" />Duplicate</Button>
      <Button size="sm" variant="outline" disabled={selIndex === 0} onclick={() => move(selIndex, -1)}>
        Layer down
      </Button>
      <Button
        size="sm"
        variant="outline"
        disabled={selIndex === draft.clips.length - 1}
        onclick={() => move(selIndex, 1)}
      >
        Layer up
      </Button>
      <Button size="sm" variant="ghost" class="text-destructive" onclick={deleteSelected}>
        <Trash2 class="size-3.5" />Delete
      </Button>
    </div>
    <fieldset class="space-y-2">
      <legend class="text-xs font-medium">Framing</legend>
      <label class={labelCls}>
        Fit
        <select
          class={fieldCls}
          value={draft.clips[selIndex].adjustments?.fit ?? 'contain'}
          onchange={e => adjust(selIndex, 'fit', e.currentTarget.value)}
        >
          <option value="contain">Show whole image</option>
          <option value="cover">Fill frame (crop)</option>
        </select>
      </label>
      {#each [
        { key: 'scale', label: 'Zoom', min: 1, max: 4, step: 0.05 },
        { key: 'x', label: 'Left ↔ right', min: 0, max: 100, step: 1 },
        { key: 'y', label: 'Up ↕ down', min: 0, max: 100, step: 1 }
      ] as o}
        <label class={labelCls}>
          {o.label}
          <input
            class={rangeCls}
            type="range"
            min={o.min}
            max={o.max}
            step={o.step}
            value={draft.clips[selIndex].adjustments?.[o.key as keyof ClipAdjustments] ??
              defaults()[o.key as keyof ClipAdjustments]}
            oninput={e => adjust(selIndex, o.key, e.currentTarget.value)}
          />
        </label>
      {/each}
    </fieldset>
    <fieldset class="space-y-2">
      <legend class="text-xs font-medium">Color</legend>
      {#each [
        { key: 'brightness', label: 'Brightness', min: 0, max: 2, step: 0.05 },
        { key: 'contrast', label: 'Contrast', min: 0, max: 2, step: 0.05 },
        { key: 'saturation', label: 'Saturation', min: 0, max: 2, step: 0.05 },
        { key: 'opacity', label: 'Opacity', min: 0, max: 1, step: 0.05 }
      ] as o}
        <label class={labelCls}>
          {o.label}
          <input
            class={rangeCls}
            type="range"
            min={o.min}
            max={o.max}
            step={o.step}
            value={draft.clips[selIndex].adjustments?.[o.key as keyof ClipAdjustments] ??
              defaults()[o.key as keyof ClipAdjustments]}
            oninput={e => adjust(selIndex, o.key, e.currentTarget.value)}
          />
        </label>
      {/each}
      <div class="flex flex-wrap items-center gap-3">
        <label class="flex items-center gap-2 text-xs">
          <input type="checkbox" bind:checked={draft.clips[selIndex].muted} onchange={invalidate} />
          Mute clip sound
        </label>
        <Button
          size="sm"
          variant="ghost"
          onclick={() => {
            draft.clips[selIndex].adjustments = defaults();
            invalidate();
          }}
        >
          Reset look
        </Button>
      </div>
    </fieldset>
    <p class="text-xs text-muted-foreground">Changes only affect this edit; your Library media stays the same.</p>
  {:else if selTrack === 'audio' && selIndex >= 0}
    <div>
      <p class="text-xs text-muted-foreground">Audio</p>
      <h3 class="truncate font-medium">{assetName(draft.audio[selIndex].asset_id)}</h3>
    </div>
    <label class={labelCls}>
      Volume · {Math.round((draft.audio[selIndex].volume ?? 1) * 100)}%
      <input
        class={rangeCls}
        type="range"
        min="0"
        max="100"
        step="1"
        value={(draft.audio[selIndex].volume ?? 1) * 100}
        oninput={e => {
          draft.audio[selIndex].volume = Number(e.currentTarget.value) / 100;
          invalidate();
        }}
      />
    </label>
    <Button
      size="sm"
      variant="outline"
      onclick={() => {
        draft.audio[selIndex].volume = 0.15;
        invalidate();
      }}
    >
      Quiet background level (15%)
    </Button>
    <div class="grid grid-cols-2 gap-2">
      <label class={labelCls}>
        Fade in (s)
        <input
          class={fieldCls}
          type="number"
          min="0"
          step="0.1"
          bind:value={draft.audio[selIndex].fade_in}
          oninput={invalidate}
        />
      </label>
      <label class={labelCls}>
        Fade out (s)
        <input
          class={fieldCls}
          type="number"
          min="0"
          step="0.1"
          bind:value={draft.audio[selIndex].fade_out}
          oninput={invalidate}
        />
      </label>
    </div>
    <div class="grid grid-cols-3 gap-2">
      <label class={labelCls}>
        Starts
        <input
          class={fieldCls}
          type="number"
          min="0"
          step="0.1"
          bind:value={draft.audio[selIndex].start}
          oninput={() => {
            fitLength();
            invalidate();
          }}
        />
      </label>
      <label class={labelCls}>
        Length
        <input
          class={fieldCls}
          type="number"
          min="0.1"
          step="0.1"
          bind:value={draft.audio[selIndex].duration}
          oninput={() => {
            fitLength();
            invalidate();
          }}
        />
      </label>
      <label class={labelCls}>
        Skip
        <input
          class={fieldCls}
          type="number"
          min="0"
          step="0.1"
          bind:value={draft.audio[selIndex].trim}
          oninput={invalidate}
        />
      </label>
    </div>
    <label class={labelCls}>
      Speed · {(draft.audio[selIndex].speed || 1).toFixed(2)}×
      <input
        class={fieldCls}
        type="number"
        min="0.5"
        max="2"
        step="0.05"
        value={draft.audio[selIndex].speed || 1}
        oninput={e => {
          const raw = Number(e.currentTarget.value);
          const clamped = Number.isFinite(raw) ? Math.max(0.5, Math.min(2, raw)) : 1;
          const a = draft.audio[selIndex];
          a.speed = clamped;
          if ((a.original_duration ?? 0) > 0) {
            const maxDur = Math.max(0.1, ((a.original_duration ?? 0) - (a.trim || 0)) / clamped);
            if (a.duration > maxDur) a.duration = Math.floor(maxDur * 100) / 100;
          }
          fitLength();
          invalidate();
        }}
      />
    </label>
    <label class={labelCls}>
      Audio role
      <select class={fieldCls} bind:value={draft.audio[selIndex].role} onchange={invalidate}>
        <option value={undefined}>Auto / music bed</option>
        <option value="dialogue">Dialogue (keep loud; duck music)</option>
        <option value="voiceover">Voice-over (keep loud; duck music)</option>
        <option value="sfx">Sound effect (SFX)</option>
        <option value="ambience">Ambience</option>
        <option value="music">Music</option>
      </select>
    </label>
    <div class="flex gap-1">
      <Button size="sm" variant="outline" onclick={splitSelected}><Scissors class="size-3.5" />Split</Button>
      <Button size="sm" variant="ghost" class="text-destructive" onclick={deleteSelected}>
        <Trash2 class="size-3.5" />Delete
      </Button>
    </div>
  {:else if selTrack === 'captions' && selIndex >= 0}
    <p class="text-xs text-muted-foreground">Caption</p>
    <label class={labelCls}>
      Text
      <textarea class={fieldCls} rows="3" bind:value={draft.captions[selIndex].text} oninput={invalidate}></textarea>
    </label>
    {#if draft.captions[selIndex].scripted}
      <div class="rounded-md border border-amber-500/50 p-2 text-xs">
        <p>This is what was heard in the clip. The script says: “{draft.captions[selIndex].scripted}”</p>
        <Button
          size="sm"
          variant="ghost"
          class="mt-1 h-7 px-2 text-xs"
          onclick={() => {
            const c = draft.captions[selIndex];
            draft.captions[selIndex] = { ...c, text: c.scripted ?? c.text, scripted: undefined };
            invalidate();
          }}
        >
          Use the script's words
        </Button>
      </div>
    {:else if draft.captions[selIndex].timing}
      <p class="text-xs text-muted-foreground">
        {draft.captions[selIndex].timing === 'heard'
          ? 'Timed to when it is heard in the clip.'
          : draft.captions[selIndex].timing === 'voice'
            ? 'Timed to its voice line.'
            : draft.captions[selIndex].timing === 'imported'
              ? 'Imported from SRT/VTT subtitles.'
              : 'Estimated from the shot.'}
      </p>
    {/if}
    <div class="grid grid-cols-2 gap-2">
      <label class={labelCls}>
        Starts (s)
        <input
          class={fieldCls}
          type="number"
          min="0"
          step="0.05"
          bind:value={draft.captions[selIndex].start}
          oninput={() => {
            fitLength();
            invalidate();
          }}
        />
      </label>
      <label class={labelCls}>
        Ends (s)
        <input
          class={fieldCls}
          type="number"
          min="0.05"
          step="0.05"
          bind:value={draft.captions[selIndex].end}
          oninput={() => {
            fitLength();
            invalidate();
          }}
        />
      </label>
    </div>
    <Button size="sm" variant="ghost" class="text-destructive" onclick={deleteSelected}>
      <Trash2 class="size-3.5" />Delete caption
    </Button>
  {:else}
    <div>
      <p class="text-xs text-muted-foreground">Nothing selected</p>
      <h3 class="font-medium">Video settings</h3>
    </div>
    <label class={labelCls}>
      Format
      <select class={fieldCls} value={`${draft.width}x${draft.height}`} onchange={e => dimensions(e.currentTarget.value)}>
        <option value="1080x1920">Vertical 9:16 · 1080 × 1920</option>
        <option value="1920x1080">Landscape 16:9 · 1920 × 1080</option>
        <option value="1080x1350">Social portrait 4:5 · 1080 × 1350</option>
        <option value="1080x1080">Square 1:1 · 1080 × 1080</option>
        <option value="2160x3840">4K Vertical 9:16 · 2160 × 3840</option>
        <option value="3840x2160">4K Landscape 16:9 · 3840 × 2160</option>
        <option value="640x360">Small landscape · 640 × 360</option>
        {#if !['640x360', '1920x1080', '1080x1920', '1080x1350', '1080x1080', '2160x3840', '3840x2160'].includes(`${draft.width}x${draft.height}`)}
          <option value={`${draft.width}x${draft.height}`}>Custom · {draft.width} × {draft.height}</option>
        {/if}
      </select>
    </label>
    <div class="grid grid-cols-2 gap-2">
      <label class={labelCls}>
        Frame rate
        <select class={fieldCls} bind:value={draft.fps} onchange={invalidate}>
          <option value={24}>24 fps</option>
          <option value={30}>30 fps</option>
          <option value={60}>60 fps</option>
        </select>
      </label>
      <label class={labelCls}>
        Length (s)
        <input
          class={fieldCls}
          type="number"
          min="0.1"
          max="3600"
          step="0.1"
          bind:value={draft.duration}
          oninput={invalidate}
        />
      </label>
    </div>
    <Button
      size="sm"
      variant="outline"
      onclick={() => {
        fitLength();
        invalidate();
      }}
    >
      Fit length to content
    </Button>
    <div class="space-y-2 rounded-md bg-muted/40 p-3 text-xs text-muted-foreground">
      <p class="font-medium text-foreground">How to edit</p>
      <ul class="list-disc space-y-1 pl-4">
        <li>Drag media from the left onto the timeline.</li>
        <li>Click a clip to change it here; drag it to move, drag its edges to trim.</li>
        <li>Move the red playhead, then <kbd class={kbdCls}>S</kbd> to split.</li>
        <li>
          <kbd class={kbdCls}>Space</kbd> play · <kbd class={kbdCls}>Del</kbd> delete ·
          <kbd class={kbdCls}>Ctrl/⌘ Z</kbd> undo
        </li>
        <li>Ask the Assistant: “shorten the opening” or “add quiet music”.</li>
      </ul>
    </div>
    <details
      class="text-xs"
      ontoggle={e => {
        if (e.currentTarget.open && !advancedDirty) advanced = JSON.stringify(draft, null, 2);
      }}
    >
      <summary class="cursor-pointer py-2 text-muted-foreground">Advanced: edit data</summary>
      <textarea
        class="{fieldCls} my-2 font-mono text-xs"
        rows="10"
        bind:value={advanced}
        oninput={() => {
          advancedDirty = true;
          invalidate();
        }}
        spellcheck="false"
        aria-label="Composition JSON"
      ></textarea>
      <Button size="sm" variant="outline" disabled={!advancedDirty} onclick={applyAdvanced}>Apply</Button>
    </details>
  {/if}
</div>
