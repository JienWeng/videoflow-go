<script lang="ts">
  import { errorAction, friendlyError } from '$lib/errors';
  import { editOutputHref } from '$lib/editor/links';
  import { get } from '$lib/api';
  import type { PendingGenerationRequest } from '$lib/api-types';
  import { onMount } from 'svelte';
  import { fade } from 'svelte/transition';
  import { toast } from 'svelte-sonner';
  import {
    Loader2,
    History,
    Images,
    ImagePlus,
    LayoutGrid,
    Captions,
    Palette,
    Film,
    Download,
    Pause,
    Send,
    RefreshCw,
    Square,
    Sparkles
  } from '@lucide/svelte';
  import { Badge } from '$lib/components/ui/badge';
  import { activity, type ActivityItem } from '$lib/activity.svelte';

  /** Actionable link and label for failed or unconfirmed background activity. */
  function recoveryAction(item: ActivityItem): { label: string; href: string } {
    if (item.status === 'reconciliation_required') {
      return {
        label: 'Check video job',
        href: item.scene_id ? `/render?scene_id=${encodeURIComponent(item.scene_id)}` : '/render'
      };
    }
    const act = errorAction(item.error);
    if (act) return act;
    if (item.output_id) {
      return { label: item.kind === 'render' ? 'Re-render' : 'Open editor', href: editOutputHref(item.output_id) };
    }
    if (item.kind === 'render') {
      return {
        label: 'Re-render',
        href: item.scene_id ? `/render?scene_id=${encodeURIComponent(item.scene_id)}` : '/render'
      };
    }
    if (item.kind === 'storyboard' || item.kind === 'shots' || item.kind === 'assets' || item.kind === 'insert_scenes') {
      return {
        label: 'Review scene',
        href: item.scene_id ? `/?view=story&scene_id=${encodeURIComponent(item.scene_id)}` : '/?view=story'
      };
    }
    if (item.kind === 'asset_tweak') {
      return { label: 'Open Assets', href: '/library?tab=media' };
    }
    if (item.kind === 'style_ingest') {
      return { label: 'Open Projects', href: '/projects' };
    }
    if (item.kind === 'caption') {
      return { label: 'Open Text panel', href: '/?view=edit&panel=text' };
    }
    if (item.kind === 'ai_edit') {
      return { label: 'Open AI editor', href: '/?view=edit' };
    }
    return { label: 'Retry', href: '/render' };
  }

  let {compact=false}:{compact?:boolean}=$props();
  let open = $state(false);
  let root: HTMLDivElement | undefined = $state();
  let pendingRequests = $state<PendingGenerationRequest[]>([]);
  let stoppingIds = $state<Record<string, boolean>>({});
  let steeringIds = $state<Record<string, boolean>>({});
  let steerOpenId = $state('');
  let steerNotes = $state<Record<string, string>>({});

  async function stopItem(item: ActivityItem) {
    const id = item.id;
    if (stoppingIds[id]) return;
    stoppingIds = { ...stoppingIds, [id]: true };
    try {
      await activity.cancel(id, item.kind === 'autopilot' ? { cancelRenderJobs: true } : undefined);
    } catch {
      /* refresh shows updated state */
    } finally {
      const next = { ...stoppingIds };
      delete next[id];
      stoppingIds = next;
    }
  }

  async function pauseItem(id: string) {
    if (steeringIds[id]) return;
    steeringIds = { ...steeringIds, [id]: true };
    try {
      await activity.steer(id, { pause_after_stage: true });
      toast.success('Run will pause after this stage');
    } catch {
      toast.error('Could not pause run');
    } finally {
      const next = { ...steeringIds };
      delete next[id];
      steeringIds = next;
    }
  }

  async function sendSteerNote(id: string) {
    const note = (steerNotes[id] ?? '').trim();
    if (!note || steeringIds[id]) return;
    steeringIds = { ...steeringIds, [id]: true };
    try {
      await activity.steer(id, { note });
      steerNotes = { ...steerNotes, [id]: '' };
      steerOpenId = '';
      toast.success('Steering note sent');
    } catch {
      toast.error('Could not send steering note');
    } finally {
      const next = { ...steeringIds };
      delete next[id];
      steeringIds = next;
    }
  }

  async function refreshPending() {
    try {
      const rows = await get<PendingGenerationRequest[] | null>('/generation-requests');
      pendingRequests = rows ?? [];
    } catch {
      /* optional banner — keep last state */
    }
  }

  onMount(() => {
    void refreshPending();
    const onProjectChanged = () => void refreshPending();
    window.addEventListener('videoflow:projects-changed', onProjectChanged);
    return () => window.removeEventListener('videoflow:projects-changed', onProjectChanged);
  });

  const LABELS: Record<string, string> = {
    autopilot: 'Autopilot',
    video_generation: 'Story pipeline',
    character_references: 'Cast sheets',
    character_reference: 'Cast sheet',
    image_generation: 'Image',
    self_check: 'Quality check',
    storyboard: 'Storyboard',
    assets: 'Assets',
    asset_tweak: 'Tweak image',
    shots: 'Shots',
    insert_scenes: 'Add scenes',
    caption: 'Caption',
    ai_edit: 'AI edit',
    composition_export: 'Export video',
    style_ingest: 'Style ingest',
    render: 'Render'
  };

  // Map kinds to lucide icon components
  const KIND_ICONS: Record<string, typeof History> = {
    autopilot: Film,
    video_generation: Film,
    character_references: Images,
    character_reference: Images,
    image_generation: ImagePlus,
    self_check: RefreshCw,
    storyboard: Images,
    assets: ImagePlus,
    asset_tweak: Images,
    shots: LayoutGrid,
    insert_scenes: LayoutGrid,
    caption: Captions,
    ai_edit: Sparkles,
    composition_export: Download,
    style_ingest: Palette,
    render: Film
  };

  function label(item: ActivityItem): string {
    return LABELS[item.kind] ?? item.kind;
  }

  function kindIcon(item: ActivityItem): typeof History {
    return KIND_ICONS[item.kind] ?? History;
  }

  function timeAgo(iso: string): string {
    const ms = Date.now() - new Date(iso.endsWith('Z') ? iso : iso + 'Z').getTime();
    if (!Number.isFinite(ms) || ms < 0) return 'now';
    const s = Math.floor(ms / 1000);
    if (s < 60) return `${s}s ago`;
    const m = Math.floor(s / 60);
    if (m < 60) return `${m}m ago`;
    const h = Math.floor(m / 60);
    if (h < 24) return `${h}h ago`;
    return `${Math.floor(h / 24)}d ago`;
  }

  function isRunning(item: ActivityItem): boolean {
    return item.status === 'running' || item.status === 'pending';
  }

  function onWindowClick(e: MouseEvent) {
    if (open && root && !root.contains(e.target as Node)) open = false;
  }

  function onWindowKeydown(e: KeyboardEvent) {
    if (open && e.key === 'Escape') {
      open = false;
    }
  }

  const hasRunning = $derived(activity.runningCount > 0);
  const attentionCount = $derived(
    activity.items.filter((i) => i.status === 'failed' || i.status === 'reconciliation_required').length +
      pendingRequests.length
  );
  function isCanceled(item: ActivityItem): boolean {
    return item.status === 'canceled' || item.status === 'cancelled';
  }
