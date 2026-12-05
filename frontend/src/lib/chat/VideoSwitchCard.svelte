<script lang="ts">
  import { errorMessage } from '$lib/errors';
  // Switch the service that makes the videos with one click. Free, but it changes the
  // price per second, so it always waits for the owner, even in Full auto.
  import { put } from '$lib/api';
  import { usd as formatUsd } from '$lib/format';
  import ArrowLeftRight from '@lucide/svelte/icons/arrow-left-right';
  import LoaderCircle from '@lucide/svelte/icons/loader-circle';
  import { Button } from '$lib/components/ui/button';
  import type { VideoServicesState } from '$lib/api-types';
  import type { VideoSwitchChoice as Choice } from './types';
  let { choice, onswitched }: { choice: Choice; onswitched: (text: string) => void } = $props();
  let busy = $state(false), error = $state('');
  const usd = (v: number) => formatUsd(v, { digits: 3, trimTrailingZero: true });
  async function use() {
    busy = true; error = '';
    try {
      const r = await put<Partial<VideoServicesState>>('/video-services/routing', { mode: choice.mode, model: choice.model, provider: choice.provider });
      const row = (r.services ?? []).find(s => s.in_use);
      const price = row ? ` at ${usd(row.per_second)} per second` : '';
      onswitched(`${r.current?.label ?? choice.label}${r.current?.model ? ` (${r.current.model})` : ''} makes your videos now${price}. Say “make the videos” when you are ready.`);
    } catch (e) { error = errorMessage(e).replace(/^\d{3}: /, ''); } finally { busy = false; }
  }
</script>

<div class="mt-2 grid gap-2 rounded-md border border-border p-3 text-sm">
  <div class="flex flex-wrap items-center gap-2">
    <Button size="sm" class="h-auto min-h-7 max-w-full whitespace-normal rounded-full px-4 text-left" disabled={busy} onclick={use}>
      {#if busy}<LoaderCircle class="size-4 animate-spin motion-reduce:animate-none" />{:else}<ArrowLeftRight class="size-4" />{/if}
      {choice.mode === 'cheapest' ? 'Always use the cheapest service' : `Use ${choice.label} for videos`} · {usd(choice.per_second)} per second
    </Button>
    <span
      class="text-xs text-muted-foreground">Model: {choice.model}. Free to switch. Nothing is made yet.{choice.mode === 'cheapest' ? ` Right now that is ${choice.label}.` : ''}</span>
  </div>
  {#if error}<p role="alert" class="text-xs text-destructive">{error}</p>{/if}
</div>
