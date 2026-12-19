<script lang="ts">
  import { page } from '$app/state';
  import { errorMessage } from '$lib/errors';
  import { friendlyError } from '$lib/errors';
  import { editHref, editOutputHref } from '$lib/editor/links';
  import { sceneStoryPositions } from '$lib/scenes/order';
  import { onMount } from 'svelte';
  import { get, post, del, API_BASE, mediaUrl, selectRenderOutput, thumbUrl } from '$lib/api';
  import { relativeTime } from '$lib/format';
  import { subscribeJobs } from '$lib/sse';
  import VideoPreview from '$lib/components/VideoPreview.svelte';
  import SelfCheck from '$lib/selfcheck/SelfCheck.svelte';
  import { needsAttention, readSelfCheck } from '$lib/selfcheck/selfcheck';
  import StuckVideo from '$lib/production/StuckVideo.svelte';
  import { serviceName } from '$lib/costs/services';
  import { Button } from '$lib/components/ui/button';
  import { Badge } from '$lib/components/ui/badge';
  import * as Dialog from '$lib/components/ui/dialog';
  import { Skeleton } from '$lib/components/ui/skeleton';
  import { Collapsible, CollapsibleContent, CollapsibleTrigger } from '$lib/components/ui/collapsible';
  import { PaneGroup, Pane, Handle } from '$lib/components/ui/resizable';
  import { toast } from 'svelte-sonner';
  import {
    Clapperboard,
    RefreshCw,
    ChevronDown,
    History,
    Download,
    Mic,
    Star,
    Loader2,
    ListVideo,
    Film,
    CheckCheck,
    Trash2
  } from '@lucide/svelte';
  import { clipApproved } from '$lib/production/approval';
  import type { Asset, RenderJob, RenderOutput, Scene, Script } from '$lib/api-types';

  let jobs: RenderJob[] = $state([]);
  let scenes: Scene[] = $state([]);
  let scripts: Script[] = $state([]);
  let outputs: Record<string, RenderOutput[]> = $state({});
  let error = $state('');
  let loaded = $state(false);

  // Re-run state for a FAILED render (keyed by job id).
  let rerunning = $state('');

  // Master–detail selection: which scene's render activity is shown on the right.
  let selectedId: string | null = $state(null);
  let groupSort = $state<'latest' | 'story'>('latest');

  // Ticks once a second so elapsed timers on active renders stay live.
  let now = $state(Date.now());

  // --- Download links (raw vs captioned) ---
  function downloadUrl(outId: string, variant: 'raw' | 'captioned'): string {
    return `${API_BASE}/outputs/${outId}/download?variant=${variant}`;
  }

  function elapsed(iso: string | null): string {
    if (!iso) return '';
    const t = new Date(iso.endsWith('Z') ? iso : iso + 'Z').getTime();
    if (Number.isNaN(t)) return '';
    const s = Math.max(0, Math.round((now - t) / 1000));
    const m = Math.floor(s / 60);
    const sec = s % 60;
    return m > 0 ? `${m}m ${sec}s` : `${sec}s`;
  }

  function statusVariant(status: string): 'default' | 'destructive' | 'secondary' | 'outline' {
    if (status === 'succeeded') return 'default';
    if (status === 'failed') return 'destructive';
    return 'secondary';
  }

  function isActive(status: string) {
    return status === 'pending' || status === 'running';
  }

  // Videos exported from the editor are project assets, not scene renders.
  let editedVideos: Asset[] = $state([]);
  let choosingTakeId = $state('');
  async function refresh() {
    let allAssets: Asset[] | null = [];
    [jobs, scenes, scripts, allAssets] = await Promise.all([
      get<RenderJob[]>('/render-jobs?include=outputs&summary=1'),
      get<Scene[]>('/scenes'),
      get<Script[]>('/scripts'),
      get<Asset[] | null>('/assets').catch((): Asset[] => [])
    ]);
    editedVideos = (allAssets ?? [])
      .filter(a => a.type === 'output_video' && a.metadata_json?.composition_revision)
      .sort((a, b) => String(b.created_at).localeCompare(String(a.created_at)));
    const next: Record<string, RenderOutput[]> = {};
    for (const j of jobs) {
      if (j.status === 'succeeded' && Array.isArray(j.outputs)) {
        next[j.id] = j.outputs;
      }
    }
    outputs = next;
  }

  async function chooseTake(outputId: string) {
    if (choosingTakeId) return;
    choosingTakeId = outputId;
    try {
      await selectRenderOutput(outputId);
      toast.success('Updated chosen take.');
      await refresh();
    } catch (e) {
      toast.error(errorMessage(e));
    } finally {
      choosingTakeId = '';
    }
  }

  // Approve all: every finished clip whose checks passed. The final video renders only
  // from approved clips; flagged or unfinished ones are listed, never approved.
  let approving = $state(false);
  let approvingOutputId = $state('');
  async function approveAll() {
    approving = true;
    try {
      const r = await post<{ message: string; skipped: unknown[] }>('/clips/approve-all', {});
      if (r.skipped?.length) toast.warning(r.message);
      else toast.success(r.message);
      outputs = {};
      await refresh();
    } catch (e) {
      toast.error(`Could not approve the clips. ${errorMessage(e)}`);
    } finally {
      approving = false;
    }
  }
  async function approveClip(outId: string, includeFlagged: boolean) {
    if (approvingOutputId) return;
    approvingOutputId = outId;
    try {
      const r = await post<{ message: string; skipped: unknown[] }>('/clips/approve-all', {
        output_ids: [outId],
        include_flagged: includeFlagged
      });
      if (r.skipped?.length) toast.warning(r.message);
      else toast.success(r.message || 'Clip approved.');
      outputs = {};
      await refresh();
    } catch (e) {
      toast.error(`Could not approve clip. ${errorMessage(e)}`);
    } finally {
      approvingOutputId = '';
    }
  }
  function isStalled(iso: string | null): boolean {
    if (!iso) return false;
    const t = new Date(iso.endsWith('Z') ? iso : iso + 'Z').getTime();
    return !Number.isNaN(t) && now - t > 180_000;
  }

  // Failed attempts are records, not queued work: clearing puts them away (free, nothing
  // is deleted) and every scene can still be made again.
  const failedCount = $derived(jobs.filter(j => j.status === 'failed' || j.status === 'canceled').length);
  let clearing = $state(false);
  async function clearFailed() {
    clearing = true;
    try {
      const r = await post<{ message: string }>('/render-jobs/clear-failed', {});
      toast.success(r.message);
      await refresh();
    } catch (e) {
      toast.error(`Could not clear the failed videos. ${errorMessage(e)}`);
    } finally {
      clearing = false;
    }
  }

  onMount(() => {
    refresh()
      .catch(e => (error = e.message))
      .finally(() => (loaded = true));
    const ticker = setInterval(() => (now = Date.now()), 1000);
    const onMutated = () => void refresh().catch(() => {});
    const unsubscribe = subscribeJobs(onMutated, onMutated);
    window.addEventListener('videoflow-workspace-mutated', onMutated);
    return () => {
      clearInterval(ticker);
      unsubscribe();
      window.removeEventListener('videoflow-workspace-mutated', onMutated);
    };
  });

  type PendingAction =
    | { kind: 'resubmit'; job: RenderJob }
    | { kind: 'delete-output'; outputId: string }
    | { kind: 'delete-job'; job: RenderJob }
    | { kind: 'delete-edited'; asset: Asset };
  let pendingAction = $state<PendingAction | null>(null);
  let actionBusy = $state(false);

  // Re-run a FAILED render (confirmed via in-app dialog).
  function reRenderJob(j: RenderJob) {
    pendingAction = { kind: 'resubmit', job: j };
  }

  async function runPendingAction() {
    const act = pendingAction;
    if (!act || actionBusy) return;
    actionBusy = true;
    if (act.kind === 'resubmit') rerunning = act.job.id;
    try {
      if (act.kind === 'resubmit') {
        await post(`/render-jobs/${act.job.id}/resubmit`, {});
        toast.success('Re-render started');
      } else if (act.kind === 'delete-output') {
        await del(`/outputs/${encodeURIComponent(act.outputId)}`);
        toast.success('Video take deleted.');
      } else if (act.kind === 'delete-job') {
        await del(`/render-jobs/${encodeURIComponent(act.job.id)}`);
        toast.success('Render deleted.');
      } else if (act.kind === 'delete-edited') {
        await del(`/assets/${encodeURIComponent(act.asset.id)}?force=1`);
        toast.success('Edited video deleted.');
      }
      pendingAction = null;
      await refresh();
      if (selectedId === '__edited__' && editedVideos.length === 0) {
        selectedId = groups[0]?.sceneId ?? null;
      }
    } catch (e) {
      toast.error(errorMessage(e));
    } finally {
      rerunning = '';
      actionBusy = false;
    }
  }

  // Group jobs by scene — humans browse renders per scene, not per job id. Only
  // scenes WITH render activity appear in the master list.
  type SceneGroup = {
    sceneId: string;
    title: string;
    jobs: RenderJob[]; // newest first
    active: RenderJob[];
    succeeded: number;
    failed: number;
    latest: string; // newest created_at, for ordering
    storyTime: number;
    storyOrder: number;
  };

  let groups: SceneGroup[] = $derived.by(() => {
    const titles = new Map(scenes.map(s => [s.id, s.title]));
    const storyPositions = sceneStoryPositions(scenes, scripts);
    const bySceneId = new Map<string, RenderJob[]>();
    for (const j of jobs) {
      const key = j.scene_id && titles.has(j.scene_id) ? j.scene_id : '__other__';
      if (!bySceneId.has(key)) bySceneId.set(key, []);
      bySceneId.get(key)!.push(j);
    }
    const out: SceneGroup[] = [];
    for (const [key, list] of bySceneId) {
      list.sort((a, b) => (b.created_at ?? '').localeCompare(a.created_at ?? ''));
      out.push({
        sceneId: key,
        title: key === '__other__' ? 'Other renders' : (titles.get(key) ?? key),
        jobs: list,
        active: list.filter(j => isActive(j.status)),
        succeeded: list.filter(j => j.status === 'succeeded').length,
        failed: list.filter(j => j.status === 'failed').length,
        latest: list[0]?.created_at ?? '',
        storyTime:
          storyPositions.get(key)?.time ?? new Date(scenes.find(s => s.id === key)?.created_at ?? 0).getTime(),
        storyOrder: storyPositions.get(key)?.order ?? 0
      });
    }
    if (groupSort === 'latest') {
      out.sort((a, b) => b.latest.localeCompare(a.latest));
    } else {
      out.sort(
        (a, b) =>
          (a.sceneId === '__other__' ? Number.MAX_SAFE_INTEGER : a.storyTime) -
            (b.sceneId === '__other__' ? Number.MAX_SAFE_INTEGER : b.storyTime) ||
          a.storyOrder - b.storyOrder ||
          a.title.localeCompare(b.title)
      );
    }
    return out;
  });

  const requestedSceneId = $derived(page.url.searchParams.get('scene_id') ?? '');
  let appliedQueryScene = '';
  const selectedGroup = $derived(groups.find(g => g.sceneId === selectedId) ?? null);

  // Keep selection valid as activity changes: honor ?scene_id= when present,
  // otherwise default to first group.
  $effect(() => {
    if (!loaded) return;
    if (requestedSceneId && requestedSceneId !== appliedQueryScene && groups.some(g => g.sceneId === requestedSceneId)) {
      appliedQueryScene = requestedSceneId;
      selectedId = requestedSceneId;
      return;
    }
    if (selectedId === '__edited__' && editedVideos.length) return;
    if (selectedId !== null && groups.some(g => g.sceneId === selectedId)) return;
    selectedId = groups.length ? groups[0].sceneId : editedVideos.length ? '__edited__' : null;
  });

  // A clip made with its own sound can have its speech checked (what is said, against
  // the script); a silent one has nothing to hear.
  function madeWithItsOwnSound(job: RenderJob, out: RenderOutput): boolean {
    const qa = out.qa_json && typeof out.qa_json === 'object' ? (out.qa_json as Record<string, unknown>) : {};
    const request = job.request_json ?? {};
    return !!qa.audio_check || !!qa.speech_timing || request.generate_audio === true || request.audio_mode === 'native';
  }

  function sceneOutputs(g: SceneGroup): { job: RenderJob; out: RenderOutput }[] {
    const res: { job: RenderJob; out: RenderOutput }[] = [];
    for (const j of g.jobs) {
      if (j.status !== 'succeeded') continue;
      for (const out of outputs[j.id] ?? []) res.push({ job: j, out });
    }
    // Ensure at most one chosen take per scene displays as selected (newest selected wins).
    let seenSelected = false;
    return res.map(entry => {
      if (!entry.out.selected) return entry;
      if (!seenSelected) {
        seenSelected = true;
        return entry;
      }
      return { ...entry, out: { ...entry.out, selected: false } };
    });
  }

  // Compact one-line status for a list row — "2 rendered · 1 failed", etc.
  function groupStatusLine(g: SceneGroup): string {
    if (g.active.length) {
      return g.active.length === 1 ? 'rendering…' : `${g.active.length} rendering…`;
    }
    const parts: string[] = [];
    if (g.succeeded) parts.push(`${g.succeeded} rendered`);
    if (g.failed) parts.push(`${g.failed} failed`);
    return parts.length ? parts.join(' · ') : 'no finished renders';
  }

  // Status-dot colour: amber while anything runs, red if any failed and nothing
  // succeeded, emerald when there is at least one finished output, else muted.
  function groupDot(g: SceneGroup): string {
    if (g.active.length) return 'bg-amber-500/80';
    if (g.succeeded) return 'bg-emerald-500/80';
    if (g.failed) return 'bg-red-500/80';
    return 'bg-border';
  }

  function statusLabel(status: string): string {
    return (
      (
        {
          succeeded: 'Done',
          failed: 'Failed',
          running: 'Rendering',
          queued: 'Waiting',
          pending: 'Waiting',
          reconciliation_required: 'Needs a check'
        } as Record<string, string>
      )[status] ?? status
    );
  }

  function selectGroup(id: string) {
    selectedId = id;
  }

  // Arrow-key navigation in the left list (when not typing in a field).
  function listKeydown(e: KeyboardEvent) {
    if (e.key !== 'ArrowDown' && e.key !== 'ArrowUp') return;
    if (!groups.length) return;
    const i = groups.findIndex(g => g.sceneId === selectedId);
    const next = e.key === 'ArrowDown' ? Math.min(groups.length - 1, i + 1) : Math.max(0, i - 1);
    if (next !== i || i === -1) {
      e.preventDefault();
      selectGroup(groups[next === -1 ? 0 : next].sceneId);
    }
  }
