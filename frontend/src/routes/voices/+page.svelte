<script lang="ts">
  import { errorMessage } from '$lib/errors';
  import SpeechPicker from '$lib/voices/SpeechPicker.svelte';
  import { protectDraft } from '$lib/protect-draft';
  import { onMount } from 'svelte';
  import { page } from '$app/state';
  import { get, put, post, del, upload, mediaUrl } from '$lib/api';
  import { Button } from '$lib/components/ui/button';
  import { Badge } from '$lib/components/ui/badge';
  import { Mic, RefreshCw } from '@lucide/svelte';
  import type { Character } from '$lib/api-types';

  type Profile = { provider: string; model: string; voice_id: string; approved: boolean };
  type Document = { id: string; revision: number; data: Partial<Profile> };
  /** GET /voice/state */
  type VoiceState = {
    project_id: string;
    primary_provider?: string;
    auto_lock?: boolean;
    sound_mode?: string;
    video_service_takes_voice?: boolean;
    profiles: Document[];
    samples?: Record<string, string>;
  };
  const providers = ['fish', 'elevenlabs', 'gemini'];
  const providerName = (p: string) => ({ elevenlabs: 'ElevenLabs', gemini: 'Google Gemini' })[p] ?? 'Fish Audio';

  let selectedCharacter = $state('');
  let project = $state('');
  let primary = $state('fish');
  let autoLock = $state(false);
  let soundMode = $state('together');
  let takesVoice = $state(false);
  let profiles = $state<Document[]>([]);
  // Each character's voice sample file, and a counter so a replaced sample is fetched again.
  let samples = $state<Record<string, string>>({});
  let sampleVersion = $state(0);
  let forms = $state<Record<string, Profile>>({});
  let baselines = $state<Record<string, string>>({});
  let characters = $state<Character[]>([]);
  let busy = $state('');
  let error = $state('');
  let notice = $state('');
  let loaded = $state(false);

  const profileFor = (id: string) => profiles.find(p => p.id === id);
  const scoped = (path: string) => `${path}?project_id=${encodeURIComponent(project)}`;
  const changed = (id: string) => baselines[id] !== undefined && JSON.stringify(forms[id]) !== baselines[id];
  protectDraft(() => Object.keys(forms).some(changed), 'You have unsaved voice changes. Discard them and leave?');

  // Voices saved by earlier versions may name a provider that is no longer offered,
  // or carry fields this page does not use. Such a voice has to be chosen again.
  function formFor(id: string): Profile {
    const saved = profileFor(id)?.data;
    if (!saved || !providers.includes(saved.provider ?? '')) return { provider: primary, model: 'auto', voice_id: '', approved: false };
    return { provider: saved.provider!, model: saved.model || 'auto', voice_id: saved.voice_id ?? '', approved: !!saved.approved };
  }
  function resetForm(id: string) { forms[id] = formFor(id); baselines[id] = JSON.stringify(forms[id]); }

  async function refresh(reset = false) {
    const state = await get<VoiceState>(project ? scoped('/voice/state') : '/voice/state');
    if (project && state.project_id !== project) throw new Error('Project changed. Reload this page.');
    project = state.project_id;
    primary = state.primary_provider ?? 'fish';
    autoLock = !!state.auto_lock;
    soundMode = state.sound_mode === 'voice_first' ? 'voice_first' : 'together';
    takesVoice = !!state.video_service_takes_voice;
    profiles = state.profiles;
    samples = state.samples ?? {};
    characters = await get<Character[]>('/characters');
    if (selectedCharacter && !characters.some(c => c.id === selectedCharacter)) selectedCharacter = '';
    for (const c of characters) if (reset || !forms[c.id]) resetForm(c.id);
  }
  onMount(() => {
    selectedCharacter = page.url.searchParams.get('character_id') ?? '';
    refresh(true).catch(e => error = e.message).finally(() => loaded = true);
    const onMutated = () => void refresh(false);
    window.addEventListener('videoflow-workspace-mutated', onMutated);
    return () => window.removeEventListener('videoflow-workspace-mutated', onMutated);
  });

  async function action(key: string, fn: () => Promise<unknown>) {
    if (busy) return;
    busy = key; error = ''; notice = '';
    try { await fn(); } catch (e) { error = errorMessage(e); } finally { busy = ''; }
  }
  async function setPrimary(p: string) {
    await put('/voice/preferences', { primary_provider: p });
    primary = p;
    // Characters with no saved voice and no edits follow the new preference.
    for (const c of characters) if (!profileFor(c.id) && !changed(c.id)) resetForm(c.id);
  }
  async function toggleAutoLock(next: boolean) {
    await put('/voice/preferences', { auto_lock: next });
    autoLock = next;
    notice = next
      ? 'Auto-lock enabled: new characters will automatically receive distinct voices and lock voice-first lip-sync on ArgoLink.'
      : 'Auto-lock turned off. Existing saved character voices stay unchanged.';
  }
  async function setSoundMode(next: 'together' | 'voice_first') {
    await put('/sound-mode', { sound_mode: next });
    soundMode = next;
    notice = next === 'voice_first'
      ? 'Sound mode switched to voice-first lip-sync.'
      : 'Sound mode switched to native together mode.';
  }
  async function autoAssignVoices() {
    const res = await post<{
      assigned?: { character_name: string; voice_name: string }[];
      already_configured?: number;
      sound_mode?: string;
    }>('/voice/auto-assign', { enable_voice_first: takesVoice });
    await refresh(true);
    const items = res.assigned ?? [];
    notice = items.length
      ? `Assigned voices: ${items.map(a => `${a.character_name} → ${a.voice_name}`).join(', ')}.`
      : 'All character voices are already configured.';
  }
  async function saveProfile(id: string, name: string) {
    const submitted: Profile = { ...forms[id], voice_id: forms[id].voice_id.trim() };
    const saved = await put<Document>(scoped(`/voice/profiles/${id}`), { revision: profileFor(id)?.revision ?? 0, data: submitted });
    profiles = [...profiles.filter(p => p.id !== id), saved];
    resetForm(id);
    notice = `Voice saved for ${name}.`;
  }
  // A voice sample comes from a recording the user uploads, or is spoken by the saved voice.
  async function saveSample(id: string, name: string, file?: File) {
    let form: FormData | undefined;
    if (file) { form = new FormData(); form.append('file', file); }
    const sample = scoped(`/voice/samples/${id}`);
    const saved = await (form ? upload<{ file_path: string }>(sample, form) : post<{ file_path: string }>(sample));
    samples = { ...samples, [id]: saved.file_path };
    sampleVersion++;
    notice = `Voice sample saved for ${name}.`;
  }
  async function removeSample(id: string, name: string) {
    await del(scoped(`/voice/samples/${id}`));
    const { [id]: _, ...rest } = samples;
    samples = rest;
    notice = `Voice sample removed for ${name}.`;
  }
  const labelCls = 'my-3 flex flex-col gap-1.5 text-xs text-foreground';
  const fieldCls =
    'w-full min-h-9 rounded-md border border-input bg-background px-2.5 py-2 text-foreground focus-visible:outline-2 focus-visible:outline-ring focus-visible:outline-offset-[3px]';
  const linkCls =
    'inline-flex items-center gap-1.5 text-xs underline underline-offset-4 focus-visible:outline-2 focus-visible:outline-ring focus-visible:outline-offset-[3px]';
  const hintCls = 'text-[11px] leading-[1.7] text-muted-foreground [overflow-wrap:anywhere]';
