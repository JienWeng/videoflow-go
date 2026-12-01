<script lang="ts">
  import { errorMessage } from '$lib/errors';
  import { onMount } from 'svelte';
  import { get, post } from '$lib/api';
  import type { PendingGenerationRequest } from '$lib/api-types';
  import { Button } from '$lib/components/ui/button';
  import * as Dialog from '$lib/components/ui/dialog';
  import { toast } from 'svelte-sonner';

  let pending: PendingGenerationRequest[] = $state([]);
  let loading = $state(false);
  let loadError = $state('');
  let reviewKey = $state<string | null>(null);
  let reviewedChecked = $state(false);
  let reason = $state('');
  let submitting = $state(false);
  let submitError = $state('');

  const reviewRequest = $derived(pending.find(r => r.key === reviewKey) ?? null);
  const reasonTrimmed = $derived(reason.trim());
  const canConfirm = $derived(reviewedChecked && reasonTrimmed.length >= 10 && !submitting);

  async function refresh() {
    loading = true;
    loadError = '';
    try {
      pending = (await get<PendingGenerationRequest[] | null>('/generation-requests')) ?? [];
    } catch (e) {
      loadError = errorMessage(e);
    } finally {
      loading = false;
    }
  }

  onMount(() => {
    void refresh();
  });

  function openReview(key: string) {
    reviewKey = key;
    reviewedChecked = false;
    reason = '';
    submitError = '';
  }

  function changeDialogOpen(value: boolean) {
    if (submitting) return;
    if (!value) reviewKey = null;
  }

  async function submitUnlock() {
    if (!reviewKey || !canConfirm) return;
    submitting = true;
    submitError = '';
    try {
      await post(`/generation-requests/${encodeURIComponent(reviewKey)}/acknowledge`, {
        reason: reasonTrimmed,
        reviewed_provider_and_saved_work: true
      });
      reviewKey = null;
      await refresh();
      toast.success('Request reviewed and unlocked. No generation was started.');
    } catch (e) {
      submitError = errorMessage(e);
    } finally {
      submitting = false;
    }
  }
</script>

{#if loadError}
  <section class="mx-auto my-6 max-w-4xl rounded-lg border border-destructive/50 p-4 text-sm" role="alert">
    <div class="flex flex-wrap items-center justify-between gap-2">
      <span>Could not check interrupted generation requests: {loadError}</span>
      <Button variant="outline" size="sm" disabled={loading} onclick={refresh}>
        {loading ? 'Checking…' : 'Retry'}
      </Button>
    </div>
  </section>
{:else if pending.length}
  <section class="mx-auto my-6 max-w-4xl rounded-lg border border-amber-500/70 bg-amber-500/5 p-4 text-sm">
    <h2 class="font-semibold">Interrupted generation responses</h2>
    <p class="mt-2 text-muted-foreground">
      These requests have no confirmed response. Review Activity, saved work and your provider account before unlocking them. For an uncertain video submission, resume its existing provider job from
      <a href="/render" class="underline underline-offset-4 text-foreground">My videos</a>.
    </p>
    <div class="mt-3 space-y-2">
      {#each pending as request (request.key)}
        <div class="flex flex-wrap items-center justify-between gap-3 rounded-md border border-border/70 bg-background/60 px-3 py-2">
          <div class="min-w-0">
            <p class="font-medium truncate">{request.label || request.path || 'Generation request'}</p>
            <p class="text-xs text-muted-foreground">
              {request.project_name ? `${request.project_name} · ` : ''}{request.created_at}
            </p>
          </div>
          <Button variant="outline" size="sm" onclick={() => openReview(request.key)}>
            Review and unlock
          </Button>
        </div>
      {/each}
    </div>
  </section>
{/if}

<Dialog.Root open={!!reviewRequest} onOpenChange={changeDialogOpen}>
  <Dialog.Content class="sm:max-w-lg">
    <Dialog.Header>
      <Dialog.Title>Unlock interrupted request</Dialog.Title>
      <Dialog.Description>
        {#if reviewRequest}
          {reviewRequest.label || reviewRequest.path || 'Generation request'}{reviewRequest.project_name ? ` (${reviewRequest.project_name})` : ''}
        {/if}
      </Dialog.Description>
    </Dialog.Header>
    <div class="space-y-4 text-sm">
      <p class="rounded-md border border-amber-500/40 bg-amber-500/10 p-3 text-xs text-muted-foreground">
        Unlocking does not cancel or refund a provider job. Starting again may incur another charge. Check
        <a href="/render" class="underline underline-offset-4 text-foreground">My videos</a> and your provider dashboard first.
      </p>
      <label class="flex items-start gap-2.5 cursor-pointer">
        <input type="checkbox" class="mt-0.5" bind:checked={reviewedChecked} disabled={submitting} />
        <span>I checked Activity, saved work, and my provider account.</span>
      </label>
      <div class="space-y-1.5">
        <label for="unlock-reason" class="block font-medium">
          What did you check and why is it safe to unlock?
        </label>
        <textarea
          id="unlock-reason"
          rows="3"
          bind:value={reason}
          disabled={submitting}
          placeholder="Example: Checked My videos and fal.ai history — no job was created for this scene."
          class="w-full rounded-md border border-input bg-background px-3 py-2 text-sm"
        ></textarea>
        <p class="text-xs {reasonTrimmed.length >= 10 ? 'text-muted-foreground' : 'text-amber-400'}">
          {reasonTrimmed.length}/10+ characters required{!reviewedChecked ? ' · confirmation checkbox required' : ''}.
        </p>
      </div>
      {#if submitError}
        <p role="alert" class="text-xs text-destructive">{submitError}</p>
      {/if}
    </div>
    <Dialog.Footer>
      <Button variant="outline" disabled={submitting} onclick={() => changeDialogOpen(false)}>Cancel</Button>
      <Button disabled={!canConfirm} onclick={submitUnlock}>
        {submitting ? 'Unlocking…' : 'Confirm unlock'}
      </Button>
    </Dialog.Footer>
  </Dialog.Content>
</Dialog.Root>
