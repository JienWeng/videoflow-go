<script lang="ts">
  import type { NodeProps } from '@xyflow/svelte';

  let { data }: NodeProps = $props();

  const width = $derived(Number(data.width ?? 300));
  const height = $derived(Number(data.height ?? 160));
  const title = $derived(String(data.title ?? ''));
  const subtitle = $derived(data.subtitle ? String(data.subtitle) : '');
  const kind = $derived(String(data.kind ?? 'episode'));
  const showColumns = $derived(data.showColumns === true);

  const COLUMNS = [
    { col: 0, label: 'Scene' },
    { col: 1, label: 'Shots' },
    { col: 2, label: 'Visuals' },
    { col: 3, label: 'Render' },
    { col: 4, label: 'Scene video' },
    { col: 5, label: 'Final video' }
  ];

  const toneClass = $derived(
    kind === 'episode'
      ? 'border-border/60 bg-muted/15'
      : kind === 'cast'
        ? 'border-sky-500/25 bg-sky-500/[0.04]'
        : kind === 'shared'
          ? 'border-emerald-500/25 bg-emerald-500/[0.04]'
          : 'border-border/40 bg-muted/10'
  );
</script>

<div
  class="pointer-events-none relative select-none overflow-hidden rounded-2xl border {toneClass}"
  style="width: {width}px; height: {height}px;"
  aria-hidden="true"
>
  <div class="flex items-center gap-2 px-5 pt-2.5 text-xs">
    <span class="font-semibold tracking-tight text-foreground/85">{title}</span>
    {#if subtitle}
      <span class="rounded-full bg-background/60 px-2 py-0.5 text-[11px] text-muted-foreground">{subtitle}</span>
    {/if}
  </div>
  {#if showColumns}
    {#each COLUMNS as item (item.col)}
      {@const left = 28 + item.col * 290}
      {#if left < width - 70}
        <span
          class="absolute top-7 text-[10px] font-medium uppercase tracking-wider text-muted-foreground/55"
          style="left: {left}px;"
        >
          {item.label}
        </span>
      {/if}
    {/each}
  {/if}
</div>
