<script lang="ts">
  import { errorMessage } from '$lib/errors';
  import { applyEditProposal } from '$lib/composition/proposals';
  import type { CompositionManifest } from '$lib/composition/types';
  import { Button } from '$lib/components/ui/button';

  export interface EditProposalState {
    base: string;
    manifest: CompositionManifest;
    changes: string[];
    warnings?: string[];
    applied?: boolean;
    error?: string;
  }

  let {
    proposal = $bindable<EditProposalState>(),
    editing,
    onretry
  }: {
    proposal: EditProposalState;
    editing?: { draft: CompositionManifest; selected: string; apply: (draft: CompositionManifest) => void };
    onretry?: () => void;
  } = $props();
</script>

<section class="mt-3 space-y-3 rounded-md border border-border p-3" aria-label="Proposed edit changes">
  <h3 class="text-sm font-medium">Proposed changes</h3>
  <ul class="list-inside list-disc text-xs">
    {#each proposal.changes as change}
      <li>{change}</li>
    {/each}
  </ul>
  {#if !proposal.changes.length}
    <p class="text-xs text-muted-foreground">No changes differ from your current edit yet — ask for a fresh proposal if you expected changes.</p>
  {/if}
  {#if proposal.warnings?.length}
    <ul class="space-y-1 rounded-md border border-amber-500/40 bg-amber-500/10 px-2.5 py-1.5 text-xs text-amber-700 dark:text-amber-300">
      {#each proposal.warnings as warning (warning)}
        <li>{warning}</li>
      {/each}
    </ul>
  {/if}
  {#if editing}
    <div class="flex flex-wrap items-center gap-2">
      <Button
        size="sm"
        disabled={!!proposal.applied || !proposal.changes.length}
        onclick={() => {
          try {
            editing.apply(applyEditProposal(editing.draft, proposal));
            proposal.applied = true;
            proposal.error = undefined;
          } catch (e) {
            proposal.error = errorMessage(e);
          }
        }}
      >
        {proposal.applied ? 'Applied · Undo in editor' : 'Apply edit changes'}
      </Button>
      {#if (proposal.error || !proposal.changes.length) && onretry}
        <Button size="sm" variant="outline" onclick={onretry}>Request updated proposal</Button>
      {/if}
    </div>
  {:else}
    <a class="text-xs underline" href="/?view=edit">Open editing workspace</a>
  {/if}
  {#if proposal.error}
    <p role="alert" class="text-xs text-destructive">{proposal.error}</p>
  {/if}
</section>