</script>

<svelte:window onclick={onWindowClick} onkeydown={onWindowKeydown} />

<div class="relative" bind:this={root}>
  {#if open}
    <div
      transition:fade={{ duration: 120 }}
      role="region"
      aria-label="Background activity"
      class="fixed inset-x-3 top-16 z-50 mb-2 rounded-lg border border-border bg-popover shadow-lg text-popover-foreground md:absolute md:inset-x-auto md:bottom-full md:left-0 md:top-auto md:w-80"
    >
      <!-- Header row -->
      <div class="flex items-center gap-2 px-3 py-2 border-b border-border">
        <span class="text-xs font-semibold">Activity</span>
        {#if activity.items.length > 0}
          <Badge variant="secondary" class="text-[10px] px-1.5 py-0">{activity.items.length}</Badge>
        {/if}
        {#if hasRunning}
          <span class="ml-auto flex items-center gap-1.5 text-[10px] text-muted-foreground">
            <span class="relative flex size-2">
              <span class="absolute inline-flex h-full w-full animate-ping rounded-full bg-primary opacity-75"></span>
              <span class="relative inline-flex size-2 rounded-full bg-primary"></span>
            </span>
            <span class={compact?'sr-only':''}>{activity.runningCount} running</span>
          </span>
        {/if}
      </div>

      {#if pendingRequests.length > 0}
        <div class="border-b border-border bg-amber-500/10 px-3 py-2 text-xs">
          <div class="flex items-center justify-between gap-2 font-medium text-amber-200">
            <span>Interrupted requests ({pendingRequests.length})</span>
            <a
              href="/settings#advanced"
              onclick={() => (open = false)}
              class="underline underline-offset-2 hover:text-foreground"
            >Review &amp; unlock</a>
          </div>
          <ul class="mt-1 space-y-1">
            {#each pendingRequests.slice(0, 3) as req (req.key)}
              <li class="flex items-center justify-between gap-2 text-[11px] text-muted-foreground">
                <span class="truncate">{req.label || req.path || 'Generation request'}{req.project_name ? ` · ${req.project_name}` : ''}</span>
                <span class="shrink-0">{timeAgo(req.created_at)}</span>
              </li>
            {/each}
          </ul>
        </div>
      {/if}

      {#if activity.items.length === 0 && pendingRequests.length === 0}
        <div class="px-3 py-4 text-sm text-muted-foreground">No background activity yet.</div>
      {:else if activity.items.length > 0}
        <ul class="max-h-80 overflow-y-auto">
          {#each activity.items.slice(0, 10) as item (item.id)}
            {@const Icon = kindIcon(item)}
            {@const needsAttention = item.status === 'reconciliation_required'}
            {@const canceled = isCanceled(item)}
            <li
              class="px-3 py-2 hover:bg-accent/50 {item.status === 'failed'
                ? 'border-l-2 border-destructive'
                : needsAttention
                  ? 'border-l-2 border-amber-500'
                  : ''}"
            >
              <div class="flex items-center gap-2">
                <Icon class="size-3.5 shrink-0 text-muted-foreground" />
                <span class="text-sm font-medium truncate flex-1">{label(item)}</span>
                <span class="text-xs text-muted-foreground shrink-0">{timeAgo(item.created_at)}</span>
                <span class="shrink-0">
                  {#if isRunning(item)}
                    <Badge variant="secondary" class="animate-pulse text-[10px] px-1.5 py-0">running</Badge>
                  {:else if item.status === 'failed'}
                    <Badge variant="destructive" class="text-[10px] px-1.5 py-0">failed</Badge>
                  {:else if needsAttention}
                    <Badge variant="outline" class="border-amber-500/60 text-amber-400 text-[10px] px-1.5 py-0">Needs attention</Badge>
                  {:else if canceled}
                    <Badge variant="secondary" class="text-[10px] px-1.5 py-0">canceled</Badge>
                  {:else}
                    <Badge class="text-[10px] px-1.5 py-0">done</Badge>
                  {/if}
                </span>
                {#if isRunning(item)}
                  {#if item.kind === 'autopilot'}
                    <button
                      type="button"
                      disabled={!!steeringIds[item.id]}
                      onclick={() => void pauseItem(item.id)}
                      aria-label="Pause after stage"
                      title="Pause after current stage"
                      class="inline-flex items-center gap-1 rounded border border-border px-1.5 py-0.5 text-[10px] font-medium text-foreground hover:bg-accent disabled:opacity-50"
                    >
                      <Pause class="size-2.5" />
                      Pause
                    </button>
                    <button
                      type="button"
                      onclick={() => (steerOpenId = steerOpenId === item.id ? '' : item.id)}
                      aria-label="Steer run"
                      title="Send steering instruction"
                      class="inline-flex items-center gap-1 rounded border border-border px-1.5 py-0.5 text-[10px] font-medium text-foreground hover:bg-accent"
                    >
                      Steer
                    </button>
                  {/if}
                  <button
                    type="button"
                    disabled={!!stoppingIds[item.id]}
                    onclick={() => void stopItem(item)}
                    aria-label="Stop {label(item)}"
                    title={item.kind === 'render' ? 'Cancel render job' : 'Stop operation & cancel active jobs'}
                    class="inline-flex items-center gap-1 rounded border border-border px-1.5 py-0.5 text-[10px] font-medium text-foreground hover:bg-accent disabled:opacity-50"
                  >
                    <Square class="size-2.5 fill-current" />
                    {stoppingIds[item.id] ? 'Stopping' : item.kind === 'render' ? 'Cancel' : 'Stop'}
                  </button>
                {/if}
              </div>
              {#if isRunning(item) && item.kind === 'autopilot' && steerOpenId === item.id}
                <form
                  class="mt-1.5 flex items-center gap-1 pl-5"
                  onsubmit={e => {
                    e.preventDefault();
                    void sendSteerNote(item.id);
                  }}
                >
                  <input
                    type="text"
                    placeholder="Steer next stage..."
                    class="min-w-0 flex-1 rounded border border-border bg-background px-1.5 py-0.5 text-[11px] text-foreground"
                    value={steerNotes[item.id] ?? ''}
                    oninput={e => (steerNotes = { ...steerNotes, [item.id]: e.currentTarget.value })}
                  />
                  <button
                    type="submit"
                    disabled={!!steeringIds[item.id] || !(steerNotes[item.id] ?? '').trim()}
                    aria-label="Send steer note"
                    class="inline-flex items-center gap-1 rounded bg-primary px-1.5 py-0.5 text-[10px] font-medium text-primary-foreground disabled:opacity-50"
                  >
                    <Send class="size-2.5" />
                  </button>
                </form>
              {/if}
              {#if isRunning(item) && item.stage}
                <div class="mt-0.5 pl-5 text-[11px] text-muted-foreground truncate" title={item.stage}>
                  {item.stage}
                </div>
              {/if}
              {#if item.scene_id || item.output_id}
                <div class="mt-0.5 pl-5 text-[10px] text-muted-foreground font-mono truncate">
                  {item.scene_id ?? item.output_id}
                </div>
              {/if}
              {#if item.status === 'failed' || needsAttention}
                {@const errorText = friendlyError(
                  item.error,
                  needsAttention
                    ? 'Provider submission unconfirmed — check My videos before retrying.'
                    : 'Failed without details.'
                )}
                {@const action = recoveryAction(item)}
                <div
                  class="mt-0.5 pl-5 text-[10px] {needsAttention ? 'text-amber-300' : 'text-destructive'}"
                  title={item.error?.trim() || errorText}
                >
                  {errorText}
                </div>
                <div class="mt-1 pl-5">
                  <a
                    href={action.href}
                    onclick={() => (open = false)}
                    class="inline-flex items-center gap-1 rounded-md border border-border px-1.5 py-0.5 text-[10px] font-medium text-foreground hover:bg-accent"
                  >
                    <RefreshCw class="size-3" />
                    {action.label}
                  </a>
                </div>
              {/if}
            </li>
          {/each}
        </ul>
      {/if}
    </div>
  {/if}

  <button
    type="button"
    onclick={() => {
      open = !open;
      if (open) void refreshPending();
    }}
    aria-label={hasRunning
      ? `Activity, ${activity.runningCount} running`
      : attentionCount > 0
        ? `Activity, ${attentionCount} need attention`
        : 'Activity'}
    title={compact
      ? hasRunning
        ? `Activity, ${activity.runningCount} running`
        : attentionCount > 0
          ? `Activity, ${attentionCount} need attention`
          : 'Activity'
      : undefined}
    class="relative flex min-h-11 w-full items-center gap-2 rounded-md py-1.5 text-sm hover:bg-accent {compact?'justify-center px-0':'px-2'}
           {hasRunning ? 'text-primary font-medium' : attentionCount > 0 ? 'text-amber-400 font-medium' : 'text-muted-foreground'}"
    aria-expanded={open}
  >
    {#if hasRunning}
      <Loader2 class="size-4 animate-spin" />
      <span class={compact?'sr-only':''}>{activity.runningCount} running</span>
    {:else}
      <History class="size-4" />
      <span class={compact?'sr-only':''}>Activity</span>
      {#if attentionCount > 0}
        <span class="ml-auto inline-flex items-center justify-center rounded-full bg-amber-500/20 px-1.5 py-0.5 text-[10px] font-semibold text-amber-300 {compact ? 'absolute top-1.5 right-1.5 ml-0 px-1 py-0 size-2 text-transparent' : ''}">
          {compact ? '' : attentionCount}
        </span>
      {/if}
    {/if}
  </button>
</div>
