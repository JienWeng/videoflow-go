<script lang="ts">
  import type { Asset, Character, Scene, Shot } from '$lib/api-types';
  import { Button } from '$lib/components/ui/button';
  import * as DropdownMenu from '$lib/components/ui/dropdown-menu';
  import { Skeleton } from '$lib/components/ui/skeleton';
  import { storyCreation } from '$lib/create/story-creation.svelte';
  import SceneListItem from '$lib/scenes/SceneListItem.svelte';
  import { sceneSpokenLines, spokenSummary } from './spoken';
  import { Lightbulb, MoreHorizontal, Pencil, Plus, Search, Trash2, X } from '@lucide/svelte';

  type StageFilter = '' | 'new' | 'expanded' | 'shots' | 'storyboard' | 'rendered';

  const STAGE_FILTERS: { value: StageFilter; label: string }[] = [
    { value: '', label: 'All' },
    { value: 'new', label: 'New' },
    { value: 'expanded', label: 'Expanded' },
    { value: 'shots', label: 'Shots' },
    { value: 'storyboard', label: 'Storyboard' },
    { value: 'rendered', label: 'Rendered' }
  ];

  let {
    embedded,
    loaded,
    error,
    search = $bindable(''),
    stageFilter = $bindable<StageFilter>(''),
    sceneSort = $bindable<'latest' | 'story'>('latest'),
    episodeFilter = $bindable(''),
    episodes,
    orderedScenes,
    visibleScenes,
    selectedId,
    shotsByScene,
    previews,
    videoThumbs = {},
    characters,
    statusLine,
    accentDot,
    sceneDirty,
    shotDirty,
    episodeOf,
    onnextEpisode,
    onrenameEpisode,
    ondeleteEpisode,
    onselect,
    onlistkeydown,
    onretry
  }: {
    embedded: boolean;
    loaded: boolean;
    error: string;
    search: string;
    stageFilter: StageFilter;
    sceneSort: 'latest' | 'story';
    episodeFilter: string;
    episodes: { id: string; number: number; title: string }[];
    orderedScenes: Scene[];
    visibleScenes: Scene[];
    selectedId: string | null;
    shotsByScene: Record<string, Shot[]>;
    previews: Record<string, Asset | null>;
    videoThumbs?: Record<string, string | null>;
    characters: Character[];
    statusLine: (s: Scene) => string;
    accentDot: (s: Scene) => string;
    sceneDirty: (s: Scene) => boolean;
    shotDirty: (sh: Shot) => boolean;
    episodeOf: (s: Scene) => { id: string; number: number; title: string } | undefined;
    onnextEpisode: () => void;
    onrenameEpisode?: (ep: { id: string; number: number; title: string }) => void;
    ondeleteEpisode?: (ep: { id: string; number: number; title: string }) => void;
    onselect: (id: string) => void;
    onlistkeydown: (e: KeyboardEvent) => void;
    onretry: () => void;
  } = $props();

  const activeEpisode = $derived(
    episodes.length === 1
      ? episodes[0]
      : episodes.find(e => e.id === episodeFilter) ??
          (() => {
            const sc = orderedScenes.find(x => x.id === selectedId);
            return sc ? episodeOf(sc) : undefined;
          })() ??
          null
  );
</script>

