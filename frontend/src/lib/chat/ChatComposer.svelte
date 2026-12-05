<script lang="ts">
  import type { Snippet } from 'svelte';
  import { mediaUrl, thumbUrl } from '$lib/api';
  import type { StageMap } from '$lib/api-types';
  import * as Attachment from '$lib/components/ui/attachment';
  import { Button } from '$lib/components/ui/button';
  import * as DropdownMenu from '$lib/components/ui/dropdown-menu';
  import * as InputGroup from '$lib/components/ui/input-group';
  import AtSign from '@lucide/svelte/icons/at-sign';
  import ArrowUp from '@lucide/svelte/icons/arrow-up';
  import ArrowUpRight from '@lucide/svelte/icons/arrow-up-right';
  import Check from '@lucide/svelte/icons/check';
  import ChevronDown from '@lucide/svelte/icons/chevron-down';
  import Eraser from '@lucide/svelte/icons/eraser';
  import FastForward from '@lucide/svelte/icons/fast-forward';
  import Hand from '@lucide/svelte/icons/hand';
  import ListPlus from '@lucide/svelte/icons/list-plus';
  import LoaderCircle from '@lucide/svelte/icons/loader-circle';
  import MessageSquare from '@lucide/svelte/icons/message-square';
  import Music from '@lucide/svelte/icons/music';
  import Paperclip from '@lucide/svelte/icons/paperclip';
  import Rocket from '@lucide/svelte/icons/rocket';
  import SearchCheck from '@lucide/svelte/icons/search-check';
  import Sparkles from '@lucide/svelte/icons/sparkles';
  import Square from '@lucide/svelte/icons/square';
  import X from '@lucide/svelte/icons/x';
  import Zap from '@lucide/svelte/icons/zap';
  import { decisionLabel } from './decision';
  import IconTip from './IconTip.svelte';
  import { reviewFindingsCount, stageNextChip } from './resume';
  import type { ChatMode } from './policy';
  import type { ProjectDecision } from './types';

  export type { ChatMode };
  export interface AttachedItem {
    id: string;
    name: string;
    kind: string;
    file_path: string;
  }
  export interface MentionItem {
    id: string;
    kind: 'character' | 'scene' | 'asset';
    label: string;
  }
  export interface ComposerChip {
    label: string;
    send?: string;
    fill?: string;
    href?: string;
    focusId?: string;
  }

  const MODE_LABEL: Record<ChatMode, string> = { manual: 'Manual', auto: 'Auto · Review', full: 'Full auto' };
  const MODE_HELP: Record<ChatMode, string> = {
    manual: 'Manual: every step waits for your click (planning, images, BG & video).',
    auto: 'Auto · Review images first: AI runs free edits and visual prep with 1-click Undo, then pauses before video credits or deletes.',
    full: 'Full auto · Hands-free: free edits, images, and paid video steps run automatically, pausing only for deletes or new story confirmation.'
  };
  const MODE_CHOICES: { value: ChatMode; label: string; desc: string }[] = [
    { value: 'manual', label: 'Manual', desc: 'Wait for your click on every edit, image, or video step.' },
    { value: 'auto', label: 'Auto · Review images first', desc: 'Free edits & visual prep run automatically with 1-click Undo; pause on video credits or deletes.' },
    { value: 'full', label: 'Full auto · Hands-free', desc: 'Free edits, images & paid video steps run automatically; pause only for deletes or new story confirmation.' }
  ];
  const KIND_NAMES: Record<string, string> = {
    asset: 'Image',
    scene: 'Scene',
    shot: 'Shot',
    character: 'Character',
    output: 'Video',
    render_job: 'Render'
  };

  let {
    input = $bindable(''),
    inputWrapper = $bindable<HTMLDivElement | null>(null),
    dragging = $bindable(false),
    reviewMode = $bindable(false),
    attachments = $bindable<AttachedItem[]>([]),
    referenceURL = $bindable(''),
    referenceOpen = $bindable(false),
    mode,
    checkpoints = true,
    attaching,
    attachError,
    editing,
    selected = null,
    isEmpty,
    busy,
    pendingCount,
    stoppingOps = false,
    historyLoading,
    sessionRequired,
    historyError,
    activeSessionId,
    cancelling,
    cancelError,
    stageSummary,
    stageData = null,
    decisions,
    decisionNames,
    guidedSteps,
    chips,
    specialistSupported,
    hideExtras = false,
    wide = false,
    allowSpeechEdits = $bindable(false),
    queuedMessages = [],
    mentionItems = [],
    chipRow,
    onclear,
    onclearChat,
    onforgetDecision,
    onaskOptions,
    onquickSend,
    onattachFiles,
    onattachExistingAsset,
    oncomposerPaste,
    oncomposerDrop,
    onsetMode,
    oncheckpointsChange,
    onstopRunning,
    onremoveQueued,
    oninterruptSend,
    onsend,
    onstopPlanning
  }: {
    input: string;
    inputWrapper: HTMLDivElement | null;
    dragging: boolean;
    reviewMode: boolean;
    attachments: AttachedItem[];
    referenceURL: string;
    referenceOpen: boolean;
    mode: ChatMode;
    checkpoints?: boolean;
    attaching: number;
    attachError: string;
    editing: boolean;
    selected?: { id: string; kind: string; label: string } | null;
    isEmpty: boolean;
    busy: boolean;
    pendingCount: number;
    stoppingOps?: boolean;
    historyLoading: boolean;
    sessionRequired: boolean;
    historyError: string;
    activeSessionId: string;
    cancelling: boolean;
    cancelError: string;
    stageSummary: string;
    stageData?: StageMap | null;
    decisions: ProjectDecision[];
    decisionNames: { id: string; name?: string }[];
    guidedSteps: ComposerChip[];
    chips: ComposerChip[];
    specialistSupported: boolean;
    hideExtras?: boolean;
    wide?: boolean;
    allowSpeechEdits?: boolean;
    queuedMessages?: Array<{ id: string; text: string }>;
    mentionItems?: MentionItem[];
    chipRow: Snippet<[ComposerChip[]]>;
    onclear?: () => void;
    onclearChat: () => void;
    onforgetDecision: (key: string) => void;
    onaskOptions?: () => void;
    onquickSend?: (text: string) => void;
    onattachFiles: (files: Iterable<File>) => void | Promise<void>;
    onattachExistingAsset?: (item: MentionItem) => void;
    oncomposerPaste: (e: ClipboardEvent) => void;
    oncomposerDrop: (e: DragEvent) => void;
    onsetMode: (mode: ChatMode) => void;
    oncheckpointsChange?: (enabled: boolean) => void;
    onstopRunning?: () => void | Promise<void>;
    onremoveQueued?: (id: string) => void;
    oninterruptSend?: () => void | Promise<void>;
    onsend: () => void | Promise<void>;
    onstopPlanning: () => void | Promise<void>;
  } = $props();

  let filePicker = $state<HTMLInputElement | null>(null);
  let dismissedSummary = $state('');
  const activeSummary = $derived(stageData?.summary || stageSummary);
  const nextStageAction = $derived(stageNextChip(stageData));
  const clipNotesCount = $derived(reviewFindingsCount(stageData));

  let mentionDismissed = $state(false);
  let mentionIndex = $state(0);
  const mentionMatch = $derived.by(() => {
    const m = /(?:^|\s)@([^\s@]{0,40})$/.exec(input);
    return m ? { query: m[1], full: m[0], atOffset: input.lastIndexOf('@') } : null;
  });
  const filteredMentions = $derived.by(() => {
    if (!mentionMatch || mentionDismissed || !mentionItems.length) return [];
    const q = mentionMatch.query.toLowerCase();
    return mentionItems
      .filter(it => !q || it.label.toLowerCase().includes(q) || it.id.toLowerCase().includes(q) || it.kind.includes(q))
      .slice(0, 8);
  });
  const mentionsOpen = $derived(filteredMentions.length > 0);
  $effect(() => {
    void mentionMatch?.query;
    mentionIndex = 0;
    if (!mentionMatch) mentionDismissed = false;
  });
  function pickMention(item: MentionItem) {
    if (!mentionMatch || mentionMatch.atOffset < 0) return;
    const prefix = input.slice(0, mentionMatch.atOffset);
    input = `${prefix}@${item.label} [${item.id}] `;
    mentionDismissed = false;
    if (item.kind === 'asset') onattachExistingAsset?.(item);
    inputWrapper?.querySelector('textarea')?.focus();
  }
