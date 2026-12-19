<script lang="ts">
  import { onMount, untrack } from 'svelte';
  import { page } from '$app/state';
  import { replaceState } from '$app/navigation';
  import { get } from '$lib/api';
  import { subscribeJobs } from '$lib/sse';
  import { Users, Images, MapPin, Mic } from '@lucide/svelte';
  import CharacterLibrary from './CharacterLibrary.svelte';
  import LocationLibrary from './LocationLibrary.svelte';
  import AssetLibrary from './AssetLibrary.svelte';
  import type { Asset, Character, Project } from '$lib/api-types';
  const prefix = $props.id();
  type LibraryTab = 'characters' | 'locations' | 'media';
  const initialTabParam = (): LibraryTab => {
    const t = page.url.searchParams.get('tab') ?? '';
    if (t === 'locations' || t === 'backgrounds') return 'locations';
    if (['assets', 'media'].includes(t)) return 'media';
    return 'characters';
  };
  const tab = $derived(
    (page.state as { libraryTab?: LibraryTab }).libraryTab ??
      initialTabParam()
  );
  let projectName = $state(''),
    characterCount = $state<number | null>(null),
    locationCount = $state<number | null>(null),
    mediaCount = $state<number | null>(null);
  let charactersMounted = $state(false),
    locationsMounted = $state(false),
    mediaMounted = $state(false);
  let characters: CharacterLibrary | undefined = $state(),
    locations: LocationLibrary | undefined = $state(),
    media: AssetLibrary | undefined = $state();
  let lastTab = '';
  const initialReported: Record<LibraryTab, boolean> = { characters: false, locations: false, media: false };
  const staleTabs: Record<LibraryTab, boolean> = { characters: false, locations: false, media: false };
  const reportCounts = (
    source: LibraryTab,
    counts: { characters?: number; media?: number; locations?: number }
  ) => {
    if (typeof counts.characters === 'number') characterCount = counts.characters;
    if (typeof counts.media === 'number') mediaCount = counts.media;
    if (typeof counts.locations === 'number') locationCount = counts.locations;
    if (!initialReported[source]) {
      initialReported[source] = true;
      return;
    }
    for (const k of ['characters', 'locations', 'media'] as LibraryTab[]) {
      if (k !== source) staleTabs[k] = true;
    }
  };
  $effect(() => {
    const next = tab;
    if (next === lastTab) return;
    lastTab = next;
    untrack(() => {
      if (next === 'media') {
        if (mediaMounted && staleTabs.media) {
          staleTabs.media = false;
          void media?.reload();
        } else mediaMounted = true;
      } else if (next === 'locations') {
        if (locationsMounted && staleTabs.locations) {
          staleTabs.locations = false;
          void locations?.reload();
        } else locationsMounted = true;
      } else {
        if (charactersMounted && staleTabs.characters) {
          staleTabs.characters = false;
          void characters?.reload();
        } else charactersMounted = true;
      }
    });
  });
  function select(value: string) {
    const url = new URL(page.url);
    url.searchParams.set('tab', value);
    replaceState(url, { ...page.state, libraryTab: value });
  }
  function refreshHeaderCounts() {
    Promise.all([
      get<Project>('/projects/active').catch(() => null),
      get<Character[]>('/characters').catch(() => null),
      get<Asset[]>('/assets').catch(() => null)
    ]).then(([project, chars, allAssets]) => {
      if (project) projectName = project.name ?? '';
      if (Array.isArray(chars)) characterCount = chars.length;
      if (Array.isArray(allAssets)) {
        mediaCount = allAssets.length;
        locationCount = allAssets.filter(a => a.type === 'location' || a.type === 'background').length;
      }
    });
  }
  onMount(() => {
    refreshHeaderCounts();
    const onSync = () => {
      refreshHeaderCounts();
      if (tab === 'characters' && charactersMounted) void characters?.reload();
      else if (charactersMounted) staleTabs.characters = true;
      if (tab === 'locations' && locationsMounted) void locations?.reload();
      else if (locationsMounted) staleTabs.locations = true;
      if (tab === 'media' && mediaMounted) void media?.reload();
      else if (mediaMounted) staleTabs.media = true;
    };
    const unsubscribe = subscribeJobs(onSync, onSync);
    window.addEventListener('videoflow-workspace-mutated', onSync);
    return () => {
      unsubscribe();
      window.removeEventListener('videoflow-workspace-mutated', onSync);
    };
  });
