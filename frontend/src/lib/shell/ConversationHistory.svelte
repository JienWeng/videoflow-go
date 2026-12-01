<script lang="ts">
  import { errorMessage } from '../errors';
  import { del, get, patch } from '$lib/api';
  import { conversationTurns } from '$lib/chat/history';
  import { Button } from '$lib/components/ui/button';
  import * as Dialog from '$lib/components/ui/dialog';
  import { toast } from 'svelte-sonner';
  import History from '@lucide/svelte/icons/history';
  import Pencil from '@lucide/svelte/icons/pencil';
  import Trash2 from '@lucide/svelte/icons/trash-2';
  import Check from '@lucide/svelte/icons/check';
  import X from '@lucide/svelte/icons/x';
  import type { DirectorSession, DirectorTurn } from '$lib/api-types';
  let { disabled = false, oncontinue }: { disabled?: boolean; oncontinue: (id: string) => Promise<void> } = $props();
  let open = $state(false),
    loading = $state(false),
    loadError = $state(''),
    actionError = $state(''),
    sessions: DirectorSession[] = $state([]),
    chosen = $state(''),
    turns: DirectorTurn[] = $state([]),
    switching = $state(false),
    renaming = $state(false),
    renameDraft = $state(''),
    confirmingDelete = $state(false),
    mutating = $state(false);
  const currentSession = $derived(sessions.find(s => s.id === chosen) ?? null);
  let generation = 0;
  async function loadTurns(id: string) {
    const current = ++generation;
    chosen = id;
    renaming = false;
    confirmingDelete = false;
    turns = [];
    loadError = '';
    actionError = '';
    loading = true;
    try {
      const result = await get<DirectorTurn[]>(`/director/sessions/${encodeURIComponent(id)}/turns`);
      if (current === generation) turns = conversationTurns(result);
    } catch (e) {
      if (current === generation) loadError = errorMessage(e);
    } finally {
      if (current === generation) loading = false;
    }
  }
  async function show() {
    open = true;
    loadError = '';
    actionError = '';
    renaming = false;
    confirmingDelete = false;
    turns = [];
    sessions = [];
    loading = true;
    const current = ++generation;
    try {
      const list = await get<DirectorSession[]>('/director/sessions');
      if (current !== generation) return;
      sessions = list;
      const id = list.find(s => s.selected)?.id ?? list[0]?.id;
      chosen = id ?? '';
      if (id) await loadTurns(id);
    } catch (e) {
      if (current === generation) loadError = errorMessage(e);
    } finally {
      if (current === generation) loading = false;
    }
  }
  function changeOpen(value: boolean) {
    if (switching || mutating) return;
    open = value;
    if (!value) {
      generation++;
      loading = false;
      renaming = false;
      confirmingDelete = false;
      actionError = '';
    }
  }
  async function saveRename() {
    const title = renameDraft.trim();
    if (!chosen || !title || mutating) return;
    mutating = true;
    actionError = '';
    try {
      const updated = await patch<DirectorSession>(`/director/sessions/${encodeURIComponent(chosen)}`, { title });
      sessions = sessions.map(s => (s.id === updated.id ? updated : s));
      renaming = false;
      toast.success('Conversation renamed.');
      window.dispatchEvent(new Event('videoflow-session-changed'));
    } catch (e) {
      actionError = errorMessage(e);
    } finally {
      mutating = false;
    }
  }
  async function deleteChosen() {
    if (!chosen || mutating) return;
    const targetId = chosen;
    mutating = true;
    actionError = '';
    try {
      await del(`/director/sessions/${encodeURIComponent(targetId)}`);
      const remaining = sessions.filter(s => s.id !== targetId);
      sessions = remaining;
      confirmingDelete = false;
      toast.success('Conversation deleted.');
      window.dispatchEvent(new Event('videoflow-session-changed'));
      const next = remaining.find(s => s.selected)?.id ?? remaining[0]?.id ?? '';
      chosen = next;
      turns = [];
      if (next) await loadTurns(next);
    } catch (e) {
      actionError = errorMessage(e);
    } finally {
      mutating = false;
    }
  }
  async function resume() {
    switching = true;
    actionError = '';
    try {
      await oncontinue(chosen);
      open = false;
      generation++;
    } catch (e) {
      actionError = errorMessage(e);
    } finally {
      switching = false;
    }
  }
</script>
<Button
  variant="ghost"
  size="icon"
  class="size-9 shrink-0"
  aria-label="Conversation history"
  title="Conversation history"
  {disabled}
  onclick={show}><History class="size-4" /></Button>
