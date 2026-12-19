<script lang="ts">
  import { errorMessage } from '../errors';
  import { onMount } from 'svelte';
  import ConversationHistory from './ConversationHistory.svelte';
  import SessionReferences from './SessionReferences.svelte';
  import { get, post, put } from '$lib/api';
  import * as DropdownMenu from '$lib/components/ui/dropdown-menu';
  import ChevronDown from '@lucide/svelte/icons/chevron-down';
  import Plus from '@lucide/svelte/icons/plus';
  import SlidersHorizontal from '@lucide/svelte/icons/sliders-horizontal';
  import Users from '@lucide/svelte/icons/users';
  import { Button } from '$lib/components/ui/button';
  import type { DirectorSession, DirectorStatus } from '$lib/api-types';
  import { DIRECTOR_ENGINE_NAMES, directorEngineName } from '$lib/director/session-state';

  let { minimal = false }: { minimal?: boolean } = $props();
  let sessions: DirectorSession[] = $state([]),
    engines: DirectorStatus['engines'] = $state([]),
    selected = $state(''),
    engine = $state('codex'),
    title = $state(''),
    menuOpen = $state(false),
    referencesOpen = $state(false),
    busy = $state(false),
    error = $state(''),
    loaded = $state(false);
  let catalog = $state<Record<string, { models: string[]; efforts: string[] }>>({});
  const current = $derived(sessions.find(s => s.id === selected));
  const EFFORT: Record<string, string> = {
    low: 'Quick',
    medium: 'Balanced',
    high: 'Careful',
    xhigh: 'Very careful',
    max: 'Maximum'
  };

  async function setModel(model: string, effort: string) {
    if (!current) return;
    await run(async () => {
      await put(`/director/sessions/${current.id}/model`, { model, effort });
      await refresh();
    });
  }

  async function refresh() {
    get<Record<string, { models: string[]; efforts: string[] }>>('/director/models')
      .then(c => (catalog = c))
      .catch(() => {});
    const [list, status] = await Promise.all([
      get<DirectorSession[]>('/director/sessions'),
      get<DirectorStatus>('/director/status')
    ]);
    sessions = list;
    engines = status.engines ?? [];
    if (!engines.some(e => e.engine === engine && e.signed_in)) engine = engines.find(e => e.signed_in)?.engine ?? engine;
    selected = list.find(s => s.selected)?.id ?? '';
  }

  async function run(fn: () => Promise<void>) {
    busy = true;
    error = '';
    try {
      await fn();
      window.dispatchEvent(new Event('videoflow-session-changed'));
    } catch (e) {
      error = errorMessage(e);
    } finally {
      busy = false;
    }
  }

  const start = () =>
    run(async () => {
      await post('/director/sessions', { engine, title: title.trim() || 'Story planning' });
      title = '';
      menuOpen = false;
      await refresh();
    });

  onMount(() => {
    refresh()
      .catch(e => (error = errorMessage(e)))
      .finally(() => (loaded = true));
    const syncSessions = () => {
      refresh().catch(() => {});
    };
    window.addEventListener('videoflow-session-changed', syncSessions);
    return () => window.removeEventListener('videoflow-session-changed', syncSessions);
  });

  const available = $derived(engines.some(e => e.engine === engine && e.installed));
  const connected = $derived(engines.some(e => e.engine === engine && e.signed_in));
</script>

