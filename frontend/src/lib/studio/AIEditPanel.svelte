<script lang="ts">
  // The AI editor (internal/api/ai_edit.go): a separate local AI session edits the
  // finished film and proposes a new edit; VideoFlow checks it and saves it as a
  // revision labelled "AI edit proposal". Here the owner starts it, follows its stage,
  // reads what it changed and accepts, discards or opens it on the timeline.
  import { onDestroy, onMount, untrack } from 'svelte';
  import { get, post } from '$lib/api';
  import { runBackgroundOp, type Op } from '$lib/ops';
  import { errorMessage } from '$lib/errors';
  import { Button } from '$lib/components/ui/button';
  import { directorEngineName } from '$lib/director/session-state';
  import { LoaderCircle, Sparkles } from '@lucide/svelte';
  import { aiEditHeadline } from '$lib/composition/ai-edit';
  import type { AIEditNote, AIEditResult } from '$lib/composition/types';

  let {
    scriptId,
    revision = '',
    proposal = '',
    auto = false,
    autoStart,
    autoAccept,
    initialInstruction = '',
    initialAllowSpeechEdits = false,
    dirty = false,
    onopen,
    onexport,
    onsavefirst,
    onstarted,
    onbusy,
    onran
  }: {
    /** The story whose film is edited. */
    scriptId: string;
    /** The saved edit to improve; empty takes the project's current edit. */
    revision?: string;
    /** A proposal to review instead of starting a new run. */
    proposal?: string;
    /** Full auto: start at once, keep the proposal when every check passes, export. */
    auto?: boolean;
    /** Auto-start the delegated AI edit session on mount (defaults to `auto`). */
    autoStart?: boolean;
    /** Auto-accept and export passing proposals (defaults to `auto`). */
    autoAccept?: boolean;
    /** Pre-filled editing direction from chat/planner. */
    initialInstruction?: string;
    /** Pre-filled override allowing speech/timing edits. */
    initialAllowSpeechEdits?: boolean;
    /** Whether timeline has unsaved changes that should be saved first. */
    dirty?: boolean;
    /** Open a saved edit on the timeline. */
    onopen?: (revision: string) => void;
    /** Open/export the proposal revision. */
    onexport?: (revision: string) => Promise<void> | void;
    /** Save unsaved timeline changes before running AI edit. */
    onsavefirst?: () => Promise<string | undefined>;
    /** Called once a run starts (chat: the card no longer starts by itself). */
    onstarted?: () => void;
    /** Notifies parent while a delegated AI edit run is in flight. */
    onbusy?: (busy: boolean) => void;
    /** Notifies parent when a proposal finishes or is decided. */
    onran?: (result: AIEditResult | { status?: string; revision?: string }) => void;
  } = $props();

  let running = $state(false);
  $effect(() => {
    const b = running;
    untrack(() => onbusy?.(b));
  });
  let stage = $state('');
  let error = $state('');
  let result = $state<AIEditResult | null>(null);
  let note = $state<AIEditNote | null>(null);
  let deciding = $state(false);
  let listening = $state(false);
  let heard = $state(false);
  let instruction = $state(untrack(() => initialInstruction));
  let allowSpeechEdits = $state(untrack(() => initialAllowSpeechEdits));
  let liveEngine = $state('');
  let liveSkills = $state<string[]>([]);
  let liveTools = $state<string[]>([]);
  let poll: ReturnType<typeof setInterval> | undefined;
  let watchScope = new AbortController();
  onDestroy(() => {
    clearInterval(poll);
    watchScope.abort();
  });

  const effectiveAutoStart = $derived(autoStart ?? auto);
  const effectiveAutoAccept = $derived(autoAccept ?? auto);
  const shown = $derived(result?.revision ?? proposal);
  const status = $derived(note?.status ?? result?.status ?? '');
  const lines = $derived(result?.diff?.lines ?? note?.diff?.lines ?? []);
  const warnings = $derived(result?.warnings?.length ? result.warnings : (note?.warnings ?? []));
  const summary = $derived(result?.summary ?? note?.summary ?? '');
  const headline = $derived(status === 'discarded' ? '' : aiEditHeadline({ ...(result ?? {}), status }));
  const refined = $derived((result?.pass ?? note?.pass ?? 1) >= 2 || !!note?.refined_by);
  const subagentEngine = $derived(result?.engine ?? note?.engine ?? liveEngine);
  const subagentSkills = $derived(result?.skills?.length ? result.skills : liveSkills);
  const subagentTools = $derived(result?.tools?.length ? result.tools : liveTools);

  onMount(() => {
    if (proposal) void loadNote(proposal);
    else if (effectiveAutoStart) void start();
  });

  async function loadNote(rev: string) {
    try {
      const r = await get<{ note: AIEditNote; listen?: unknown }>(`/compositions/${encodeURIComponent(rev)}/ai-edit`);
      note = r.note;
      heard = !!r.listen;
    } catch (e) {
      error = errorMessage(e);
    }
  }

  // The op's stage, read while it runs (the op stream only says when it ends).
  function follow(opId: string) {
    clearInterval(poll);
    if (!opId) return;
    poll = setInterval(async () => {
      try {
        const op = await get<Op<AIEditResult>>(`/ops/${encodeURIComponent(opId)}`);
        if (op?.status === 'running' && op.result_json) {
          if (op.result_json.stage) stage = op.result_json.stage;
          if (op.result_json.engine) liveEngine = op.result_json.engine;
          if (op.result_json.skills?.length) liveSkills = op.result_json.skills;
          if (op.result_json.tools?.length) liveTools = op.result_json.tools;
        }
      } catch {
        /* the stage line is a nicety; completion still arrives */
      }
    }, 4000);
  }

  async function start(refine = false, explicitRevision?: string) {
    const acceptOnPass = effectiveAutoAccept;
    running = true;
    error = '';
    stage = 'Starting the AI editor';
    onstarted?.();
    const targetRev = explicitRevision ?? revision;
    const body = refine
      ? {
          revision: shown,
          refine: true,
          ...(instruction.trim() ? { instruction: instruction.trim() } : {}),
          ...(allowSpeechEdits ? { allow_speech_edits: true } : {})
        }
      : {
          revision: targetRev,
          auto_accept: acceptOnPass,
          export: acceptOnPass,
          ...(instruction.trim() ? { instruction: instruction.trim() } : {}),
          ...(allowSpeechEdits ? { allow_speech_edits: true } : {})
        };
    const settle = async (op: Op<AIEditResult>) => {
      clearInterval(poll);
      running = false;
      result = op.result_json ?? null;
      note = null;
      heard = false;
      if (op.status !== 'succeeded' && !result?.reasons?.length) error = op.error || 'The AI editor stopped.';
      if (result?.revision && (result.status === 'proposed' || result.status === 'accepted')) await loadNote(result.revision);
      if (op.status === 'succeeded' && result) onran?.(result);
    };
    try {
      await runBackgroundOp<AIEditResult>(`/scripts/${encodeURIComponent(scriptId)}/ai-edit`, body, {
        label: refine ? 'AI edit (refine by ear)' : 'AI edit',
        signal: watchScope.signal,
        onStarted: opId => follow(opId),
        onDone: settle,
        onFail: settle
      });
    } catch (e) {
      clearInterval(poll);
      running = false;
      error = errorMessage(e);
    }
  }

  async function decide(decision: 'accept' | 'discard') {
    if (!shown) return;
    deciding = true;
    error = '';
    try {
      const r = await post<{ note: AIEditNote; open_revision: string }>(`/compositions/${encodeURIComponent(shown)}/ai-edit`, { decision });
      note = r.note;
      onran?.({ ...(result ?? {}), revision: shown, status: r.note.status });
      if (decision === 'accept') onopen?.(shown);
      else if (r.open_revision && r.open_revision !== shown) onopen?.(r.open_revision);
    } catch (e) {
      error = errorMessage(e);
    } finally {
      deciding = false;
    }
  }

  async function listen() {
    if (!shown) return;
    listening = true;
    error = '';
    try {
      await runBackgroundOp(`/compositions/${encodeURIComponent(shown)}/listen`, {}, {
        label: 'Listening to the film',
        signal: watchScope.signal,
        onDone: () => {
          heard = true;
          listening = false;
        },
        onFail: op => {
          error = op.error || 'Listening failed.';
          listening = false;
        }
      });
    } catch (e) {
      listening = false;
      error = errorMessage(e);
    }
  }