<Dialog.Root {open} onOpenChange={changeOpen}>
  <Dialog.Content class="flex max-h-[85dvh] flex-col overflow-hidden sm:max-w-2xl">
    <Dialog.Header><Dialog.Title>Conversation history</Dialog.Title><Dialog.Description>Browse, rename or delete saved conversations in this project.</Dialog.Description></Dialog.Header>
    {#if sessions.length}
      <div class="space-y-2 text-sm">
        <div class="flex items-center gap-2">
          <select
            aria-label="Saved conversation"
            class="min-h-9 min-w-0 flex-1 rounded-md border border-input bg-background p-2"
            value={chosen}
            disabled={switching || mutating}
            onchange={e=>loadTurns(e.currentTarget.value)}>{#each sessions as session}<option
              value={session.id}>{session.title||'Untitled'} · {session.engine}{session.selected?' · Current':''}</option>{/each}</select>
          <Button
            type="button"
            variant="ghost"
            size="icon"
            class="size-9 shrink-0"
            aria-label="Rename conversation"
            title="Rename conversation"
            disabled={!currentSession || switching || mutating}
            onclick={() => {
              renameDraft = currentSession?.title || '';
              renaming = !renaming;
              confirmingDelete = false;
            }}
          >
            <Pencil class="size-4" />
          </Button>
          <Button
            type="button"
            variant="ghost"
            size="icon"
            class="size-9 shrink-0 text-destructive hover:text-destructive"
            aria-label="Delete conversation"
            title={currentSession?.status === 'running' ? 'Wait for the running response before deleting' : 'Delete conversation'}
            disabled={!currentSession || currentSession.status === 'running' || switching || mutating}
            onclick={() => {
              confirmingDelete = !confirmingDelete;
              renaming = false;
            }}
          >
            <Trash2 class="size-4" />
          </Button>
        </div>
        {#if renaming && currentSession}
          <form class="flex items-center gap-2" onsubmit={e => { e.preventDefault(); void saveRename(); }}>
            <input
              aria-label="Conversation title"
              maxlength="120"
              bind:value={renameDraft}
              class="min-h-9 min-w-0 flex-1 rounded-md border border-input bg-background px-2.5 text-sm"
              disabled={mutating}
            />
            <Button type="submit" size="sm" disabled={mutating || !renameDraft.trim()}>
              <Check class="mr-1 size-3.5" />{mutating ? 'Saving…' : 'Save'}
            </Button>
            <Button type="button" variant="ghost" size="icon" class="size-9" aria-label="Cancel rename" disabled={mutating} onclick={() => (renaming = false)}>
              <X class="size-4" />
            </Button>
          </form>
        {/if}
        {#if confirmingDelete && currentSession}
          <div class="flex flex-wrap items-center justify-between gap-2 rounded-md border border-destructive/40 bg-destructive/5 px-3 py-2 text-xs">
            <span>Delete “{currentSession.title || 'Untitled'}” and its saved messages permanently?</span>
            <div class="flex items-center gap-1.5">
              <Button type="button" variant="outline" size="sm" disabled={mutating} onclick={() => (confirmingDelete = false)}>Cancel</Button>
              <Button type="button" variant="destructive" size="sm" disabled={mutating} onclick={deleteChosen}>
                {mutating ? 'Deleting…' : 'Confirm delete'}
              </Button>
            </div>
          </div>
        {/if}
        {#if currentSession?.status === 'running'}
          <p class="text-xs text-muted-foreground">Active turn running — wait for the reply to finish before deleting this conversation.</p>
        {/if}
        {#if actionError}
          <p role="alert" class="text-xs text-destructive">{actionError}</p>
        {/if}
      </div>
    {/if}
    <div class="min-h-0 flex-1 overflow-y-auto space-y-4 py-2" aria-label="Saved messages" aria-busy={loading}>
      {#if loading}<p role="status" class="text-sm text-muted-foreground">Loading conversation…</p>
      {:else if loadError}<div role="alert" class="space-y-2"><p class="text-sm">Could not load conversation. {loadError}</p><Button
        variant="outline"
        size="sm"
        onclick={()=>chosen?loadTurns(chosen):show()}>Retry history</Button></div>
      {:else if !sessions.length}<p class="text-sm text-muted-foreground">No saved AI conversations in this project yet.</p>
      {:else if !turns.length}<p class="text-sm text-muted-foreground">No saved chat messages in this conversation yet.</p>
      {:else}{#each turns as turn}<article
        class="space-y-3 border-b border-border pb-4 text-sm">{#if turn.request_json?.user_message}<div><p
        class="mb-1 font-semibold">You</p><p
        class="whitespace-pre-wrap break-words">{turn.request_json.user_message}</p></div>{/if}{#if turn.result_json?.reply||turn.error}<div><p
        class="mb-1 font-semibold">Story assistant</p><p
        class="whitespace-pre-wrap break-words">{turn.result_json?.reply||turn.error}</p></div>{:else}<p
        class="text-muted-foreground">{turn.status==='running'?'Response in progress…':'No saved response.'}</p>{/if}</article>{/each}{/if}
    </div>
    {#if sessions.length}<Button disabled={loading||switching||!!loadError||!chosen} onclick={resume}>{switching?'Opening…':'Open in chat'}</Button>{/if}
  </Dialog.Content>
</Dialog.Root>