</script>

<svelte:head><title>Videos · VideoFlow</title></svelte:head>

{#snippet jobRow(j: RenderJob)}
  <div class="py-1 text-xs">
    <div class="flex flex-wrap items-center gap-2">
      <Badge variant={statusVariant(j.status)} class={isActive(j.status) ? 'animate-pulse' : ''}>{statusLabel(j.status)}</Badge>
      <span class="text-muted-foreground" title={j.model}>{j.provider || 'Video'} render</span>
      <span class="text-muted-foreground">{relativeTime(j.created_at)}</span>
      {#if j.status === 'reconciliation_required'}
      <div class="basis-full"><StuckVideo
        jobId={j.id}
        service={serviceName(j.provider)}
        reason={`${serviceName(j.provider)} took this request but has not said whether it made the video.`}
        onsettled={() => refresh().catch(() => {})} /></div>
    {/if}
    {#if j.status === 'failed'}
        <Button
          variant="outline"
          size="sm"
          class="ml-auto"
          disabled={!!rerunning || actionBusy}
          onclick={() => reRenderJob(j)}
        >
          <RefreshCw class="size-3 mr-1 {rerunning === j.id ? 'animate-spin' : ''}" />
          {rerunning === j.id ? 'submitting…' : 'Re-render'}
        </Button>
      {/if}
      {#if !isActive(j.status) && j.status !== 'reconciliation_required'}
        <Button
          variant="ghost"
          size="icon"
          class="size-7 text-muted-foreground hover:text-destructive {j.status === 'failed' ? '' : 'ml-auto'}"
          aria-label="Delete render job"
          title="Delete render job and its outputs"
          disabled={actionBusy}
          onclick={() => (pendingAction = { kind: 'delete-job', job: j })}
        >
          <Trash2 class="size-3.5" />
        </Button>
      {/if}
    </div>
    {#if j.status === 'failed'}
      <!-- Friendly mapped error + raw-detail expander -->
      <Collapsible class="mt-0.5">
        <div class="flex items-start gap-1.5">
          <span class="text-destructive" title={j.error || ''}>{friendlyError(j.error)}</span>
          {#if j.error}
            <CollapsibleTrigger
              class="shrink-0 inline-flex items-center gap-0.5 text-muted-foreground hover:text-foreground [&[data-state=open]>svg]:rotate-180"
            >
              details<ChevronDown class="size-3 transition-transform" />
            </CollapsibleTrigger>
          {/if}
        </div>
        {#if j.error}
          <CollapsibleContent>
            <pre class="mt-1 whitespace-pre-wrap break-words rounded-md border border-border bg-muted/40 p-2 text-[10px] text-muted-foreground">{j.error}</pre>
          </CollapsibleContent>
        {/if}
      </Collapsible>
    {/if}
  </div>
{/snippet}

<div class="flex h-full flex-col">
  <!-- Page header -->
  <div class="shrink-0 px-6 pt-6 pb-4 sm:px-8">
    <div class="flex flex-wrap items-start justify-between gap-3">
      <div class="space-y-1">
        <h1 class="text-2xl font-semibold tracking-tight">Videos</h1>
        <p class="text-sm text-muted-foreground">Scene clips and final exports. Watch, download, or combine them in the editor.</p>
      </div>
      {#if failedCount || groups.length > 0 || editedVideos.length > 0}
        <div class="flex flex-wrap gap-2">
          {#if failedCount}
            <Button variant="outline" disabled={clearing} onclick={clearFailed}>{clearing ? 'Clearing…' : `Clear ${failedCount} failed`}</Button>
          {/if}
          {#if groups.length > 0 || editedVideos.length > 0}
            <Button
              variant="outline"
              disabled={approving}
              title="Approve every finished clip whose checks passed. The final video renders only from approved clips."
              onclick={approveAll}><CheckCheck class="size-4" />{approving ? 'Approving…' : 'Approve all passed'}</Button>
            <Button href={editHref}><Clapperboard class="size-4" />Edit & combine</Button>
          {/if}
        </div>
      {/if}
    </div>
  </div>
  {#if loaded && !error && groups.length === 0 && editedVideos.length === 0}
    <div class="flex flex-1 items-center justify-center border-t border-border/70 p-6">
      <div class="w-full max-w-md rounded-xl border border-border/70 bg-card p-8 text-center shadow-xs">
        <div class="mx-auto mb-3 flex size-11 items-center justify-center rounded-xl bg-muted text-muted-foreground">
          <Clapperboard class="size-5" />
        </div>
        <h2 class="text-base font-semibold">No videos yet</h2>
        <p class="mt-1.5 text-sm text-muted-foreground">
          Describe a story in Studio or render a scene — finished clips and exports will appear here.
        </p>
        <div class="mt-5 flex justify-center">
          <Button href="/">Open Studio</Button>
        </div>
      </div>
    </div>
  {:else}
  <PaneGroup direction="horizontal" class="flex-1 min-h-0 border-t border-border">
    <!-- LEFT: scenes with render activity (the monitor) -->
    <Pane defaultSize={28} minSize={20} class="min-w-0">
      <div class="flex h-full flex-col">
        <!-- Advanced single-shot render affordance -->
        <div class="shrink-0 border-b border-border p-3">
          <div class="flex items-center gap-1" role="group" aria-label="Render scene order">
            <span class="mr-1 text-[11px] text-muted-foreground">Order:</span>
            {#each [{ value: 'latest', label: 'Latest' }, { value: 'story', label: 'Story order' }] as option}
              <button
                type="button"
                aria-pressed={groupSort === option.value}
                class="rounded-full px-2 py-0.5 text-[11px] transition-colors {groupSort === option.value ? 'bg-primary text-primary-foreground' : 'bg-muted text-muted-foreground hover:bg-accent'}"
                onclick={() => (groupSort = option.value as 'latest' | 'story')}>
                {option.label}
              </button>
            {/each}
          </div>
        </div>

        <!-- The list itself -->
        <!-- Named button group also supports arrow-key selection from its container. -->
        <!-- svelte-ignore a11y_no_noninteractive_tabindex, a11y_no_noninteractive_element_interactions -->
        <div
          class="min-h-0 flex-1 overflow-y-auto p-2 space-y-1.5 focus:outline-none focus-visible:outline-solid focus-visible:outline-2 focus-visible:outline-ring focus-visible:-outline-offset-2"
          tabindex="0"
          role="group"
          aria-label="Scenes with renders"
          onkeydown={listKeydown}>
          {#if !loaded}
            {#each Array(5) as _, i (i)}
              <div class="flex items-start gap-2.5 rounded-lg border border-transparent px-2.5 py-2">
                <Skeleton class="size-10 shrink-0 rounded-md" />
                <div class="flex-1 space-y-1.5">
                  <Skeleton class="h-3.5 w-32" />
                  <Skeleton class="h-3 w-40" />
                </div>
              </div>
            {/each}
          {:else if error}
            <div class="rounded-lg border border-border p-3">
              <p class="text-sm text-destructive mb-2">Could not load renders: {error}</p>
              <Button size="sm" variant="secondary"
                onclick={() => { error = ''; refresh().catch((e) => (error = e.message)); }}>Retry</Button>
            </div>
          {:else if groups.length === 0 && !editedVideos.length}
            <div class="rounded-lg border border-dashed border-border p-3">
              <div class="flex items-center gap-2 mb-1">
                <Clapperboard class="size-4" />
                <span class="font-medium text-sm">Render a scene to see it here</span>
              </div>
              <p class="text-sm text-muted-foreground">
                Open a scene in <a class="underline" href="/?view=story">Story</a> and render it. Finished videos appear here.
              </p>
            </div>
          {:else}
            {#if editedVideos.length}
              <button
                type="button"
                aria-pressed={selectedId === '__edited__'}
                onclick={() => selectGroup('__edited__')}
                class="flex w-full items-start gap-2.5 rounded-lg border px-2.5 py-2 text-left transition-colors {selectedId === '__edited__' ? 'border-primary/60 bg-accent' : 'border-transparent hover:border-border hover:bg-accent/50'}">
                <div
                  class="flex size-10 shrink-0 items-center justify-center rounded-md border border-border bg-muted/30 text-muted-foreground"><Film
                  class="size-4" /></div>
                <div class="min-w-0 flex-1"><span
                  class="block truncate text-sm font-medium">Edited videos</span><p
                  class="mt-0.5 truncate text-xs text-muted-foreground">{editedVideos.length} exported from the editor</p></div>
              </button>
            {/if}
            {#each groups as g (g.sceneId)}
              <button
                type="button"
                data-scene-row={g.sceneId}
                aria-pressed={g.sceneId === selectedId}
                onclick={() => selectGroup(g.sceneId)}
                class="group flex w-full items-start gap-2.5 rounded-lg border px-2.5 py-2 text-left transition-colors
                  {g.sceneId === selectedId
                    ? 'border-primary/60 bg-accent'
                    : 'border-transparent hover:border-border hover:bg-accent/50'}"
              >
                <div
                  class="flex size-10 shrink-0 items-center justify-center overflow-hidden rounded-md border border-border bg-muted/30 text-muted-foreground/50">
                  {#if (sceneOutputs(g)[0]?.out?.thumbnail_path || sceneOutputs(g)[0]?.out?.video_path) && !g.active.length}
                    {@const leadOut = sceneOutputs(g)[0].out}
                    <img src={thumbUrl(leadOut.thumbnail_path || leadOut.video_path, 160) ?? ''} alt="" loading="lazy" class="size-full object-cover" />
                  {:else if g.active.length}
                    <Loader2 class="size-4 animate-spin text-amber-500/80" />
                  {:else}
                    <Clapperboard class="size-4" />
                  {/if}
                </div>
                <div class="min-w-0 flex-1">
                  <div class="flex items-center gap-1.5">
                    <span class="size-2 shrink-0 rounded-full {groupDot(g)} {g.active.length ? 'animate-pulse' : ''}"></span>
                    <span class="truncate text-sm font-medium" title={g.title}>{g.title}</span>
                  </div>
                  <p class="mt-0.5 truncate text-xs text-muted-foreground">{groupStatusLine(g)}</p>
                </div>
              </button>
            {/each}
          {/if}
        </div>
      </div>
    </Pane>

    <Handle withHandle />

    <!-- RIGHT: selected scene's render detail (the gallery) -->
    <Pane defaultSize={72} minSize={40} class="min-w-0">
      <div class="h-full overflow-y-auto">
        {#if !loaded}
          <div class="p-5 space-y-4">
            <Skeleton class="h-6 w-56" />
            <div class="flex flex-wrap gap-4">
              <Skeleton class="h-44 w-[320px] rounded-lg" />
              <Skeleton class="h-44 w-[320px] rounded-lg" />
            </div>
          </div>
        {:else if selectedId === '__edited__' && editedVideos.length}
          <div class="p-5">
            <div class="mb-4 flex flex-wrap items-center gap-2"><h2
              class="truncate text-base font-semibold">Edited videos</h2><Button size="sm" variant="ghost"
              href={editHref}>Open editor</Button><Badge variant="secondary"
              class="ml-auto">{editedVideos.length} video{editedVideos.length === 1 ? '' : 's'}</Badge></div>
            <div class="flex flex-wrap gap-4">
              {#each editedVideos as v (v.id)}
                <div class="w-[320px] flex-none">
                  <VideoPreview path={v.file_path} poster={v.file_path} />
                  <p class="mt-2 truncate text-sm font-medium" title={v.name}>{v.name}</p>
                  <div class="mt-1.5 flex gap-1"><Button
                    size="sm"
                    variant="secondary"
                    class="flex-1"
                    href={mediaUrl(v.file_path) ?? ''}
                    download><Download class="mr-1 size-3" />Download</Button><Button
                    size="sm"
                    variant="ghost"
                    aria-label="Delete edited video"
                    title="Delete exported video"
                    disabled={actionBusy}
                    onclick={() => (pendingAction = { kind: 'delete-edited', asset: v })}
                  ><Trash2 class="size-3.5 text-destructive" /></Button></div>
                </div>
              {/each}
            </div>
          </div>
        {:else if selectedGroup}
          {#key selectedGroup.sceneId}
            {@const g = selectedGroup}
            {@const uncertainJobs = g.jobs.filter(j => j.status === 'reconciliation_required')}
            {@const historyJobs = g.jobs.filter(j => j.status !== 'reconciliation_required')}
            <div class="p-5">
              <!-- Header: scene title + at-a-glance counts -->
              <div class="flex flex-wrap items-center gap-2 mb-4">
                <h2
                  class="font-semibold text-base truncate"
                  title={g.title}>{g.title}</h2>{#if g.sceneId!=='__other__'}<Button
                  size="sm"
                  variant="ghost"
                  href={`/?view=story&scene_id=${encodeURIComponent(g.sceneId)}`}>Open scene</Button>{/if}
                <div class="flex items-center gap-1.5 ml-auto">
                  {#if g.active.length}
                    <Badge variant="secondary" class="animate-pulse">{g.active.length} in progress</Badge>
                  {/if}
                  {#if g.succeeded}
                    <Badge variant="secondary">{g.succeeded} video{g.succeeded === 1 ? '' : 's'}</Badge>
                  {/if}
                  {#if g.failed}
                    <Badge variant="destructive">{g.failed} failed</Badge>
                  {/if}
                </div>
              </div>

              <!-- Running jobs pulse strip (top) -->
              {#if g.active.length}
                <div class="mb-4 space-y-1.5">
                  {#each g.active as j (j.id)}
                    <div class="flex flex-wrap items-center gap-2 rounded-md border border-border bg-muted/40 px-3 py-2 text-xs">
                      <Loader2 class="size-3.5 animate-spin text-muted-foreground" />
                      <Badge variant="secondary">{j.stage || j.status}</Badge>
                      {#if j.progress}
                        <span class="text-foreground">{j.progress}</span>
                      {/if}
                      <span class="text-muted-foreground">{j.model?.split('/').slice(-2).join('/')}</span>
                      <span class="ml-auto font-mono tabular-nums text-muted-foreground" title="Elapsed">
                        {elapsed(j.created_at)}
                      </span>
                      {#if isStalled(j.created_at)}
                        <div class="basis-full flex flex-wrap items-center gap-2 pt-1 text-[11px] text-muted-foreground">
                          <span>Taking longer than usual — check provider status or refresh.</span>
                          <Button type="button" variant="outline" size="sm" class="h-6 px-2 text-[11px]" onclick={() => void refresh()}>
                            Refresh status
                          </Button>
                          <a href="/?view=studio" class="underline underline-offset-4 text-foreground">Ask assistant</a>
                        </div>
                      {/if}
                    </div>
                  {/each}
                </div>
              {/if}

              <!-- Uncertain jobs are never collapsed behind history -->
              {#if uncertainJobs.length}
                <div class="mb-4 space-y-2 rounded-lg border border-amber-500/60 bg-amber-500/10 p-3">
                  <div class="text-xs font-semibold text-amber-200">Needs a check before rendering again</div>
                  <div class="divide-y divide-border/60">
                    {#each uncertainJobs as j (j.id)}
                      {@render jobRow(j)}
                    {/each}
                  </div>
                </div>
              {/if}

              <!-- Output gallery: each take is a card → open in editor -->
              {#if sceneOutputs(g).length}
                <div class="flex flex-wrap gap-4">
                  {#each sceneOutputs(g) as { job, out } (out.id)}
                    {@const clipFlagged =
                      needsAttention(readSelfCheck(out.qa_json, 'self_check')) ||
                      needsAttention(readSelfCheck(out.qa_json, 'audio_check'))}
                    <div class="flex-none w-[320px] {out.selected ? 'rounded-lg ring-2 ring-primary ring-offset-2 ring-offset-background' : ''}">
                      <div class="relative">
                        <VideoPreview
                          path={out.captioned_path || out.video_path}
                          poster={out.thumbnail_path || out.video_path}
                        />
                        {#if out.selected}
                          <Badge class="absolute left-2 top-2 gap-1">
                            <Star class="size-3 fill-current" />Chosen take
                          </Badge>
                        {:else if sceneOutputs(g).length > 1}
                          <Button
                            size="sm"
                            variant="secondary"
                            class="absolute left-2 top-2 h-6 px-2 text-[11px] opacity-90 hover:opacity-100"
                            disabled={!!choosingTakeId}
                            onclick={() => chooseTake(out.id)}
                          >
                            <Star class="mr-1 size-3" />{choosingTakeId === out.id ? 'Saving…' : 'Choose take'}
                          </Button>
                        {/if}
                        {#if out.captioned_path}
                          <Badge variant="secondary" class="absolute right-2 top-2">Captions on</Badge>
                        {/if}
                        {#if clipApproved(out.qa_json)}
                          <Badge class="absolute bottom-2 left-2 gap-1"><CheckCheck class="size-3" />Approved</Badge>
                        {/if}
                      </div>

                      <!-- Primary: open in the video editor (trim, captions, music, export) -->
                      <div class="mt-2 flex flex-wrap gap-1.5">
                        <Button size="sm" class="flex-1" href={editOutputHref(out.id)} title="Trim, add captions and music, then export">
                          <Clapperboard class="size-3.5 mr-1.5" />Edit video
                        </Button>
                        {#if !clipApproved(out.qa_json)}
                          <Button
                            size="sm"
                            variant={clipFlagged ? 'outline' : 'secondary'}
                            disabled={!!approvingOutputId}
                            onclick={() => approveClip(out.id, clipFlagged)}
                          >
                            <CheckCheck class="size-3.5 mr-1" />{approvingOutputId === out.id ? 'Approving…' : clipFlagged ? 'Keep & approve' : 'Approve'}
                          </Button>
                        {/if}
                        {#if madeWithItsOwnSound(job, out)}
                          <Button
                            size="sm"
                            variant="outline"
                            href={`${editOutputHref(out.id)}&panel=voice`}
                            title="Replace this clip's dialogue with a consistent saved voice"
                          >
                            <Mic class="size-3.5 mr-1" />Fix voice
                          </Button>
                        {/if}
                      </div>
                      <SelfCheck kind="clip" id={out.id} record={out.qa_json} compact onchange={() => void refresh()} />
                      {#if madeWithItsOwnSound(job, out)}<SelfCheck kind="clip_audio" id={out.id} record={out.qa_json} compact onchange={() => void refresh()} />{/if}

                      <!-- Download controls (raw vs captioned). Captioned shown
                           first when available. -->
                      <div class="flex flex-wrap items-center gap-1 mt-1.5">
                        {#if out.captioned_path}
                          <Button
                            variant="secondary"
                            size="sm"
                            class="flex-1"
                            href={downloadUrl(out.id, 'captioned')}
                            download
                            title="Download the captioned video"
                          >
                            <Download class="size-3 mr-1" />Download
                          </Button>
                        {/if}
                        <Button
                          variant={out.captioned_path ? 'ghost' : 'secondary'}
                          size="sm"
                          class="flex-1"
                          href={downloadUrl(out.id, 'raw')}
                          download
                          title="Download the original (uncaptioned) video"
                        >
                          <Download class="size-3 mr-1" />{out.captioned_path ? 'No captions' : 'Download'}
                        </Button>
                        <Button
                          variant="ghost"
                          size="icon"
                          class="size-8 shrink-0 text-muted-foreground hover:text-destructive"
                          aria-label="Delete render take"
                          title="Delete this video take"
                          disabled={actionBusy}
                          onclick={() => (pendingAction = { kind: 'delete-output', outputId: out.id })}
                        >
                          <Trash2 class="size-3.5" />
                        </Button>
                      </div>
                    </div>
                  {/each}
                </div>
              {:else if !g.active.length}
                <div class="rounded-lg border border-dashed border-border p-8 text-center text-sm text-muted-foreground">
                  Render this scene to create an output.
                </div>
              {/if}

              <!-- Compact failed/running jobs strip — collapsed behind "history (N)"
                   when there are more than 2 jobs. -->
              {#if historyJobs.length}
                <div class="mt-5 border-t border-border pt-3">
                  {#if historyJobs.length > 2}
                    <Collapsible>
                      <CollapsibleTrigger
                        class="flex items-center gap-1 text-xs text-muted-foreground hover:text-foreground [&[data-state=open]>svg.chev]:rotate-180"
                      >
                        <History class="size-3" />
                        Render history ({historyJobs.length})
                        <ChevronDown class="chev size-3 transition-transform" />
                      </CollapsibleTrigger>
                      <CollapsibleContent>
                        <div class="mt-1 divide-y divide-border/60">
                          {#each historyJobs as j (j.id)}
                            {@render jobRow(j)}
                          {/each}
                        </div>
                      </CollapsibleContent>
                    </Collapsible>
                  {:else}
                    <div class="divide-y divide-border/60">
                      {#each historyJobs as j (j.id)}
                        {@render jobRow(j)}
                      {/each}
                    </div>
                  {/if}
                </div>
              {/if}
            </div>
          {/key}
        {:else}
          <div class="flex h-full flex-col items-center justify-center text-center text-muted-foreground p-8">
            <ListVideo class="size-10 mb-3 opacity-40" />
            <p class="text-sm">No renders to show</p>
            <p class="text-xs mt-1 max-w-xs">
              Open a scene in <a class="underline" href="/?view=story">Story</a> and render it.
            </p>
          </div>
        {/if}
      </div>
    </Pane>
  </PaneGroup>
  {/if}
</div>

<Dialog.Root open={pendingAction !== null} onOpenChange={open => !open && !actionBusy && (pendingAction = null)}>
  <Dialog.Content>
    <Dialog.Header>
      <Dialog.Title>
        {#if pendingAction?.kind === 'resubmit'}
          Start a new paid re-render?
        {:else if pendingAction?.kind === 'delete-edited'}
          Delete exported video?
        {:else if pendingAction?.kind === 'delete-job'}
          Delete render job?
        {:else}
          Delete video take?
        {/if}
      </Dialog.Title>
      <Dialog.Description>
        {#if pendingAction?.kind === 'resubmit'}
          Start a new paid video generation using this job’s saved inputs?
        {:else if pendingAction?.kind === 'delete-edited'}
          Remove “{pendingAction.asset.name}” from exported videos?
        {:else if pendingAction?.kind === 'delete-job'}
          Delete this render history entry and any video files created by it?
        {:else}
          Permanently remove this video take? If another take exists for this clip, it becomes the chosen take.
        {/if}
      </Dialog.Description>
    </Dialog.Header>
    <Dialog.Footer>
      <Button type="button" variant="outline" size="sm" disabled={actionBusy} onclick={() => (pendingAction = null)}>
        Cancel
      </Button>
      <Button
        type="button"
        variant={pendingAction?.kind === 'resubmit' ? 'default' : 'destructive'}
        size="sm"
        disabled={actionBusy}
        onclick={runPendingAction}
      >
        {#if pendingAction?.kind === 'resubmit'}
          {actionBusy ? 'Starting…' : 'Start re-render'}
        {:else}
          <Trash2 class="mr-1 size-3.5" />{actionBusy ? 'Deleting…' : 'Delete'}
        {/if}
      </Button>
    </Dialog.Footer>
  </Dialog.Content>
</Dialog.Root>
