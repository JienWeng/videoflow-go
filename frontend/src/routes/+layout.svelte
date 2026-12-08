<script lang="ts">
  import '../app.css';
  import CreateStoryDialog from '$lib/create/CreateStoryDialog.svelte';
  import { storyCreation } from '$lib/create/story-creation.svelte';
  import BrandLogo from '$lib/shell/BrandLogo.svelte';
  import { afterNavigate, replaceState } from '$app/navigation';
  import { Button } from '$lib/components/ui/button';
  import * as Dialog from '$lib/components/ui/dialog';
  import SessionSelector from '$lib/shell/SessionSelector.svelte';
  import ChatPanel from '$lib/chat/ChatPanel.svelte';
  import { Bot, Menu, Search, PanelLeftClose, PanelLeftOpen, Compass, Receipt, X } from '@lucide/svelte';
  import GuidePanel from '$lib/shell/GuidePanel.svelte';
  import Tour from '$lib/shell/Tour.svelte';
  import { guide } from '$lib/shell/guide.svelte';
  import { page } from '$app/state';
  import { onMount, tick } from 'svelte';
  import { Clapperboard, Film, FolderOpen, SlidersHorizontal } from '@lucide/svelte';
  import { Toaster } from '$lib/components/ui/sonner';
  import ActivityTray from '$lib/components/ActivityTray.svelte';
  import CommandPalette from '$lib/shell/CommandPalette.svelte';
  import { palette } from '$lib/shell/palette.svelte';
  import { initActivity } from '$lib/activity.svelte';
  import { get, setScopedProjectId } from '$lib/api';
  import type { Project } from '$lib/api-types';
  import { watchTheme } from '$lib/shell/theme';

  let { children } = $props();

  // The active project scopes every backend endpoint; switching does a full
  // page reload (see /projects), so fetching once on mount is always fresh.
  let activeProject = $state<Project | null>(null);
  let sidebarCollapsed = $state(false);
  function toggleSidebar() {
    sidebarCollapsed = !sidebarCollapsed;
    try {
      localStorage.setItem('videoflow.sidebar.collapsed', sidebarCollapsed ? '1' : '0');
    } catch {
      /* Keep the current layout when storage is unavailable. */
    }
  }

  let isMobile = $state(false);

  onMount(() => {
    try {
      sidebarCollapsed = localStorage.getItem('videoflow.sidebar.collapsed') === '1';
    } catch {
      /* Expanded is the safe default. */
    }
    const mq = window.matchMedia('(max-width: 767px)');
    isMobile = mq.matches;
    const onMq = (ev: MediaQueryListEvent) => {
      isMobile = ev.matches;
    };
    mq.addEventListener('change', onMq);

    const stopActivity = initActivity();
    const onAskAssistant = () => {
      if (page.url.pathname !== '/') {
        assistantDrawerOpen = true;
      }
    };
    window.addEventListener('videoflow-ask-assistant', onAskAssistant);
    // Keep <html> in sync with the saved theme preference
    // (the Settings appearance toggle writes localStorage['videoflow.theme']).
    // app.html applied the initial value pre-paint; this reacts to changes.
    const stopTheme = watchTheme();
    return () => {
      mq.removeEventListener('change', onMq);
      stopActivity();
      window.removeEventListener('videoflow-ask-assistant', onAskAssistant);
      stopTheme();
    };
  });

  $effect(() => {
    // SvelteKit soft navigation reuses the root layout after project activation.
    const path = page.url.pathname;
    void path;
    let latest = 0;
    const refresh = () => {
      const request = ++latest;
      get<Project>('/projects/active')
        .then(p => {
          if (request === latest) {
            activeProject = p;
            if (p?.id) setScopedProjectId(p.id);
          }
        })
        .catch(() => {});
    };
    refresh();
    window.addEventListener('videoflow:projects-changed', refresh);
    return () => {
      latest++;
      window.removeEventListener('videoflow:projects-changed', refresh);
    };
  });

  let navigationOpen = $state(false);
  let assistantDrawerOpen = $state(false);
  // Links such as /?view=story&new_story=1&op_id=… open the story dialog (it reads op_id itself).
  afterNavigate(() => {
    navigationOpen = false;
    storyCreation.open = false;
    if (page.url.pathname === '/') assistantDrawerOpen = false;
    if (page.url.pathname === '/' && page.url.searchParams.has('new_story'))
      void tick().then(() => {
        storyCreation.show();
        const url = new URL(page.url);
        url.searchParams.delete('new_story');
        replaceState(url, page.state);
      });
  });
  const navGroups = [
    {
      label: 'Workspace',
      items: [
        { href: '/', label: 'Studio', icon: Clapperboard },
        { href: '/library', label: 'Library', icon: FolderOpen },
        { href: '/render', label: 'Videos', icon: Film },
        { href: '/costs', label: 'Costs', icon: Receipt }
      ]
    }
  ];
  // The editor is contextual (reached from a render output), so it highlights Render.
  function isActive(href: string, pathname: string): boolean {
    if (href === '/') return pathname === '/';
    if (href === '/library') return pathname === '/library' || pathname === '/voices';
    if (href === '/render') return pathname.startsWith('/render');
    return pathname.startsWith(href);
  }

  // App-wide Cmd/Ctrl+K. Hoisted here (not the Studio page) so the palette is
  // reachable from every route — onboarding promises "press Ctrl/⌘ K anytime".
  function onKeydown(e: KeyboardEvent) {
    if ((e.metaKey || e.ctrlKey) && (e.key === 'k' || e.key === 'K')) {
      e.preventDefault();
      palette.toggle();
    } else if (e.key === 'Escape' && assistantDrawerOpen) {
      e.preventDefault();
      assistantDrawerOpen = false;
    }
  }