<div class="flex h-full flex-col">
  <!-- Create story affordance + search + stage filter -->
  <div class="shrink-0 space-y-2.5 border-b border-border p-3">
    {#if !embedded}
      <Button variant="default" size="sm" class="w-full justify-start" onclick={() => storyCreation.show()}>
        <Plus class="size-4 mr-1.5" />Create story
      </Button>
    {/if}

    <div class="relative">
      <Search class="pointer-events-none absolute left-2.5 top-1/2 size-3.5 -translate-y-1/2 text-muted-foreground/70" />
      <input
        bind:value={search}
        placeholder="Search scenes…"
        aria-label="Search scenes"
        class="w-full rounded-md border border-input bg-background py-1.5 pl-8 pr-8 text-sm"
      />
      {#if search}
        <button
          type="button"
          title="Clear search"
          class="absolute right-2 top-1/2 -translate-y-1/2 text-muted-foreground/70 hover:text-foreground"
          onclick={() => (search = '')}
        >
          <X class="size-3.5" />
        </button>
      {/if}
    </div>

    {#if episodes.length}
      <div class="flex items-center gap-2">
        {#if episodes.length > 1}
          <select
            bind:value={episodeFilter}
            aria-label="Episode"
            class="min-h-9 min-w-0 flex-1 rounded-md border border-input bg-background px-2 text-sm"
          >
            <option value="">All {episodes.length} episodes</option>
            {#each episodes as e (e.id)}
              <option value={e.id}>Episode {e.number} · {e.title}</option>
            {/each}
          </select>
        {:else}
          <span class="min-w-0 flex-1 truncate text-xs text-muted-foreground">Episode 1 · {episodes[0].title}</span>
        {/if}
        {#if activeEpisode && (onrenameEpisode || ondeleteEpisode)}
          <DropdownMenu.Root>
            <DropdownMenu.Trigger
              class="inline-flex size-9 shrink-0 items-center justify-center rounded-md text-muted-foreground hover:bg-accent hover:text-foreground"
              aria-label="Episode actions"
              title="Rename or delete episode {activeEpisode.number}"
            >
              <MoreHorizontal class="size-4" />
            </DropdownMenu.Trigger>
            <DropdownMenu.Content align="end">
              {#if onrenameEpisode}
                <DropdownMenu.Item onclick={() => onrenameEpisode?.(activeEpisode)}>
                  <Pencil class="size-3.5 mr-2" />Rename episode
                </DropdownMenu.Item>
              {/if}
              {#if ondeleteEpisode}
                <DropdownMenu.Item class="text-destructive focus:text-destructive" onclick={() => ondeleteEpisode?.(activeEpisode)}>
                  <Trash2 class="size-3.5 mr-2" />Delete episode
                </DropdownMenu.Item>
              {/if}
            </DropdownMenu.Content>
          </DropdownMenu.Root>
        {/if}
        <Button
          size="sm"
          variant="secondary"
          class="shrink-0"
          title="Ask the assistant to write the next episode with the same characters and format"
          onclick={onnextEpisode}
        >
          <Plus class="size-4 mr-1" />Next episode
        </Button>
      </div>
    {/if}

    <details class="rounded-md border border-border px-2.5">
      <summary class="cursor-pointer py-2 text-xs font-medium">Filter & sort{stageFilter ? ' · Filtered' : ''}</summary>
      <div class="space-y-2 pb-2">
        <label class="grid gap-1 text-xs text-muted-foreground">
          Stage
          <select bind:value={stageFilter} class="min-h-9 rounded border border-input bg-background px-2 text-sm text-foreground">
            {#each STAGE_FILTERS as filter (filter.value)}
              <option value={filter.value}>{filter.label}</option>
            {/each}
          </select>
        </label>
        <label class="grid gap-1 text-xs text-muted-foreground">
          Order
          <select bind:value={sceneSort} class="min-h-9 rounded border border-input bg-background px-2 text-sm text-foreground">
            <option value="latest">Latest</option>
            <option value="story">Story order</option>
          </select>
        </label>
      </div>
    </details>
  </div>

  <!-- The list itself -->
  <!-- Named button group also supports arrow-key selection from its container. -->
  <!-- svelte-ignore a11y_no_noninteractive_tabindex, a11y_no_noninteractive_element_interactions -->
  <div
    class="min-h-0 flex-1 space-y-1.5 overflow-y-auto p-2 focus:outline-none focus-visible:outline-2 focus-visible:outline-solid focus-visible:-outline-offset-2 focus-visible:outline-ring"
    tabindex="0"
    role="group"
    aria-label="Scenes"
    onkeydown={onlistkeydown}
  >
    {#if !loaded}
      {#each Array(5) as _, i (i)}
        <div class="flex items-start gap-2.5 rounded-lg border border-transparent px-2.5 py-2">
          <Skeleton class="size-10 shrink-0 rounded-md" />
          <div class="flex-1 space-y-1.5">
            <Skeleton class="h-3.5 w-32" />
            <Skeleton class="h-3 w-40" />
            <Skeleton class="h-2 w-24" />
          </div>
        </div>
      {/each}
    {:else if error}
      <div class="rounded-lg border border-border p-3">
        <p class="mb-2 text-sm text-destructive">Could not load scenes: {error}</p>
        <Button size="sm" variant="secondary" onclick={onretry}>Retry</Button>
      </div>
    {:else if orderedScenes.length === 0}
      <div class="rounded-lg border border-dashed border-border p-3">
        <div class="mb-1 flex items-center gap-2">
          <Lightbulb class="size-4" />
          <span class="text-sm font-medium">Create your first scene</span>
        </div>
        <p class="text-sm text-muted-foreground">
          Click <span class="font-medium">Create story</span> to generate scenes from a script.
        </p>
        <p class="mt-1 text-sm text-muted-foreground">
          Choose existing characters or let Create story add the ones it needs.
        </p>
        <Button size="sm" class="mt-2" onclick={() => storyCreation.show()}>
          <Plus class="size-4 mr-1" />Create story
        </Button>
      </div>
    {:else if visibleScenes.length === 0}
      <div class="rounded-lg border border-dashed border-border p-3 text-center">
        <p class="text-sm text-muted-foreground">No scenes match this search/filter.</p>
        <Button
          size="sm"
          variant="secondary"
          class="mt-2"
          onclick={() => {
            search = '';
            stageFilter = '';
          }}
        >
          Clear filters
        </Button>
      </div>
    {:else}
      {#each visibleScenes as s, i (s.id)}
        {#if episodes.length > 1 && sceneSort === 'story' && !episodeFilter && (i === 0 || visibleScenes[i - 1].script_id !== s.script_id)}
          {@const e = episodeOf(s)}
          {#if e}
            <p class="px-1 pt-2 text-xs font-medium text-muted-foreground">Episode {e.number} · {e.title}</p>
          {/if}
        {/if}
        <SceneListItem
          scene={s}
          selected={s.id === selectedId}
          statusLine={statusLine(s)}
          accentDot={accentDot(s)}
          dirty={sceneDirty(s) || (shotsByScene[s.id] ?? []).some(sh => shotDirty(sh))}
          storyboard={previews[s.id] ?? null}
          thumbPath={videoThumbs[s.id] ?? null}
          script={spokenSummary(sceneSpokenLines(s), characters)}
          onselect={() => onselect(s.id)}
        />
      {/each}
    {/if}
  </div>
</div>
