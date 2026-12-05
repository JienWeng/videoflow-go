<script lang="ts">
  import { onDestroy, untrack } from 'svelte';
  import { applyChatPlan, undoBatchRevision } from '$lib/api';
  import { errorMessage } from '$lib/errors';
  import { runBackgroundOp, type Op } from '$lib/ops';
  import { Button } from '$lib/components/ui/button';
  import { Badge } from '$lib/components/ui/badge';
  import * as Item from '$lib/components/ui/item';
  import Check from '@lucide/svelte/icons/check';
  import LoaderCircle from '@lucide/svelte/icons/loader-circle';
  import Play from '@lucide/svelte/icons/play';
  import RotateCcw from '@lucide/svelte/icons/rotate-ccw';
  import Trash2 from '@lucide/svelte/icons/trash-2';
  import X from '@lucide/svelte/icons/x';
  import { toast } from 'svelte-sonner';
  import { ACTION_LABELS, videoOptionLabel, type OpHandle } from './action-helpers';
  import { executeSharedChatStep, navHrefFor, proposalPath } from './executors';
  import {
    DESTRUCTIVE_ACTION_SET,
    actionCostClass,
    partitionPlanSteps,
    resolveStepVariables,
    shouldAutoRunPlan,
    type ChatMode
  } from './policy';
  import type { ChatActionStep, ChatIntent, ChatOptions, RunContext } from './types';

  type StepStatus = 'pending' | 'running' | 'done' | 'failed' | 'skipped';

  let {
    intent,
    options,
    mode = 'manual',
    autoRun = false,
    onautostart,
    onbusy,
    onran,
    onfocus,
    onop,
    onautopilot
  }: {
    intent: ChatIntent;
    options?: ChatOptions;
    mode?: ChatMode;
    autoRun?: boolean;
    onautostart?: () => void;
    onbusy?: (busy: boolean) => void;
    onran?: (result: unknown, ctx?: RunContext) => void | Promise<void>;
    onfocus?: (id: string) => void;
    onop?: (label: string, ctx: RunContext) => OpHandle | undefined;
    onautopilot?: (run: {
      script_id?: string;
      scene_ids?: string[];
      videos_only?: boolean;
      keyframes_only?: boolean;
      resync_export?: boolean;
    }) => void | Promise<void>;
  } = $props();

  let unmounted = false;
  onDestroy(() => {
    unmounted = true;
  });

  function intentToFallbackSteps(src: ChatIntent): ChatActionStep[] {
    if (Array.isArray(src.steps) && src.steps.length > 0) {
      return src.steps;
    }
    return [
      {
        action: src.action,
        summary: src.idea ?? src.instruction ?? ACTION_LABELS[src.action] ?? src.action,
        scene_id: src.scene_id,
        after_scene_id: src.after_scene_id,
        after_shot_id: src.after_shot_id,
        scene_ids: src.scene_ids,
        shot_id: src.shot_id,
        shot_ids: src.shot_ids,
        merge_ids: src.merge_ids,
        character_id: src.character_id,
        character_ids: src.character_ids,
        asset_id: src.asset_id,
        asset_type: src.asset_type,
        output_id: src.output_id,
        script_id: src.script_id,
        episode_number: src.episode_number,
        episode_title: src.episode_title,
        scene_count: src.scene_count,
        operation: src.operation,
        job_id: src.job_id,
        op_id: src.op_id,
        revision_id: src.revision_id,
        batch_id: src.batch_id,
        switch_to: src.switch_to,
        sound_mode: src.sound_mode,
        music: src.music,
        editor_panel: src.editor_panel,
        target_duration: src.target_duration,
        target_language: src.target_language,
        composition_revision: src.composition_revision,
        allow_speech_edits: src.allow_speech_edits,
        steering_note: src.steering_note,
        pause_after_stage: src.pause_after_stage,
        skip_scene_ids: src.skip_scene_ids,
        skip_steps: src.skip_steps,
        instruction: src.instruction ?? src.idea ?? undefined,
        edit_current: src.edit_current,
        character_changes: src.character_changes,
        asset_changes: src.asset_changes,
        asset_review: src.asset_review,
        scene_changes: src.scene_changes,
        production_changes: src.production_changes,
        shot_changes: src.shot_changes,
        spoken_lines_op: src.spoken_lines_op,
        voice_changes: src.voice_changes,
        style_changes: src.style_changes,
        settings_changes: src.settings_changes,
        brand_changes: src.brand_changes,
        shot_details: src.shot_details
      }
    ];
  }

  const steps = $derived(intentToFallbackSteps(intent));
  let checked = $state<boolean[]>(
    untrack(() => steps.map(s => actionCostClass(s.action) !== 'destructive'))
  );
  $effect(() => {
    const len = steps.length;
    if (checked.length !== len) {
      checked = steps.map(s => actionCostClass(s.action) !== 'destructive');
    }
  });

  let statuses = $state<StepStatus[]>(untrack(() => steps.map(() => 'pending')));
  let stepErrors = $state<Record<number, string>>({});
  let busy = $state(false);
  let ran = $state(false);
  let undoing = $state(false);
  let undone = $state(false);
  let batchRevisionIds = $state<string[]>([]);

  $effect(() => {
    const b = busy;
    untrack(() => onbusy?.(b));
  });

  const selectedCount = $derived(checked.filter(Boolean).length);
  const hasDestructiveSelected = $derived(
    steps.some((s, i) => checked[i] && DESTRUCTIVE_ACTION_SET.has(s.action))
  );
  const anyUndoable = $derived(!undone && batchRevisionIds.length > 0);

  function costBadge(action: string): { label: string; variant: 'secondary' | 'outline' | 'destructive' } {
    const cls = actionCostClass(action);
    if (cls === 'destructive') return { label: 'Destructive', variant: 'destructive' };
    if (cls === 'paid') return { label: 'Credits', variant: 'secondary' };
    if (cls === 'visual') return { label: 'Image credits', variant: 'outline' };
    return { label: 'Free', variant: 'outline' };
  }

  function stepSubtitle(step: ChatActionStep): string {
    if (step.summary && step.summary.trim() && step.summary.trim() !== ACTION_LABELS[step.action]) {
      return step.summary.trim();
    }
    const parts: string[] = [];
    if (step.scene_id) {
      const s = options?.scenes?.find(x => x.id === step.scene_id);
      parts.push(s?.title || step.scene_id);
    }
    if (step.character_id) {
      const c = options?.characters?.find(x => x.id === step.character_id);
      parts.push(c?.name || step.character_id);
    }
    if (step.output_id) {
      const o = options?.outputs?.find(x => x.id === step.output_id);
      parts.push(o ? videoOptionLabel(o) : step.output_id);
    }
    if (step.instruction) parts.push(step.instruction);
    if (step.steering_note) parts.push(step.steering_note);
    if (step.music) parts.push(`Music: ${step.music}`);
    if (step.target_language) parts.push(step.target_language);
    return parts.join(' · ');
  }

  function runBg(
    path: string,
    body: unknown,
    label: string,
    ctx: RunContext
  ): Promise<Op> {
    return new Promise((resolve, reject) => {
      const handle = onop?.(label, ctx);
      void runBackgroundOp(proposalPath(path, intent.director_proposal), body, {
        label,
        onStarted: opId => handle?.started?.(opId),
        onDone: async op => {
          await handle?.done(op);
          resolve(op);
        },
        onFail: op => {
          handle?.fail(op);
          reject(new Error(op.error || `${label} failed.`));
        }
      }).catch(reject);
    });
  }

  async function executeSingleStep(step: ChatActionStep): Promise<Record<string, unknown>> {
    const res = await executeSharedChatStep(step, {
      proposal: intent.director_proposal,
      mode,
      options,
      runBg,
      onautopilot
    });
    if (!res.handled) {
      throw new Error(`Unsupported step action: ${step.action}`);
    }
    return res;
  }

  async function applySelected() {
    if (busy || selectedCount === 0) return;
    busy = true;
    stepErrors = {};
    statuses = steps.map((_, i) => (checked[i] ? 'pending' : 'skipped'));

    const chunks = partitionPlanSteps(steps, checked);
    const resolvedByIndex: Record<number, Record<string, unknown>> = {};
    let focusTarget: string | undefined;

    try {
      for (const chunk of chunks) {
        if (chunk.kind === 'batch') {
          for (const idx of chunk.indices) statuses[idx] = 'running';
          const localMap: Record<number, number> = {};
          chunk.indices.forEach((origIdx, localIdx) => {
            localMap[origIdx] = localIdx;
          });
          const payloadSteps = chunk.steps.map(st =>
            resolveStepVariables(st, resolvedByIndex, localMap)
          );
          try {
            const resp = await applyChatPlan({
              label: intent.reply?.slice(0, 80) || `${payloadSteps.length} chat edit(s)`,
              steps: payloadSteps as Record<string, unknown>[]
            });
            if (resp.batch_revision_id) {
              batchRevisionIds = [...batchRevisionIds, resp.batch_revision_id];
            }
            chunk.indices.forEach((origIdx, localIdx) => {
              const r = (resp.results?.[localIdx] ?? {}) as Record<string, unknown>;
              resolvedByIndex[origIdx] = r;
              statuses[origIdx] = 'done';
              if (typeof r.id === 'string' && r.id) focusTarget = r.id;
              else if (typeof r.scene_id === 'string' && r.scene_id) focusTarget = r.scene_id;
            });
          } catch (err) {
            const msg = errorMessage(err);
            for (const idx of chunk.indices) {
              statuses[idx] = 'failed';
              stepErrors[idx] = msg;
            }
            throw err;
          }
        } else {
          const idx = chunk.index;
          statuses[idx] = 'running';
          const resolvedStep = resolveStepVariables(chunk.step, resolvedByIndex);
          try {
            const r = await executeSingleStep(resolvedStep);
            resolvedByIndex[idx] = r;
            statuses[idx] = 'done';
            if (typeof r.id === 'string' && r.id) focusTarget = r.id;
            else if (typeof r.scene_id === 'string' && r.scene_id) focusTarget = r.scene_id;
          } catch (err) {
            const msg = errorMessage(err);
            statuses[idx] = 'failed';
            stepErrors[idx] = msg;
            throw err;
          }
        }
      }
      if (!unmounted) {
        ran = true;
        toast.success(
          steps.length === 1
            ? `${ACTION_LABELS[steps[0].action] ?? 'Action'} done`
            : `Applied ${selectedCount} plan ${selectedCount === 1 ? 'step' : 'steps'}`
        );
      }
      await onran?.({ applied: true, results: resolvedByIndex }, { action: steps[0]?.action ?? intent.action });
      if (focusTarget) onfocus?.(focusTarget);
    } catch (e) {
      toast.error(errorMessage(e));
    } finally {
      if (!unmounted) busy = false;
    }
  }

  async function undoPlan() {
    if (undoing || !anyUndoable) return;
    undoing = true;
    try {
      let reverted = 0;
      for (const revId of [...batchRevisionIds].reverse()) {
        const r = await undoBatchRevision(revId);
        reverted += r.reverted ?? 0;
      }
      undone = true;
      toast.success(
        reverted > 0
          ? `Undid ${reverted} ${reverted === 1 ? 'change' : 'changes'}`
          : 'Reverted plan changes'
      );
      await onran?.({ undone: true }, { action: 'undo_edit' });
    } catch (e) {
      toast.error(`Undo failed: ${errorMessage(e)}`);
    } finally {
      undoing = false;
    }
  }

  let autoStarted = false;
  $effect(() => {
    if (autoStarted || busy || ran) return;
    if (!autoRun || !shouldAutoRunPlan(steps, mode, false)) return;
    autoStarted = true;
    onautostart?.();
    untrack(() => void applySelected());
  });