</script>

<div class="flex h-dvh min-w-0 flex-col bg-background text-foreground md:flex-row">
  {#snippet navigation(compact=false)}
    <a
      href="/projects"
      aria-label={activeProject?.name??'Choose project'}
      title={compact?(activeProject?.name??'Choose project'):undefined}
      class="mb-5 flex min-h-11 items-center gap-2 rounded-lg border border-border text-sm hover:bg-accent {compact?'justify-center px-0':'px-3'}"
      aria-current={page.url.pathname==='/projects'?'page':undefined}>
      <FolderOpen class="size-4 shrink-0" /><span class={compact?'sr-only':'truncate'}>{activeProject?.name ?? 'Choose project'}</span>
    </a>
    <nav aria-label="Primary" class="space-y-6">
      {#each navGroups as group}
        <div><p class={compact?'sr-only':'mb-2 px-3 text-xs font-medium text-muted-foreground'}>{group.label}</p>
          {#each group.items as item}
            <a
              href={item.href}
              data-tour={item.href==='/render'?'nav-videos':undefined}
              aria-label={item.label}
              title={compact?item.label:undefined}
              aria-current={isActive(item.href,page.url.pathname)?'page':undefined}
              class="flex min-h-11 items-center gap-3 rounded-lg text-sm {compact?'justify-center px-0':'px-3'} {isActive(item.href,page.url.pathname)?'bg-accent font-semibold':'text-muted-foreground hover:bg-accent hover:text-foreground'}"><item.icon
                class="size-4 shrink-0" /><span class={compact?'sr-only':''}>{item.label}</span></a>
          {/each}
        </div>
      {/each}
    </nav>
    <a
      href="/settings"
      aria-label="Settings"
      title={compact?'Settings':undefined}
      aria-current={isActive('/settings',page.url.pathname)?'page':undefined}
      class="mt-6 flex min-h-11 items-center gap-3 rounded-lg text-sm hover:bg-accent {compact?'justify-center px-0':'px-3'} {isActive('/settings',page.url.pathname)?'bg-accent font-semibold':'text-muted-foreground'}"><SlidersHorizontal
        class="size-4 shrink-0" /><span class={compact?'sr-only':''}>Settings</span></a>
  {/snippet}
  <header class="flex h-14 shrink-0 items-center gap-1 border-b border-border px-2 md:hidden">
    <Dialog.Root bind:open={navigationOpen}>
      <Dialog.Trigger><span
        class="inline-flex min-h-11 min-w-11 items-center justify-center rounded-lg hover:bg-accent"
        aria-label="Open navigation"><Menu class="size-5" /><span class="sr-only">Open navigation</span></span></Dialog.Trigger>
      <Dialog.Content
        class="max-h-[90dvh] overflow-y-auto"><Dialog.Header><Dialog.Title>Navigation</Dialog.Title><Dialog.Description>Switch workspace or open your project tools.</Dialog.Description></Dialog.Header>{@render navigation()}</Dialog.Content>
    </Dialog.Root>
    <a href="/" aria-label="VideoFlow" class="inline-flex min-h-11 min-w-11 items-center justify-center"><BrandLogo class="size-8" /></a>
    <div class="ml-auto flex items-center gap-0.5">
      {#if page.url.pathname !== '/'}
        <Button
          variant="ghost"
          size="icon"
          class="size-11"
          aria-label="Assistant"
          onclick={() => (assistantDrawerOpen = true)}><Bot class="size-5" /></Button>
      {/if}<Button
        variant="ghost"
        size="icon"
        class="size-11"
        aria-label="Guide"
        onclick={() => guide.openPanel()}><Compass class="size-5" /></Button><Button
        variant="ghost"
        size="icon"
        class="size-11"
        aria-label="Search"
        onclick={() => palette.toggle()}><Search class="size-5" /></Button>
      <div class="h-11 w-11 shrink-0" aria-hidden="true"></div>
    </div>
  </header>
  <aside
    aria-label="Sidebar"
    class="hidden shrink-0 flex-col border-r border-border bg-sidebar transition-[width,padding] duration-150 motion-reduce:transition-none md:flex {sidebarCollapsed?'w-16 p-2':'w-56 p-4'}">
    <div class="mb-5 flex min-h-11 items-center gap-1 {sidebarCollapsed?'flex-col':''}">
      <a
        href="/"
        aria-label="VideoFlow"
        title="VideoFlow"
        class="flex min-h-11 min-w-0 items-center {sidebarCollapsed?'w-full justify-center':'flex-1 px-1'}"><BrandLogo
          class={sidebarCollapsed?'size-8':'size-11'} /></a>
      <Button
        variant="ghost"
        size="icon"
        class="size-11 shrink-0"
        aria-label={sidebarCollapsed?'Expand sidebar':'Collapse sidebar'}
        title={sidebarCollapsed?'Expand sidebar':'Collapse sidebar'}
        aria-expanded={!sidebarCollapsed}
        aria-controls="desktop-sidebar-navigation"
        onclick={toggleSidebar}>{#if sidebarCollapsed}<PanelLeftOpen class="size-4" />{:else}<PanelLeftClose class="size-4" />{/if}</Button>
    </div>
    <div id="desktop-sidebar-navigation" class="min-h-0 flex-1 overflow-y-auto">{@render navigation(sidebarCollapsed)}</div>
    <div class="mt-3 border-t border-border pt-3">{#if page.url.pathname !== '/'}<Button
      variant="ghost"
      aria-label="Assistant"
      title={sidebarCollapsed?'Assistant':undefined}
      class="mb-1 min-h-11 w-full text-muted-foreground {sidebarCollapsed?'justify-center px-0':'justify-start'}"
      onclick={() => (assistantDrawerOpen = true)}><Bot class="size-4 shrink-0" /><span class={sidebarCollapsed?'sr-only':''}>Assistant</span></Button>{/if}<Button
      variant="ghost"
      data-tour="guide"
      aria-label="Guide"
      title={sidebarCollapsed?'Guide: checklist, tour and tips':undefined}
      class="mb-1 min-h-11 w-full text-muted-foreground {sidebarCollapsed?'justify-center px-0':'justify-start'}"
      onclick={()=>guide.openPanel()}><Compass class="size-4 shrink-0" /><span class={sidebarCollapsed?'sr-only':''}>Guide</span></Button><Button
      variant="ghost"
      aria-label="Search"
      title={sidebarCollapsed?'Search (Ctrl/⌘ K)':undefined}
      class="mb-2 min-h-11 w-full text-muted-foreground {sidebarCollapsed?'justify-center px-0':'justify-start'}"
      onclick={()=>palette.toggle()}><Search class="size-4 shrink-0" /><span
        class={sidebarCollapsed?'sr-only':''}>Search</span>{#if !sidebarCollapsed}<kbd
        class="ml-auto text-xs">⌘ K</kbd>{/if}</Button><div class="h-11 shrink-0" aria-hidden="true"></div></div>
  </aside>
  <main class="min-h-0 min-w-0 flex-1 overflow-auto">
    {@render children?.()}
  </main>
</div>

<div
  data-tour="nav-activity"
  class="fixed top-1.5 right-2 z-30 md:top-auto md:right-auto {isMobile || sidebarCollapsed ? 'md:bottom-2 md:left-2.5 w-11' : 'md:bottom-4 md:left-4 md:w-48'}"
>
  <ActivityTray compact={isMobile || sidebarCollapsed} />
</div>

<svelte:window onkeydown={onKeydown} />

<GuidePanel />
<Tour />
<!-- Single app-wide palette instance. Studio-only callbacks are read from the
  store (set by the Studio page on mount); off Studio they are undefined and
  the palette falls back to navigation. -->
<CommandPalette
  bind:open={palette.open}
  onfocus={(id) => palette.handlers.onfocus?.(id)}
  onnewstory={() => storyCreation.show()}
/>

<CreateStoryDialog />
{#if page.url.pathname !== '/'}
  <div
    role="dialog"
    aria-modal="true"
    aria-label="Story Assistant"
    aria-hidden={!assistantDrawerOpen}
    class={assistantDrawerOpen ? 'fixed inset-0 z-50 flex justify-end' : 'hidden'}
  >
    <button
      type="button"
      aria-label="Close Story Assistant"
      class="fixed inset-0 bg-black/50 backdrop-blur-[1px]"
      onclick={() => {
        assistantDrawerOpen = false;
      }}
    ></button>
    <div class="relative z-10 flex h-full w-full max-w-md sm:max-w-lg flex-col border-l border-border bg-background shadow-xl">
      <div class="flex items-center justify-between gap-2 border-b border-border px-4 py-3">
        <div class="min-w-0 space-y-1">
          <h2 class="text-base font-semibold">Story Assistant</h2>
          <SessionSelector minimal />
        </div>
        <Button
          variant="ghost"
          size="icon"
          class="size-8 shrink-0"
          aria-label="Close Story Assistant"
          onclick={() => {
            assistantDrawerOpen = false;
          }}
        >
          <X class="size-4" />
        </Button>
      </div>
      <div class="min-h-0 flex-1 overflow-hidden">
        <ChatPanel
          hideExtras
          onmutate={() => {
            window.dispatchEvent(new CustomEvent('videoflow-workspace-mutated'));
          }}
        />
      </div>
    </div>
  </div>
{/if}
<Toaster richColors />