</script>

<div class="p-3 pt-2 {wide ? 'mx-auto w-full max-w-3xl' : ''}" bind:this={inputWrapper}>
  {#if selected || !isEmpty}
    <div class="mb-2 flex min-w-0 items-center justify-between gap-2">
      {#if selected}
        <Attachment.Root size="sm" class="min-w-0 max-w-full">
          <Attachment.Content class="min-w-0">
            <Attachment.Title
              class="truncate"
              title={`The assistant will focus on this ${KIND_NAMES[selected.kind]?.toLowerCase() ?? 'item'}. Clear it to talk about the whole project.`}
            >
              <span class="font-normal text-muted-foreground">
                Focused on {KIND_NAMES[selected.kind]?.toLowerCase() ?? 'item'}:
              </span>
              {selected.label}
            </Attachment.Title>
          </Attachment.Content>
          {#if onclear}
            <Attachment.Actions>
              <Attachment.Action aria-label="Clear selection" class="size-9 shrink-0" onclick={onclear}>
                <X class="size-3.5" />
              </Attachment.Action>
            </Attachment.Actions>
          {/if}
        </Attachment.Root>
      {:else}
        <span></span>
      {/if}
      {#if !isEmpty}
        <IconTip
          icon={Eraser}
          iconClass="size-4"
          size="icon"
          class="size-9 shrink-0 text-muted-foreground"
          label="Clear chat"
          tip="Clear visible chat; saved session history is kept"
          disabled={busy || historyLoading || isEmpty}
          onclick={onclearChat}
        />
      {/if}
    </div>
  {/if}
  {#if !hideExtras && !editing && activeSummary && dismissedSummary !== activeSummary}
    <div
      class="mb-2 rounded-lg border border-border/80 bg-muted/30 px-2.5 py-2 text-xs"
      aria-live="polite"
    >
      <div class="flex items-start justify-between gap-2">
        <div class="min-w-0 flex-1 space-y-1.5">
          <p class="leading-snug text-foreground/90">{activeSummary}</p>
          {#if stageData && !stageData.complete}
            <div class="flex flex-wrap items-center gap-1.5">
              {#if nextStageAction?.href}
                <Button
                  size="sm"
                  variant="secondary"
                  href={nextStageAction.href}
                  class="h-7 rounded-full px-2.5 text-xs font-medium"
                >
                  {nextStageAction.label}
                  <ArrowUpRight class="size-3" />
                </Button>
              {:else if nextStageAction?.send && onquickSend}
                <Button
                  type="button"
                  size="sm"
                  variant="secondary"
                  class="h-7 rounded-full px-2.5 text-xs font-medium"
                  disabled={busy}
                  onclick={() => onquickSend(nextStageAction.send!)}
                >
                  {nextStageAction.label}
                </Button>
              {/if}
              {#if clipNotesCount > 0 && onquickSend}
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  class="h-7 rounded-full border-amber-500/40 bg-amber-500/10 px-2.5 text-xs font-normal text-amber-800 hover:bg-amber-500/20 dark:text-amber-300"
                  disabled={busy}
                  onclick={() => onquickSend('Show me the flagged clips and help me decide what to keep, fix, or export.')}
                >
                  {clipNotesCount} clip notes
                </Button>
              {/if}
              {#if onaskOptions}
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  class="h-7 rounded-full px-2.5 text-xs font-normal"
                  disabled={busy}
                  onclick={onaskOptions}
                >
                  <Sparkles class="size-3" />
                  Options
                </Button>
              {/if}
            </div>
          {/if}
        </div>
        <button
          type="button"
          class="grid size-6 shrink-0 place-items-center rounded text-muted-foreground hover:bg-muted"
          aria-label="Hide status summary"
          title="Hide until the next stage changes"
          onclick={() => (dismissedSummary = activeSummary)}
        >
          <X class="size-3" />
        </button>
      </div>
    </div>
  {/if}
  {#if !hideExtras && !editing && decisions.length}
    <details class="mb-2 rounded-md border border-border px-2 py-1 text-xs">
      <summary class="cursor-pointer select-none text-muted-foreground">
        What I know about this project ({decisions.length})
      </summary>
      <ul class="mt-1 max-h-40 space-y-0.5 overflow-y-auto" aria-label="What the assistant knows about this project">
        {#each decisions as d (d.key)}
          <li class="flex items-start gap-1">
            <span class="min-w-0 flex-1 break-words">
              <span class="font-medium">{decisionLabel(d.key, decisionNames)}</span>: {d.value}
            </span>
            <button
              type="button"
              class="grid size-6 shrink-0 place-items-center rounded text-muted-foreground hover:bg-muted"
              aria-label={`Forget ${decisionLabel(d.key, decisionNames)}`}
              title="Forget this; the assistant may ask again"
              onclick={() => onforgetDecision(d.key)}
            >
              <X class="size-3" />
            </button>
          </li>
        {/each}
      </ul>
    </details>
  {/if}
  {#if !hideExtras && !editing && !guidedSteps.length && chips.length && (!isEmpty || selected)}
    <div aria-label="Suggested prompts" class="mb-2 flex flex-wrap items-center gap-1.5">
      {@render chipRow(chips)}
    </div>
  {/if}
  {#if attachments.length || attaching || attachError}
    <div class="mb-2 space-y-1">
      <ul class="flex flex-wrap gap-2" aria-label="Attached to your next message">
        {#each attachments as a (a.id)}
          <li class="relative">
            {#if a.kind === 'image'}
              <img
                class="size-16 rounded-md border border-border object-cover"
                src={thumbUrl(a.file_path, 160) ?? mediaUrl(a.file_path) ?? ''}
                alt={a.name}
                title={a.name}
              />
            {:else if a.kind === 'audio'}
              <div
                class="flex h-16 max-w-36 items-center gap-1.5 rounded-md border border-border bg-muted/40 px-2.5 text-xs"
                title={a.name}
              >
                <Music class="size-4 shrink-0 text-muted-foreground" />
                <span class="truncate">{a.name}</span>
              </div>
            {:else}
              <video
                class="size-16 rounded-md border border-border object-cover"
                src={mediaUrl(a.file_path) ?? ''}
                muted
                preload="metadata"
                title={a.name}
              ></video>
            {/if}
            <button
              type="button"
              class="absolute -right-2 -top-2 grid size-7 place-items-center rounded-full border border-border bg-background shadow-sm hover:bg-muted"
              aria-label={`Remove ${a.name}`}
              onclick={() => (attachments = attachments.filter(x => x.id !== a.id))}
            >
              <X class="size-3.5" />
            </button>
          </li>
        {/each}
        {#if attaching}
          <li
            class="grid size-16 place-items-center rounded-md border border-dashed border-border text-xs text-muted-foreground"
            role="status"
          >
            Adding…
          </li>
        {/if}
      </ul>
      {#if attachError}
        <p role="alert" class="text-xs text-destructive">{attachError}</p>
      {/if}
    </div>
  {/if}
  {#if queuedMessages.length > 0}
    <div class="mb-2 space-y-1" aria-label="Queued messages">
      {#each queuedMessages as q (q.id)}
        <div class="flex items-center justify-between gap-2 rounded-lg border border-border bg-muted/40 px-2.5 py-1 text-xs">
          <span class="min-w-0 truncate text-muted-foreground">
            <span class="font-medium text-foreground">Queued:</span> {q.text}
          </span>
          {#if onremoveQueued}
            <button
              type="button"
              class="grid size-5 shrink-0 place-items-center rounded text-muted-foreground hover:bg-muted hover:text-foreground"
              aria-label="Remove queued message"
              onclick={() => onremoveQueued(q.id)}
            >
              <X class="size-3" />
            </button>
          {/if}
        </div>
      {/each}
    </div>
  {/if}
  {#if mentionsOpen}
    <ul
      role="listbox"
      aria-label="Reference project entity"
      class="mb-2 max-h-48 overflow-y-auto rounded-lg border border-border bg-popover p-1 text-xs text-popover-foreground shadow-md"
    >
      {#each filteredMentions as item, idx (item.kind + ':' + item.id)}
        <li role="option" aria-selected={idx === mentionIndex}>
          <button
            type="button"
            class="flex w-full items-center justify-between gap-2 rounded px-2 py-1.5 text-left {idx === mentionIndex ? 'bg-accent text-accent-foreground' : 'hover:bg-accent/50'}"
            onclick={() => pickMention(item)}
          >
            <span class="truncate font-medium">{item.label}</span>
            <span class="shrink-0 rounded bg-muted px-1.5 py-0.5 text-[10px] capitalize text-muted-foreground">{item.kind}</span>
          </button>
        </li>
      {/each}
    </ul>
  {/if}
  <input
    bind:this={filePicker}
    type="file"
    class="hidden"
    multiple
    accept="image/png,image/jpeg,image/gif,image/webp,video/mp4,video/quicktime,video/webm,audio/mpeg,audio/mp3,audio/wav,audio/x-wav,audio/mp4,audio/m4a,audio/ogg,audio/webm,audio/flac,audio/aac"
    onchange={e => {
      void onattachFiles([...(e.currentTarget.files ?? [])]);
      e.currentTarget.value = '';
    }}
  />
  {#if pendingCount > 0}
    <div
      role="status"
      class="mb-2 flex items-center justify-between gap-2 rounded-lg border border-border bg-muted/50 px-3 py-1.5 text-xs text-muted-foreground"
    >
      <span class="flex min-w-0 items-center gap-2">
        <LoaderCircle class="size-3.5 shrink-0 animate-spin text-primary motion-reduce:animate-none" />
        <span class="truncate">
          {pendingCount} background {pendingCount === 1 ? 'task' : 'tasks'} running — you can keep chatting
        </span>
      </span>
      <span class="flex shrink-0 items-center gap-2">
        {#if onstopRunning}
          <Button
            type="button"
            variant="outline"
            size="sm"
            class="h-6 rounded-full px-2 text-[11px]"
            disabled={stoppingOps}
            onclick={() => void onstopRunning()}
          >
            <Square class="size-2.5 fill-current" />
            {stoppingOps ? 'Stopping…' : 'Stop'}
          </Button>
        {/if}
        <a href="/render" class="font-medium text-foreground underline underline-offset-4">View progress</a>
      </span>
    </div>
  {/if}
  <form
    class={dragging ? 'rounded-2xl outline-2 outline-dashed outline-ring' : ''}
    onsubmit={e => {
      e.preventDefault();
      void onsend();
    }}
    ondragover={e => {
      if (e.dataTransfer?.types.some(t => t === 'Files' || t === 'text/uri-list')) {
        e.preventDefault();
        dragging = true;
      }
    }}
    ondragleave={() => (dragging = false)}
    ondrop={oncomposerDrop}
  >
    <InputGroup.Root class="rounded-2xl bg-background shadow-none has-disabled:opacity-100 has-disabled:bg-background dark:has-disabled:bg-background">
      <InputGroup.Textarea
        aria-label="Message story assistant"
        bind:value={input}
        class="max-h-40 min-h-12 px-3 pt-2.5 pb-1.5"
        placeholder={editing
          ? 'Describe an edit (type @ to reference media/characters)…'
          : selected
            ? `What should change in ${selected.label}?`
            : attachments.length
              ? 'What should I do with this? e.g. “write a scene about him”'
              : 'Tell me your idea… (@ to tag scene/character/asset, paste media or link)'}
        onpaste={oncomposerPaste}
        onkeydown={e => {
          if (mentionsOpen) {
            if (e.key === 'ArrowDown') {
              e.preventDefault();
              mentionIndex = (mentionIndex + 1) % filteredMentions.length;
              return;
            }
            if (e.key === 'ArrowUp') {
              e.preventDefault();
              mentionIndex = (mentionIndex - 1 + filteredMentions.length) % filteredMentions.length;
              return;
            }
            if (e.key === 'Escape') {
              e.preventDefault();
              mentionDismissed = true;
              return;
            }
            if ((e.key === 'Enter' || e.key === 'Tab') && !e.shiftKey && !e.isComposing) {
              e.preventDefault();
              pickMention(filteredMentions[mentionIndex] ?? filteredMentions[0]);
              return;
            }
          }
          if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) {
            e.preventDefault();
            void onsend();
          }
        }}
      />
      <InputGroup.Addon align="block-end" class="gap-2">
        <DropdownMenu.Root>
          <DropdownMenu.Trigger>
            {#snippet child({ props })}
              <InputGroup.Button
                {...props}
                type="button"
                size="icon-sm"
                aria-label="Attach"
                title={attaching > 0
                  ? 'Wait for current file uploads to finish.'
                  : 'Attach picture, video or audio, or tag with @. Paste and drag-and-drop work too.'}
                disabled={attaching > 0}
              >
                <Paperclip class="size-4" />
              </InputGroup.Button>
            {/snippet}
          </DropdownMenu.Trigger>
          <DropdownMenu.Content align="start" side="top" class="w-72 max-w-[calc(100vw-2rem)]">
            <DropdownMenu.Item onclick={() => filePicker?.click()}>
              <span class="grid">
                <span>Picture, video or audio</span>
                <span class="text-xs text-muted-foreground">
                  Show media to the assistant or attach audio/BGM. Paste and drag-and-drop work too.
                </span>
              </span>
            </DropdownMenu.Item>
            {#if mentionItems.length}
              <DropdownMenu.Item
                onclick={() => {
                  const sep = input && !/\s$/.test(input) ? ' ' : '';
                  input = input + sep + '@';
                  mentionDismissed = false;
                  inputWrapper?.querySelector('textarea')?.focus();
                }}
              >
                <span class="flex items-start gap-2">
                  <AtSign class="mt-0.5 size-3.5 shrink-0 text-muted-foreground" />
                  <span class="grid">
                    <span>Reference scene, character, or Library item</span>
                    <span class="text-xs text-muted-foreground">Type @ anytime to tag an entity</span>
                  </span>
                </span>
              </DropdownMenu.Item>
            {/if}
            <DropdownMenu.Item
              onclick={() => {
                referenceURL = '';
                referenceOpen = true;
              }}
            >
              <span class="grid">
                <span>Match a look</span>
                <span class="text-xs text-muted-foreground">Copy the art style of an image, video or link</span>
              </span>
            </DropdownMenu.Item>
          </DropdownMenu.Content>
        </DropdownMenu.Root>
        {#if editing}
          <label class="inline-flex cursor-pointer select-none items-center gap-1.5 text-[11px] text-muted-foreground" title="Allow editing dialogue timing, J/L cuts, and captions">
            <input type="checkbox" class="size-3.5 accent-primary" bind:checked={allowSpeechEdits} />
            <span class="max-sm:sr-only">Allow speech edits</span>
          </label>
        {/if}
        {#if !editing}
          <DropdownMenu.Root>
            <DropdownMenu.Trigger>
              {#snippet child({ props })}
                <InputGroup.Button
                  {...props}
                  type="button"
                  size="sm"
                  aria-label={`Autonomy mode: ${MODE_LABEL[mode]}. ${MODE_HELP[mode]}`}
                  title={MODE_HELP[mode]}
                  class={mode === 'full' ? 'bg-primary text-primary-foreground hover:bg-primary/90' : mode === 'auto' ? 'bg-secondary' : ''}
                >
                  {#if mode === 'full'}
                    <Rocket class="size-3.5" />
                  {:else if mode === 'auto'}
                    <Zap class="size-3.5" />
                  {:else}
                    <Hand class="size-3.5" />
                  {/if}
                  <span class="max-[380px]:sr-only">{MODE_LABEL[mode]}</span>
                  <ChevronDown class="size-3" />
                </InputGroup.Button>
              {/snippet}
            </DropdownMenu.Trigger>
            <DropdownMenu.Content align="start" side="top" class="w-80 max-w-[calc(100vw-2rem)]">
              <DropdownMenu.RadioGroup
                value={mode}
                onValueChange={v => {
                  if (v === 'manual' || v === 'auto' || v === 'full') onsetMode(v);
                }}
              >
                {#each MODE_CHOICES as choice (choice.value)}
                  <DropdownMenu.RadioItem value={choice.value} class="items-start py-2">
                    <span class="grid gap-0.5">
                      <span class="flex items-center gap-1.5 font-medium">
                        {#if choice.value === 'full'}
                          <Rocket class="size-3.5" />
                        {:else if choice.value === 'auto'}
                          <Zap class="size-3.5" />
                        {:else}
                          <Hand class="size-3.5" />
                        {/if}
                        {choice.label}
                      </span>
                      <span class="text-xs leading-snug text-muted-foreground">{choice.desc}</span>
                    </span>
                  </DropdownMenu.RadioItem>
                {/each}
              </DropdownMenu.RadioGroup>
              {#if oncheckpointsChange}
                <DropdownMenu.Separator />
                <DropdownMenu.Item
                  role="menuitemcheckbox"
                  aria-checked={checkpoints}
                  closeOnSelect={false}
                  onclick={() => oncheckpointsChange?.(!checkpoints)}
                  class="items-start py-2"
                >
                  <span class="flex w-full items-start gap-2">
                    <span class="mt-0.5 flex size-4 shrink-0 items-center justify-center rounded border border-border {checkpoints ? 'bg-primary text-primary-foreground border-primary' : ''}">
                      {#if checkpoints}<Check class="size-3" />{/if}
                    </span>
                    <span class="grid gap-0.5">
                      <span class="font-medium">Confirm between stages</span>
                      <span class="text-xs leading-snug text-muted-foreground">Pause after reference images &amp; photos and before export so you can inspect or interrupt</span>
                    </span>
                  </span>
                </DropdownMenu.Item>
              {/if}
            </DropdownMenu.Content>
          </DropdownMenu.Root>
        {/if}
        <DropdownMenu.Root>
          <DropdownMenu.Trigger>
            {#snippet child({ props })}
              <InputGroup.Button {...props} type="button" size="sm" aria-label="Assistant mode" disabled={busy}>
                {#if reviewMode}
                  <SearchCheck class="size-3.5" />
                {:else}
                  <MessageSquare class="size-3.5" />
                {/if}
                <span class="max-[380px]:sr-only">{reviewMode ? 'Review' : 'Chat'}</span>
                <ChevronDown class="size-3.5" />
              </InputGroup.Button>
            {/snippet}
          </DropdownMenu.Trigger>
          <DropdownMenu.Content align="start" side="top" class="w-64 max-w-[calc(100vw-2rem)]">
            <DropdownMenu.RadioGroup
              value={reviewMode ? 'specialists' : 'assistant'}
              onValueChange={value => (reviewMode = value === 'specialists')}
            >
              <DropdownMenu.RadioItem value="assistant">
                <span class="grid">
                  <span>Chat</span>
                  <span class="text-xs text-muted-foreground">Plan, change and fix your story</span>
                </span>
              </DropdownMenu.RadioItem>
              <DropdownMenu.RadioItem value="specialists" disabled={!specialistSupported}>
                <span class="grid">
                  <span>Specialist review</span>
                  <span class="text-xs text-muted-foreground">
                    {specialistSupported
                      ? 'Get story and continuity feedback; changes nothing'
                      : 'Needs a connected AI session in AI setup below'}
                  </span>
                </span>
                {#if !specialistSupported}
                  <span class="ml-auto text-xs text-muted-foreground">Unavailable</span>
                {/if}
              </DropdownMenu.RadioItem>
            </DropdownMenu.RadioGroup>
            <DropdownMenu.Separator />
            <DropdownMenu.Item>
              {#snippet child({ props })}
                <a {...props} href="/settings#ai">AI setup</a>
              {/snippet}
            </DropdownMenu.Item>
          </DropdownMenu.Content>
        </DropdownMenu.Root>
        {#if busy}
          <div class="ml-auto flex items-center gap-1">
            {#if input.trim()}
              <InputGroup.Button
                type="submit"
                size="sm"
                variant="secondary"
                aria-label="Queue message"
                title="Queue message after current turn"
                disabled={attaching > 0 || historyLoading || sessionRequired || !!historyError}
              >
                <ListPlus class="size-3.5" />
                <span class="max-[380px]:sr-only">Queue</span>
              </InputGroup.Button>
              {#if oninterruptSend}
                <InputGroup.Button
                  type="button"
                  size="sm"
                  variant="default"
                  aria-label="Interrupt and steer"
                  title="Stop current turn and send now"
                  disabled={attaching > 0 || historyLoading || sessionRequired || !!historyError}
                  onclick={() => void oninterruptSend()}
                >
                  <FastForward class="size-3.5" />
                  <span class="max-[380px]:sr-only">Interrupt</span>
                </InputGroup.Button>
              {/if}
            {/if}
            <InputGroup.Button
              type="button"
              size="icon-sm"
              variant="outline"
              aria-label={cancelling ? 'Stopping…' : 'Stop planning'}
              title={cancelling ? 'Stopping…' : 'Stop planning'}
              disabled={cancelling}
              onclick={onstopPlanning}
            >
              {#if cancelling}
                <LoaderCircle class="size-4 animate-spin motion-reduce:animate-none" />
              {:else}
                <Square class="size-3.5 fill-current" />
              {/if}
            </InputGroup.Button>
          </div>
        {:else}
          <InputGroup.Button
            type="submit"
            size="icon-sm"
            variant="default"
            class="ml-auto"
            aria-label="Send message"
            title={attaching > 0
              ? 'Wait for uploads to finish'
              : sessionRequired
                ? 'Start or select an AI session above first'
                : historyError
                  ? 'Reload conversation history above before sending'
                  : !input.trim()
                    ? 'Enter a message to send'
                    : 'Send message'}
            disabled={attaching > 0 || historyLoading || sessionRequired || !!historyError || !input.trim()}
          >
            <ArrowUp class="size-4" />
          </InputGroup.Button>
        {/if}
      </InputGroup.Addon>
    </InputGroup.Root>
  </form>
  {#if cancelError}
    <p role="alert" class="mt-2 text-xs text-destructive">{cancelError}</p>
  {/if}
  {#if !hideExtras}
    <p class="mt-1.5 px-1 text-[11px] text-muted-foreground">Enter to send · Shift + Enter for a new line</p>
  {/if}
</div>