<div class="space-y-2" data-testid="session-selector">
  <div class="flex items-center gap-1.5">
    <DropdownMenu.Root bind:open={menuOpen}>
      <DropdownMenu.Trigger
        class="group flex min-h-9 min-w-0 flex-1 items-center justify-between gap-2 rounded-lg {minimal ? 'border border-transparent bg-transparent px-2.5 font-medium hover:bg-muted/60' : 'border border-input/80 bg-background px-3 hover:bg-muted/40'} text-left text-sm transition-colors focus-visible:outline-2 focus-visible:outline-ring disabled:opacity-50"
        aria-label="AI session"
        title="Switch conversation"
        disabled={busy || !loaded}>
        <span class="flex min-w-0 items-center gap-2">
          {#if current}
            <span
              class="size-2 shrink-0 rounded-full {current.status === 'running' ? 'bg-amber-400 animate-pulse' : 'bg-emerald-500'}"
              aria-hidden="true"></span>
          {/if}
          <span class="truncate">
            {!loaded
              ? 'Loading sessions…'
              : current
                ? minimal
                  ? current.title || 'Untitled'
                  : `${current.title || 'Untitled'} · ${directorEngineName(current.engine)}`
                : 'Choose conversation'}
          </span>
        </span>
        <ChevronDown class="size-3.5 shrink-0 text-muted-foreground transition-transform duration-150 group-data-[state=open]:rotate-180" />
      </DropdownMenu.Trigger>

      <DropdownMenu.Content align="start" sideOffset={6} class="w-[340px] max-w-[92vw] rounded-xl border border-border/80 p-1.5 shadow-xl">
        <div class="px-2 pt-1 pb-1.5">
          <p class="text-[11px] font-medium uppercase tracking-wider text-muted-foreground/80">Conversations</p>
        </div>

        <div class="max-h-44 overflow-y-auto">
          <DropdownMenu.RadioGroup
            value={selected}
            onValueChange={id => {
              if (id !== selected)
                void run(async () => {
                  await post(`/director/sessions/${id}/select`, {});
                  await refresh();
                });
            }}>
            {#each sessions as session}
              <DropdownMenu.RadioItem value={session.id} closeOnSelect class="rounded-lg py-2 pr-2.5">
                <span class="min-w-0 flex-1">
                  <span class="block truncate text-sm font-medium leading-tight">{session.title || 'Untitled'}</span>
                  <span class="mt-0.5 flex items-center gap-1.5 text-xs text-muted-foreground">
                    <span
                      class="size-1.5 rounded-full {session.status === 'running' ? 'bg-amber-400' : 'bg-emerald-500/80'}"
                      aria-hidden="true"></span>
                    <span>{directorEngineName(session.engine)} · {({ ready: 'Ready', running: 'Working…' } as Record<string, string>)[session.status] ?? session.status}</span>
                  </span>
                </span>
              </DropdownMenu.RadioItem>
            {/each}
          </DropdownMenu.RadioGroup>
          {#if !sessions.length}
            <p class="px-2.5 py-2 text-xs text-muted-foreground">No saved conversations yet.</p>
          {/if}
        </div>

        {#if current}
          {@const options = catalog[current.engine]}
          <DropdownMenu.Separator class="my-1.5" />
          <!-- svelte-ignore a11y_no_static_element_interactions -->
          <div class="grid gap-2 px-2 py-1.5" onkeydown={e => e.stopPropagation()}>
            <p class="text-[11px] font-medium uppercase tracking-wider text-muted-foreground/80">
              {directorEngineName(current.engine)} settings
            </p>
            <div class="grid grid-cols-2 gap-2">
              <label class="grid gap-1 text-xs text-muted-foreground">
                <span>Model</span>
                <select
                  class="h-8 w-full min-w-0 rounded-lg border border-border/70 bg-muted/40 px-2 text-xs text-foreground transition-colors hover:bg-muted/60 focus:border-ring focus:bg-background focus:outline-none"
                  value={current.model ?? ''}
                  disabled={busy}
                  onchange={e => setModel(e.currentTarget.value, current.effort ?? '')}>
                  <option value="">Default</option>
                  {#each options?.models ?? [] as m}<option value={m}>{m}</option>{/each}
                  {#if current.model && !(options?.models ?? []).includes(current.model)}<option value={current.model}>{current.model}</option>{/if}
                </select>
              </label>
              <label class="grid gap-1 text-xs text-muted-foreground">
                <span>Thinking effort</span>
                <select
                  class="h-8 w-full min-w-0 rounded-lg border border-border/70 bg-muted/40 px-2 text-xs text-foreground transition-colors hover:bg-muted/60 focus:border-ring focus:bg-background focus:outline-none"
                  value={current.effort ?? ''}
                  disabled={busy}
                  onchange={e => setModel(current.model ?? '', e.currentTarget.value)}>
                  <option value="">Default</option>
                  {#each options?.efforts ?? [] as level}<option value={level}>{EFFORT[level] ?? level}</option>{/each}
                </select>
              </label>
            </div>
          </div>
        {/if}

        <DropdownMenu.Separator class="my-1.5" />
        <!-- svelte-ignore a11y_no_static_element_interactions -->
        <div class="grid gap-2 px-2 py-1.5" onkeydown={e => e.stopPropagation()}>
          <p class="text-[11px] font-medium uppercase tracking-wider text-muted-foreground/80">New conversation</p>
          <select
            aria-label="New conversation AI"
            bind:value={engine}
            class="h-8 w-full rounded-lg border border-border/70 bg-muted/40 px-2.5 text-xs text-foreground transition-colors hover:bg-muted/60 focus:border-ring focus:bg-background focus:outline-none"
            disabled={busy}>
            {#each Object.entries(DIRECTOR_ENGINE_NAMES) as [id, name]}
              <option value={id}>{name}{engines.some(e => e.engine === id && e.signed_in) ? ' · connected' : ''}</option>
            {/each}
          </select>
          <div class="flex items-center gap-1.5">
            <input
              aria-label="New conversation name"
              bind:value={title}
              placeholder="Conversation title…"
              maxlength="120"
              onkeydown={e => {
                if (e.key === 'Enter' && !busy && available) {
                  e.preventDefault();
                  void start();
                }
              }}
              class="h-8 min-w-0 flex-1 rounded-lg border border-border/70 bg-muted/40 px-2.5 text-xs text-foreground placeholder:text-muted-foreground/70 transition-colors focus:border-ring focus:bg-background focus:outline-none"
              disabled={busy} />
            <Button size="sm" class="h-8 shrink-0 gap-1 rounded-lg px-3 text-xs" disabled={busy || !available} onclick={start}>
              <Plus class="size-3.5" />
              {busy ? 'Starting…' : 'Start'}
            </Button>
          </div>
          {#if !connected && !error}
            <p class="text-xs text-muted-foreground">
              {available ? 'Not connected yet.' : 'Not available on this server.'}
              <a class="underline underline-offset-4 hover:text-foreground" href="/settings#ai">Connect your AI</a>
            </p>
          {/if}
        </div>

        <DropdownMenu.Separator class="my-1.5" />
        {#if current}
          <DropdownMenu.Item onclick={() => (referencesOpen = true)} class="gap-2 rounded-lg text-xs">
            <Users class="size-3.5 text-muted-foreground" />
            Characters &amp; references
          </DropdownMenu.Item>
        {/if}
        <DropdownMenu.Item class="gap-2 rounded-lg text-xs">
          {#snippet child({ props })}
            <a {...props} href="/settings#ai" class="flex items-center gap-2">
              <SlidersHorizontal class="size-3.5 text-muted-foreground" />
              AI setup
            </a>
          {/snippet}
        </DropdownMenu.Item>
      </DropdownMenu.Content>
    </DropdownMenu.Root>

    <ConversationHistory
      disabled={busy || !loaded}
      oncontinue={async id => {
        await post(`/director/sessions/${encodeURIComponent(id)}/select`, {});
        await refresh();
        window.dispatchEvent(new Event('videoflow-session-changed'));
      }} />
  </div>

  {#if loaded && !selected && !error}
    <div class="flex flex-wrap items-center gap-2">
      <select
        aria-label="New session engine"
        bind:value={engine}
        class="h-9 rounded-lg border border-input bg-background px-2.5 text-sm"
        disabled={busy}>
        {#each Object.entries(DIRECTOR_ENGINE_NAMES) as [id, name]}<option value={id}>{name}</option>{/each}
      </select>
      <Button size="sm" disabled={busy || !available} onclick={start}>{busy ? 'Creating…' : 'Start session'}</Button>
    </div>
    <p class="text-xs text-muted-foreground">
      {connected ? 'Connected and ready.' : available ? 'Not connected yet.' : 'Not available on this server.'}
      {#if !connected}<a class="underline underline-offset-4" href="/settings#ai">Connect your AI</a>{/if}
    </p>
  {/if}
  {#if current}<SessionReferences bind:open={referencesOpen} session={current} />{/if}
  {#if error}<p role="alert" class="text-xs text-destructive">{error} <button class="underline" onclick={() => run(refresh)}>Retry</button></p>{/if}
</div>