</script>

<svelte:head><title>Voices · VideoFlow</title></svelte:head>

<div class="mx-auto max-w-[1160px] px-4 pt-6 pb-[60px] md:px-7 md:pt-8 md:pb-20">
  <header class="flex flex-col items-start justify-between gap-[14px] md:flex-row">
    <div><h1 class="my-2 flex items-center gap-3 text-[24px] font-[650] tracking-[-0.035em] md:text-[28px]"><Mic
      size={22} /> Voices</h1><p class="max-w-[650px] text-muted-foreground">Choose a voice for each character. When you add narration in the editor, each character's lines are spoken with the voice saved here.</p></div>
    <Button variant="outline" disabled={!!busy} onclick={() => action('refresh', () => refresh())}><RefreshCw size={15} /> Refresh</Button>
  </header>
  <nav class="my-5 mb-6 flex items-center gap-[14px] text-[13px]" aria-label="Related pages"><a class={linkCls} href="/library?tab=characters">Back to Characters</a><a
    class={linkCls} href="/settings#providers">Voice service keys</a></nav>
  {#if error}<div role="alert" class="my-3.5 rounded-lg border border-destructive/25 bg-muted px-4 py-3 text-[13px] text-destructive">{error}</div>{/if}
  {#if notice}<div role="status" class="my-3.5 rounded-lg border border-border bg-muted px-4 py-3 text-[13px]">{notice}</div>{/if}
  {#if !loaded}<p class={hintCls}>Loading this project's voices…</p>{:else}
  <div class="max-w-[420px]"><label class={labelCls}>Preferred voice service<select
    class={fieldCls}
    aria-label="Preferred voice service"
    value={primary}
    disabled={!!busy}
    onchange={e => {
      const p = e.currentTarget.value;
      e.currentTarget.value = primary;
      void action('primary', () => setPrimary(p));
    }}>{#each providers as p}<option value={p}>{providerName(p)}</option>{/each}</select></label><p
      class={hintCls}>Used first when a character has no voice yet. Voices already saved keep their service.</p></div>
  <section class="mt-6 rounded-xl border border-border bg-card p-5" aria-labelledby="auto-voice-heading">
    <div class="flex flex-wrap items-center justify-between gap-2">
      <div>
        <h2 id="auto-voice-heading" class="text-base font-semibold">Automatic voice consistency</h2>
        <p class={hintCls}>Automatically picks distinct voices for each character and locks voice-first lip-sync on ArgoLink (Seedance).</p>
      </div>
      <div class="flex items-center gap-2">
        <Badge variant={soundMode === 'voice_first' ? 'default' : 'secondary'}>
          {soundMode === 'voice_first' ? 'Voice-first lip-sync' : 'Native together'}
        </Badge>
        {#if takesVoice || soundMode === 'voice_first'}
          <Button
            size="sm"
            variant="outline"
            disabled={!!busy}
            onclick={() => action('sound-mode', () => setSoundMode(soundMode === 'voice_first' ? 'together' : 'voice_first'))}
          >
            {soundMode === 'voice_first' ? 'Use native together' : 'Use voice-first lip-sync'}
          </Button>
        {/if}
      </div>
    </div>
    {#if !takesVoice}
      <p class="mt-2 text-xs text-amber-700 dark:text-amber-300">
        Your active video service does not accept voice-first audio tracks directly; switch to ArgoLink (Seedance) in <a class="underline" href="/settings#ai">Settings → AI setup</a> to lock voices natively during video generation.
      </p>
    {/if}
    <div class="mt-3 flex flex-wrap items-center justify-between gap-3">
      <label class="flex items-center gap-2 text-xs font-medium text-foreground">
        <input
          type="checkbox"
          class="accent-primary focus-visible:outline-2 focus-visible:outline-ring focus-visible:outline-offset-[3px]"
          checked={autoLock}
          disabled={!!busy}
          onchange={e => void action('auto-lock', () => toggleAutoLock(e.currentTarget.checked))}
        />
        Auto-lock consistent character voices on every run
      </label>
      <Button
        variant="outline"
        size="sm"
        disabled={!!busy || !characters.length}
        onclick={() => action('auto-assign', autoAssignVoices)}
      >
        {busy === 'auto-assign' ? 'Assigning voices…' : 'Auto-assign missing voices'}
      </Button>
    </div>
  </section>
  <section class="mt-8" aria-labelledby="voice-heading">
    <div class="mb-2 flex items-center gap-[14px]"><h2 id="voice-heading" class="text-[20px] tracking-[-0.025em]">Character voices</h2></div>
    {#if !characters.length}<p class="rounded-[10px] border border-dashed border-border p-6 text-[13px] text-muted-foreground">Add a character in <a class={linkCls} href="/library?tab=characters">Characters</a>, then choose its voice here.</p>{:else}
    <label class="{labelCls} max-w-[320px]">Character<select
      class={fieldCls}
      aria-label="Voice character"
      bind:value={selectedCharacter}><option value="">All characters</option>{#each characters as c}<option
        value={c.id}>{c.name}</option>{/each}</select></label>
    <div class="mt-2 grid grid-cols-1 gap-4 md:grid-cols-2">
      {#each characters.filter(c => !selectedCharacter || c.id === selectedCharacter) as character (character.id)}
        {@const profile = forms[character.id]}
        {@const saved = profileFor(character.id)?.data}
        {#if profile}
        <article class="rounded-xl border border-border bg-card p-[22px]">
          <div
            class="flex flex-wrap items-center gap-[14px]"><h3 class="flex-1 text-base font-semibold">{character.name}</h3>{#if saved?.approved && saved.voice_id && providers.includes(saved.provider ?? '')}<Badge>Voice saved</Badge>{:else}<Badge
            variant="secondary">No voice yet</Badge>{/if}</div>
          <label class={labelCls}>Voice service<select
            class={fieldCls}
            aria-label={`Voice service for ${character.name}`}
            value={profile.provider}
            onchange={e => {
              profile.provider = e.currentTarget.value;
              profile.model = 'auto';
              profile.voice_id = '';
              profile.approved = false;
            }}>{#each providers as p}<option value={p}>{providerName(p)}</option>{/each}</select></label>
          <SpeechPicker
            provider={profile.provider}
            character={character.id}
            bind:model={profile.model}
            bind:voice={profile.voice_id}
            onpick={() => {
              profile.approved = true;
            }}
            onchange={() => {
              if (!profile.voice_id.trim()) profile.approved = false;
            }} />
          <label class={labelCls}>Voice ID<input
            class={fieldCls}
            aria-label={`Voice ID for ${character.name}`}
            bind:value={profile.voice_id}
            placeholder="Choose a voice above, or paste its ID"
            oninput={() => {
              if (!profile.voice_id.trim()) profile.approved = false;
            }} /></label>
          <label class="my-3 flex flex-row items-center gap-2 text-xs leading-[1.5] text-foreground"><input
            class="accent-primary focus-visible:outline-2 focus-visible:outline-ring focus-visible:outline-offset-[3px]"
            type="checkbox"
            bind:checked={profile.approved}
            disabled={!profile.voice_id.trim()} /> Use this voice for {character.name}</label>
          <div class="mt-4 flex flex-wrap items-center gap-[14px]"><Button
            disabled={!!busy || !changed(character.id)}
            onclick={() => action(`profile-${character.id}`, () => saveProfile(character.id, character.name))}>{busy === `profile-${character.id}` ? 'Saving…' : 'Save voice'}</Button>{#if changed(character.id)}<span
              class={hintCls}>Not saved yet</span>{/if}</div>
          <div class="mt-[18px] border-t border-border pt-4">
            <h4 class="mb-1 text-sm font-semibold">Voice sample for videos</h4>
            <p class={hintCls}>A few seconds of {character.name} speaking. Scene videos made from reference pictures are sent it, on video services that accept voice samples, so {character.name} sounds the same in every clip. Only the first 5 seconds are kept. Use only a voice you have the right to use.</p>
            {#if samples[character.id]}<audio
              class="mt-2.5 w-full"
              controls
              preload="none"
              src={`${mediaUrl(samples[character.id])}?v=${sampleVersion}`}
              aria-label={`Voice sample of ${character.name}`}></audio>{/if}
            <div class="mt-4 flex flex-wrap items-center gap-[14px]">
              <label class="m-0 inline-flex min-h-9 cursor-pointer items-center rounded-lg border border-border px-3.5 text-sm hover:bg-accent focus-within:outline-2 focus-within:outline-ring focus-within:outline-offset-2 {busy ? 'cursor-not-allowed opacity-50' : ''}"
                >{busy === `sample-${character.id}` ? 'Saving…' : samples[character.id] ? 'Replace recording' : 'Upload a recording'}<input
                class="sr-only"
                type="file"
                accept="audio/*,.mp3,.wav,.m4a,.flac"
                disabled={!!busy}
                aria-label={`Upload a voice sample for ${character.name}`}
                onchange={e => {
                  const file = e.currentTarget.files?.[0];
                  e.currentTarget.value = '';
                  if (file) void action(`sample-${character.id}`, () => saveSample(character.id, character.name, file));
                }} /></label>
              <Button
                variant="outline"
                disabled={!!busy || !(saved?.approved && saved.voice_id && !changed(character.id))}
                title={saved?.approved && saved.voice_id && !changed(character.id) ? 'Uses a little speech credit' : 'Save an active voice above first to generate a sample.'}
                onclick={() => action(`sample-${character.id}`, () => saveSample(character.id, character.name))}>Make from saved voice</Button>
              {#if !(saved?.approved && saved.voice_id) || changed(character.id)}
                <span class={hintCls}>
                  {changed(character.id) ? 'Save voice changes above first.' : 'Save an active voice above first to generate a sample.'}
                </span>
              {/if}
              {#if samples[character.id]}<Button
                variant="ghost"
                disabled={!!busy}
                onclick={() => action(`sample-${character.id}`, () => removeSample(character.id, character.name))}>Remove</Button>{/if}
            </div>
          </div>
        </article>
        {/if}
      {/each}
    </div>
    {/if}
  </section>
  {/if}
</div>