</script>
<svelte:head><title>Library · VideoFlow</title></svelte:head>
<div class="mx-auto min-h-full w-full max-w-[1600px]">
 <header class="px-4 pt-6 sm:px-8 sm:pt-8"><div class="mb-5 space-y-1"><h1
   class="text-2xl font-semibold tracking-tight">Library</h1><p class="text-sm text-muted-foreground">Characters, backgrounds, voices, and uploaded media{projectName ? ` for ${projectName}` : ''}.</p></div>
 <div role="tablist" aria-label="Library collections" class="flex flex-wrap items-center gap-1.5 border-b border-border/70 pb-3">
 {#each ['characters','locations','media'] as value}{@const count=value==='characters'?characterCount:value==='locations'?locationCount:mediaCount}<button
   id={prefix+'-'+value}
   role="tab"
   aria-selected={tab===value}
   aria-controls={prefix+'-panel-'+value}
   tabindex={tab===value?0:-1}
   class="flex items-center gap-2 rounded-lg px-3.5 py-2 text-sm transition-colors {tab===value?'bg-accent font-medium text-foreground shadow-xs':'text-muted-foreground hover:bg-muted/60 hover:text-foreground'}"
   onclick={()=>select(value)}
   onkeydown={e => {
     if (['ArrowLeft', 'ArrowRight', 'Home', 'End'].includes(e.key)) {
       e.preventDefault();
       const tabs = ['characters', 'locations', 'media'];
       const idx = tabs.indexOf(value);
       const next =
         e.key === 'Home' ? 'characters' : e.key === 'End' ? 'media' : e.key === 'ArrowRight' ? tabs[(idx + 1) % tabs.length] : tabs[(idx + tabs.length - 1) % tabs.length];
       select(next);
       document.getElementById(prefix + '-' + next)?.focus();
     }
   }}>{#if value==='characters'}<Users class="size-4"/>{:else if value==='locations'}<MapPin class="size-4"/>{:else}<Images
     class="size-4"/>{/if}{value==='characters'?'Characters':value==='locations'?'Backgrounds':'Media'}{#if count!==null}<span
     class="rounded-md bg-muted px-1.5 py-0.5 text-xs tabular-nums text-muted-foreground">{count}</span>{/if}</button>{/each}
 <a href="/voices" class="flex items-center gap-2 rounded-lg px-3.5 py-2 text-sm text-muted-foreground transition-colors hover:bg-muted/60 hover:text-foreground"><Mic class="size-4" />Voices</a>
 </div></header>
 <div
   role="tabpanel"
   tabindex="0"
   id={prefix+'-panel-characters'}
   aria-labelledby={prefix+'-characters'}
   class={tab==='characters'?'':'hidden'}>{#if charactersMounted}<CharacterLibrary
   embedded
   bind:this={characters}
   oncounts={c => reportCounts('characters', c)}/>{/if}</div>
 <div
   role="tabpanel"
   tabindex="0"
   id={prefix+'-panel-locations'}
   aria-labelledby={prefix+'-locations'}
   class={tab==='locations'?'':'hidden'}>{#if locationsMounted}<LocationLibrary embedded bind:this={locations} oncounts={c => reportCounts('locations', c)}/>{/if}</div>
 <div
   role="tabpanel"
   tabindex="0"
   id={prefix+'-panel-media'}
   aria-labelledby={prefix+'-media'}
   class={tab==='media'?'':'hidden'}>{#if mediaMounted}<AssetLibrary embedded bind:this={media} oncounts={c => reportCounts('media', c)}/>{/if}</div>
</div>