</script>

<div class="grid gap-2 text-sm" data-testid="ai-edit">
  {#if !shown && !running && !result}
    <p class="text-xs text-muted-foreground">
      A separate local AI session edits the finished film for speed, transitions, titles, motion overlays, caption style, sound effects, ambience and volumes. Nothing changes until you accept. Free: local AI and CPU time.
    </p>
    <div class="grid gap-2">
      <label class="grid gap-1 text-xs font-medium">
        Edit instructions (optional)
        <textarea
          rows="2"
          class="w-full rounded-md border border-border bg-background px-2 py-1.5 text-xs font-normal text-foreground"
          placeholder="e.g. speed up slow sections to 1.25×, add crossfades between scenes, tighten gaps…"
          bind:value={instruction}
        ></textarea>
      </label>
      <label class="inline-flex cursor-pointer select-none items-center gap-2 text-xs text-muted-foreground">
        <input type="checkbox" class="size-3.5 accent-primary" bind:checked={allowSpeechEdits} />
        Allow speech &amp; caption timing edits (cuts, speed, J/L cuts)
      </label>
    </div>
    <div class="flex flex-wrap items-center gap-2">
      {#if dirty && onsavefirst}
        <Button
          size="sm"
          class="rounded-full px-4"
          disabled={!scriptId}
          onclick={async () => {
            const saved = await onsavefirst();
            if (saved) await start(false, saved);
          }}
        >
          <Sparkles class="size-4" />Save &amp; start AI edit
        </Button>
      {:else}
        <Button size="sm" class="rounded-full px-4" disabled={!scriptId} onclick={() => start()}>
          <Sparkles class="size-4" />Start the AI edit
        </Button>
      {/if}
      {#if !scriptId}
        <span class="text-xs text-muted-foreground">Open or assemble a story video first to use AI edit.</span>
      {/if}
    </div>
  {/if}

  {#if running}
    <p class="flex items-center gap-2 text-xs" role="status"><LoaderCircle class="size-4 animate-spin"/>{stage || 'Working…'}</p>
  {/if}
  {#if (running || shown || result) && (subagentEngine || subagentSkills.length || subagentTools.length)}
    <p class="text-xs text-muted-foreground">
      {#if subagentEngine}Subagent: {directorEngineName(subagentEngine)}{/if}{#if subagentSkills.length}{subagentEngine ? ' · ' : ''}Skills: {subagentSkills.join(', ')}{/if}{#if subagentTools.length}{subagentEngine || subagentSkills.length ? ' · ' : ''}Tools: {subagentTools.join(', ')}{/if}
    </p>
  {/if}

  {#if headline}<p class="text-xs font-medium">{headline}</p>{/if}
  {#if status === 'discarded'}<p class="text-xs font-medium">Discarded. The edit before it is your current edit again.</p>{/if}
  {#if summary}<p class="text-xs text-muted-foreground">{summary}</p>{/if}
  {#if lines.length}
    <ul class="list-disc pl-5 text-xs">{#each lines as line (line)}<li>{line}</li>{/each}</ul>
  {/if}
  {#if warnings.length}
    <ul class="space-y-1 rounded-md border border-amber-500/40 bg-amber-500/10 px-2.5 py-1.5 text-xs text-amber-700 dark:text-amber-300">
      {#each warnings as w (w)}<li>{w}</li>{/each}
    </ul>
  {/if}
  {#if result?.reasons?.length}
    <ul class="list-disc pl-5 text-xs text-destructive" aria-label="Why it was not kept">{#each result.reasons as reason (reason)}<li>{reason}</li>{/each}</ul>
  {/if}
  {#if result?.video_url}<a class="text-xs underline" href={result.video_url} target="_blank" rel="noreferrer">Watch the exported video</a>{/if}
  {#if error}
    <div role="alert" class="flex flex-wrap items-center gap-2 text-xs text-destructive">
      <span>{error}</span>
      {#if !running && !shown}
        <Button size="sm" variant="outline" disabled={!scriptId} onclick={() => start()}>Try again</Button>
      {/if}
    </div>
  {/if}

  {#if shown && (status === 'proposed' || status === 'accepted')}
    <div class="flex flex-wrap gap-2">
      {#if status === 'proposed'}<Button size="sm" disabled={deciding || running || listening} onclick={() => decide('accept')}>Accept</Button>{/if}
      <Button size="sm" variant="outline" disabled={deciding || running || listening} onclick={() => decide('discard')}>{status === 'accepted' ? 'Undo (back to the edit before)' : 'Discard'}</Button>
      <Button size="sm" variant="ghost" href={`/?view=edit&revision=${encodeURIComponent(shown)}`} data-sveltekit-reload onclick={(e: MouseEvent) => { if (onopen) { e.preventDefault(); onopen(shown); } }}>Open in timeline</Button>
      {#if onexport}
        <Button size="sm" variant="outline" disabled={deciding || running || listening} onclick={() => onexport?.(shown)}>Export proposal</Button>
      {/if}
    </div>
    {#if running || listening}
      <p class="text-xs text-muted-foreground">Accept and discard unlock once {listening ? 'listening' : 'refining'} finishes.</p>
    {/if}
    {#if !refined}
      <details class="text-xs text-muted-foreground">
        <summary class="cursor-pointer select-none hover:text-foreground">Refine once by ear</summary>
        <p class="mt-1">After you export this proposal, earshot can listen to the film second by second and the AI editor gets one pass to correct the sound. It never loops.</p>
        <div class="mt-2 flex flex-wrap gap-2">
          <Button size="sm" variant="outline" disabled={listening || running} onclick={listen}>{listening ? 'Listening…' : heard ? 'Listened ✓' : 'Listen to the export'}</Button>
          <Button size="sm" variant="outline" disabled={!heard || running} onclick={() => start(true)}>Refine once</Button>
        </div>
      </details>
    {/if}
  {/if}
</div>