</script>

<Item.Root variant="outline" class="mt-2 w-full items-start">
  <Item.Content class="min-w-0 space-y-2.5">
    <div class="flex flex-wrap items-center justify-between gap-2">
      <div>
        <Item.Title>{steps.length > 1 ? `Plan (${steps.length} steps)` : ACTION_LABELS[steps[0]?.action] ?? 'Action'}</Item.Title>
        <Item.Description>
          {#if steps.length > 1}
            Review and apply the steps below in order.
          {:else}
            {steps[0]?.summary || 'Review and confirm this action.'}
          {/if}
        </Item.Description>
      </div>
      {#if anyUndoable}
        <Button
          size="sm"
          variant="outline"
          class="h-7 rounded-full px-3 text-xs"
          disabled={undoing || busy}
          onclick={() => void undoPlan()}
        >
          <RotateCcw class="size-3.5 mr-1" />
          {undoing ? 'Undoing…' : 'Undo'}
        </Button>
      {:else if undone}
        <Badge variant="secondary" class="text-[11px]">Undone</Badge>
      {/if}
    </div>

    <ul class="space-y-1.5">
      {#each steps as step, i (i)}
        {@const badge = costBadge(step.action)}
        {@const status = statuses[i] ?? 'pending'}
        {@const subtitle = stepSubtitle(step)}
        {@const navHref = navHrefFor(step)}
        <li class="rounded-md border border-border/80 bg-muted/20 px-2.5 py-2 text-xs">
          <div class="flex items-start gap-2">
            {#if !navHref}
              <input
                type="checkbox"
                class="mt-0.5 size-3.5 shrink-0 accent-primary"
                disabled={busy || ran}
                bind:checked={checked[i]}
                aria-label={`Include step ${i + 1}: ${ACTION_LABELS[step.action] ?? step.action}`}
              />
            {/if}
            <div class="min-w-0 flex-1 space-y-0.5">
              <div class="flex flex-wrap items-center gap-1.5">
                <span class="font-medium text-foreground">
                  {steps.length > 1 ? `${i + 1}. ` : ''}{ACTION_LABELS[step.action] ?? step.action.replaceAll('_', ' ')}
                </span>
                <Badge variant={badge.variant} class="h-4 px-1.5 text-[10px]">{badge.label}</Badge>
                {#if status === 'running'}
                  <LoaderCircle class="size-3.5 animate-spin text-primary" />
                {:else if status === 'done'}
                  <Check class="size-3.5 text-emerald-500" />
                {:else if status === 'failed'}
                  <X class="size-3.5 text-destructive" />
                {/if}
              </div>
              {#if subtitle}
                <p class="text-[11px] text-muted-foreground break-words">{subtitle}</p>
              {/if}
              {#if stepErrors[i]}
                <p role="alert" class="text-[11px] text-destructive">{stepErrors[i]}</p>
              {/if}
              {#if navHref}
                <div class="pt-1">
                  <Button size="sm" variant="outline" class="h-7 rounded-full px-3 text-xs" href={navHref}>
                    {ACTION_LABELS[step.action] ?? 'Open'}
                  </Button>
                </div>
              {/if}
            </div>
          </div>
        </li>
      {/each}
    </ul>

    {#if !steps.every(s => !!navHrefFor(s)) && !ran}
      <div class="flex flex-wrap items-center gap-2 pt-0.5">
        <Button
          size="sm"
          variant={hasDestructiveSelected ? 'destructive' : 'default'}
          class="rounded-full px-4"
          disabled={busy || selectedCount === 0}
          onclick={() => void applySelected()}
        >
          {#if busy}
            <LoaderCircle class="size-3.5 mr-1 animate-spin" />
          {:else if hasDestructiveSelected}
            <Trash2 class="size-3.5 mr-1" />
          {:else}
            <Play class="size-3.5 mr-1" />
          {/if}
          {#if busy}
            Applying…
          {:else if steps.length === 1}
            {hasDestructiveSelected ? 'Confirm delete' : ACTION_LABELS[steps[0].action] ?? 'Run'}
          {:else}
            Apply {selectedCount} {selectedCount === 1 ? 'step' : 'steps'}
          {/if}
        </Button>
      </div>
    {/if}
  </Item.Content>
</Item.Root>
