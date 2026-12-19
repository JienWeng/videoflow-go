<script lang="ts">
  import { errorMessage } from '$lib/errors';
  import CreativePresetManager from '$lib/CreativePresetManager.svelte';
  import { protectDraft } from '$lib/protect-draft';
  import { THEME_KEY, setTheme as saveThemePreference } from '$lib/shell/theme';
  import GenerationRecovery from '$lib/GenerationRecovery.svelte';
  import { replaceState } from '$app/navigation';
  import { page } from '$app/state';
  import { onMount, tick } from 'svelte';
  import { get, put, post } from '$lib/api';
  import type { KeyCheck, ProviderInfo } from '$lib/api-types';
  import AISetup from '$lib/settings/AISetup.svelte';
  import AppearanceSection from '$lib/settings/AppearanceSection.svelte';
  import EndpointsSection from '$lib/settings/EndpointsSection.svelte';
  import ModelNamesSection from '$lib/settings/ModelNamesSection.svelte';
  import { Card, CardContent, CardHeader, CardTitle, CardDescription } from '$lib/components/ui/card';
  import { Button } from '$lib/components/ui/button';
  import { Input } from '$lib/components/ui/input';
  import { Separator } from '$lib/components/ui/separator';
  import { Skeleton } from '$lib/components/ui/skeleton';
  import { toast } from 'svelte-sonner';
  import {
    Plug,
    KeyRound,
    LoaderCircle,
    CircleCheck,
    Wifi
  } from '@lucide/svelte';

  // -------------------------------------------------------------- types
  type ProviderConfig = {
    name: string;
    configured: boolean;
    masked_key: string;
    base_url: string | null;
    from_db: boolean;
    /** What a video service last said about the saved key. */
    key_check?: KeyCheck | null;
  };
  type AppSettings = {
    all_text_local?: boolean;
    allow_custom_endpoints?: boolean;
    default_aspect_ratio: string;
    default_resolution?: string;
    default_video_provider: string;
    default_image_provider: string;
    default_scene_duration: number;
    dialogue_language: string;
    self_check_mode?: string;
    image_model: string;
    ref_image_model: string;
    video_model: string;
    media_model_preferences: Record<string, Record<string, string>>;
    render_negatives: string[];
    video_fallback_providers?: string[];
  };
  type TestResult = {
    checked?: string;
    message?: string;
    credentials_verified?: boolean;
    ok: boolean;
    latency_ms: number | null;
    error: string | null;
  };
  /** GET /settings/providers/{name}/models */
  type ModelList = { models: string[]; error?: string; capabilities?: VideoCapability[] };
  type ProviderPreset = {
    label: string;
    protocol: 'chat' | 'responses' | 'anthropic' | 'codex' | 'media' | 'video' | 'speech';
    url: string;
    model: string;
    preset: string;
    mode: 'auto' | 'tools' | 'json' | 'prompt';
    vision: boolean;
  };

  // -------------------------------------------------------------- state
  let providers = $state<ProviderInfo[]>([]);
  let app = $state<AppSettings | null>(null);
  let loaded = $state(false);
  let error = $state('');
  let busy = $state('');
  let saveStatus = $state('');
  let confirmClear = $state('');
  let durationError = $state('');
  const providerDirty = (name: string) =>
    !!provKeyInput[name]?.trim() || (provUrlInput[name] ?? '').trim() !== (provCfg[name]?.base_url ?? '');
  protectDraft(
    () => Object.keys(provKeyInput).some(providerDirty),
    'You have unsaved provider credentials. Discard them and leave?'
  );
  async function retryLoad() {
    error = '';
    loaded = false;
    try {
      await refresh();
    } catch (e) {
      error = errorMessage(e);
    } finally {
      loaded = true;
    }
  }
  let presets = $state<Record<string, ProviderPreset>>({});
  let newLabel = $state('');
  let newPreset = $state('openrouter');
  let newProtocol = $state('chat');
  let newUrl = $state('https://openrouter.ai/api/v1');
  let newModel = $state('openai/gpt-4o-mini');
  let newMode = $state('auto');
  let newVision = $state(true);
  function choosePreset() {
    const p = presets[newPreset];
    if (!p) return;
    newProtocol = p.protocol;
    newUrl = p.url ?? '';
    newModel = p.model;
  }
  async function addConnection() {
    busy = 'add-connection';
    try {
      await post('/settings/connections', {
        label: newLabel.trim(),
        preset: newPreset,
        protocol: newProtocol,
        base_url: newUrl || null,
        model: newModel.trim(),
        mode: newMode,
        vision: newVision
      });
      newLabel = '';
      await refresh();
      toast.success('Connection added. Add its key in AI connections.');
    } catch (e) {
      toast.error(errorMessage(e));
    } finally {
      busy = '';
    }
  }
  async function discoverModels(name: string) {
    busy = `models-${name}`;
    try {
      const result = await get<ModelList>(
        providerEndpoint(name, 'models') +
          (name === 'fal' ? '?modality=all' : name === 'byteplus' ? '?modality=video' : name === 'gemini' ? '?modality=all' : '')
      );
      if (result.error) {
        toast.error(result.error);
        return;
      }
      providers = providers.map(p =>
        p.name === name ? { ...p, suggested_models: result.models, models: result.models } : p
      );
      if (result.models.length) {
        testModelInput[name] = result.models[0];
        providerModelInput[name] = false;
      }
      toast.success(`Loaded ${result.models.length} supported models`);
    } catch (e) {
      toast.error(errorMessage(e));
    } finally {
      busy = '';
    }
  }

  // Per-provider editable form fields (key/base_url) + configured pill state.
  let provCfg = $state<Record<string, ProviderConfig>>({});
  let provKeyInput = $state<Record<string, string>>({});
  let provUrlInput = $state<Record<string, string>>({});
  let provTest = $state<Record<string, TestResult | undefined>>({});
  let testModelInput = $state<Record<string, string>>({});
  async function verifyModel(name: string) {
    busy = `verify-${name}`;
    try {
      const result = await post<{ ok: boolean; generation_tested?: boolean; error: string }>(
        providerEndpoint(name, 'verify-model'),
        { model: testModelInput[name]?.trim() }
      );
      if (result.ok)
        toast.success(
          result.generation_tested
            ? 'Model returned valid structured JSON'
            : 'Model catalog checked; no generation submitted.'
        );
      else toast.error(result.error);
    } catch (e) {
      toast.error(errorMessage(e));
    } finally {
      busy = '';
    }
  }

  // Theme radio — persisted to the shared localStorage key the shell reads.
  let theme = $state<'light' | 'dark' | 'system'>('system');

  // Active settings tab (bound so clicking a trigger switches sections).
  let tab = $state('ai');
  function settingsHash() {
    const h = window.location.hash.slice(1);
    tab =
      h === 'presets'
        ? 'presets'
        : ['providers', 'connections'].includes(h)
          ? 'connections'
          : h === 'advanced'
            ? 'advanced'
            : ['general', 'appearance'].includes(h)
              ? 'general'
              : 'ai';
  }
  // Links to the removed Media models tab (#models, #engines) land on AI setup.
  function chooseSection(value: string) {
    tab = value;
    replaceState('#' + value, page.state);
  }

  // ------------------------------------------------------------- labels
  const providerLabels: Record<string, string> = {
    openai: 'OpenAI Images',
    gemini: 'Google Gemini',
    elevenlabs: 'ElevenLabs',
    fish: 'Fish Audio',
    fal: 'fal.ai',
    byteplus: 'BytePlus ModelArk',
    openrouter: 'OpenRouter',
    custom: 'Custom (OpenAI-compatible)'
  };
  const FALLBACK_PRESETS: Record<string, ProviderPreset> = {
    openrouter: {
      label: 'OpenRouter',
      protocol: 'chat',
      url: 'https://openrouter.ai/api/v1',
      model: 'openai/gpt-4o-mini',
      preset: 'openrouter',
      mode: 'auto',
      vision: true
    }
  };

  // -------------------------------------------------------------- options
  const ASPECT_RATIOS = ['9:16', '16:9', '1:1', '4:5', '21:9', '4:3', '3:4'];
  // The backend writes the language name into prompts, so save names; `code` reads older saves.
  const DIALOGUE_LANGUAGES = [
    { value: 'Chinese', code: 'zh', label: 'Chinese' },
    { value: 'English', code: 'en', label: 'English' }
  ];
  const dialogueValue = (v: string) =>
    DIALOGUE_LANGUAGES.find(l => l.value.toLowerCase() === String(v ?? '').toLowerCase() || l.code === v)?.value ?? v;
  const CUSTOM = '__custom__';
  const LOAD_MODELS = '__load_models__';

  const selectablePresets = $derived.by(() => {
    const entries = Object.entries(presets).filter(
      ([id, preset]) => preset.preset === id && preset.protocol === 'chat'
    );
    return entries.length ? entries : Object.entries(FALLBACK_PRESETS);
  });

  function providerEndpoint(name: string, suffix?: string): string {
    const base = `/settings/providers/${encodeURIComponent(name)}`;
    return suffix ? `${base}/${suffix}` : base;
  }

  // ------------------------------------------------------------- derived
  const byName = $derived(Object.fromEntries(providers.map(p => [p.name, p])));
  let providerOpen = $state<Record<string, boolean>>({});
  const orderedProviders = $derived(providers);
  // -------------------------------------------------------------- load
  async function refresh() {
    // Everything the page needs is asked for at once, so it appears after one round trip.
    const [pr, pv, ap] = await Promise.all([
      get<Record<string, ProviderPreset>>('/settings/connection-presets').catch(() => FALLBACK_PRESETS),
      get<ProviderInfo[]>('/settings/providers'),
      get<AppSettings>('/settings/app')
    ]);
    presets = pr;
    providers = pv;
    testModelInput = Object.fromEntries(
      pv.map(p => [p.name, p.models?.[0] ?? p.suggested_models?.[0] ?? p.default_model ?? ''])
    );
    for (const p of providers) providerLabels[p.name] = p.label ?? p.name;
    app = ap;
    // Load each provider's secret config (masked key + base_url) in parallel.
    const cfgs = await Promise.all(pv.map(p => get<ProviderConfig>(providerEndpoint(p.name))));
    const cfgMap: Record<string, ProviderConfig> = {};
    const keyMap: Record<string, string> = {};
    const urlMap: Record<string, string> = {};
    for (const c of cfgs) {
      cfgMap[c.name] = c;
      keyMap[c.name] = provKeyInput[c.name] ?? '';
      urlMap[c.name] = c.base_url ?? '';
    }
    provCfg = cfgMap;
    provKeyInput = keyMap;
    provUrlInput = urlMap;
    // Model lists come from outside services and can be slow; the page does not wait for them.
    void loadEngineCatalogs();
  }

  onMount(() => {
    settingsHash();
    // Hydrate the theme radio from the shared key (fallback to system).
    try {
      const stored = localStorage.getItem(THEME_KEY);
      if (stored === 'light' || stored === 'dark' || stored === 'system') theme = stored;
    } catch {
      /* private mode / disabled storage */
    }
    refresh()
      .catch(e => (error = e.message))
      .finally(() => (loaded = true));
    const onMutated = () => void refresh();
    window.addEventListener('videoflow-workspace-mutated', onMutated);
    return () => window.removeEventListener('videoflow-workspace-mutated', onMutated);
  });

  let providerModelInput = $state<Record<string, boolean>>({});
  let providerModelCustom = $state<Record<string, string>>({});

  function providerModelOptions(name: string): string[] {
    const p = byName[name];
    const dedup = new Map<string, true>();
    for (const m of [...(p?.models ?? []), ...(p?.suggested_models ?? [])]) {
      if (m) dedup.set(m, true);
    }
    if (p?.default_model) dedup.set(p.default_model, true);
    return [...dedup.keys()];
  }

  function onProviderModelSelect(name: string, value: string) {
    if (value === LOAD_MODELS) {
      discoverModels(name);
      return;
    }
    if (value === CUSTOM) {
      providerModelInput[name] = true;
      providerModelCustom[name] = testModelInput[name] ?? '';
      return;
    }
    providerModelInput[name] = false;
    testModelInput[name] = value;
  }

  function commitProviderCustomModel(name: string) {
    const m = (providerModelCustom[name] ?? '').trim();
    providerModelInput[name] = false;
    if (m) testModelInput[name] = m;
  }

  // ----------------------------------------------------------- providers
  async function saveProvider(name: string) {
    busy = `prov-${name}`;
    try {
      const body: { api_key?: string; base_url?: string } = {};
      // Only send api_key if the user typed something; an empty field leaves the
      // stored key untouched (so saving a base_url alone keeps the key).
      const k = provKeyInput[name] ?? '';
      if (k.trim()) body.api_key = k.trim();
      if (name !== 'openai') body.base_url = (provUrlInput[name] ?? '').trim();
      const updated: ProviderConfig = await put(providerEndpoint(name), body);
      provCfg[name] = updated;
      provKeyInput[name] = '';
      provUrlInput[name] = updated.base_url ?? '';
      // Reflect the new configured-state in the catalog.
      providers = providers.map(p =>
        p.name === name ? { ...p, configured: updated.configured, from_db: updated.from_db } : p
      );
      provTest[name] = undefined;
      if (name === 'openai') await refresh();
      if (updated.key_check?.state === 'unchecked')
        toast(updated.key_check.message ?? `${providerLabels[name] ?? name} saved`);
      else toast.success(`${providerLabels[name] ?? name} saved`);
    } catch (e) {
      toast.error(errorMessage(e));
    } finally {
      busy = '';
    }
  }

  async function clearProvider(name: string) {
    busy = `prov-${name}`;
    try {
      const updated: ProviderConfig = await put(providerEndpoint(name), { api_key: '' });
      provCfg[name] = updated;
      provKeyInput[name] = '';
      providers = providers.map(p =>
        p.name === name ? { ...p, configured: updated.configured, from_db: updated.from_db } : p
      );
      provTest[name] = undefined;
      confirmClear = '';
      if (name === 'openai') await refresh();
      toast.success(`${providerLabels[name] ?? name} key cleared`);
    } catch (e) {
      toast.error(errorMessage(e));
    } finally {
      busy = '';
    }
  }

  async function testProvider(name: string) {
    busy = `test-${name}`;
    provTest[name] = undefined;
    try {
      const res: TestResult = await post(providerEndpoint(name, 'test'));
      provTest[name] = res;
      if (res.checked === 'key') provCfg[name] = await get(providerEndpoint(name));
      if (res.ok)
        toast.success(
          res.checked === 'configuration' || res.checked === 'key'
            ? res.message!
            : `${providerLabels[name] ?? name}: connected (${res.latency_ms}ms)`
        );
      else toast.error(`${providerLabels[name] ?? name}: ${res.error ?? 'failed'}`);
    } catch (e) {
      provTest[name] = { ok: false, latency_ms: null, error: errorMessage(e) };
      toast.error(errorMessage(e));
    } finally {
      busy = '';
    }
  }

  // -------------------------------------------------- app settings (engines/defaults)
  async function saveApp(patch: Partial<AppSettings>) {
    busy = 'app';
    saveStatus = 'Saving preferences…';
    try {
      const updated: AppSettings = await put('/settings/app', patch);
      app = updated;
      if (patch.default_image_provider || patch.default_video_provider) await loadEngineCatalogs();
      saveStatus = 'Preferences saved';
    } catch (e) {
      saveStatus = 'Could not save preferences. Check your connection and try again.';
      toast.error(errorMessage(e));
      // Rebuild controls from the last confirmed values, including native selects.
      const previous = app;
      app = null;
      await tick();
      app = previous;
    } finally {
      busy = '';
    }
  }

  type VideoCapability = {
    id: string;
    supported_frame_images?: string[];
    supported_durations?: number[];
    supported_resolutions?: string[];
    supported_aspect_ratios?: string[];
  };
  let engineCatalogs = $state<Record<string, string[]>>({
    image: ['openai/gpt-image-2'],
    video: ['google/veo-3.1-lite']
  });
  let videoCapabilities = $state<VideoCapability[]>([]);
  let catalogError = $state('');
  let catalogBusy = $state(false);
  let catalogSequence = 0;
  async function loadEngineCatalogs() {
    if (!app) return;
    const sequence = ++catalogSequence;
    const imageProvider = app.default_image_provider;
    const videoProvider = app.default_video_provider;
    catalogBusy = true;
    const failures: string[] = [];
    await Promise.all(
      ['image', 'video'].map(async modality => {
        const provider = modality === 'image' ? imageProvider : videoProvider;
        if (provider === 'openrouter' && !provCfg.openrouter?.configured) {
          if (sequence === catalogSequence) engineCatalogs = { ...engineCatalogs, [modality]: [] };
          return;
        }
        try {
          const result = await get<ModelList>(
            `/settings/providers/${encodeURIComponent(provider)}/models?modality=${modality}`
          );
          if (sequence !== catalogSequence) return;
          if (result.error) {
            failures.push(`${provider} ${modality}: ${result.error}`);
            engineCatalogs = { ...engineCatalogs, [modality]: [] };
            return;
          }
          engineCatalogs = { ...engineCatalogs, [modality]: result.models ?? [] };
          if (modality === 'video') videoCapabilities = result.capabilities ?? [];
        } catch (e) {
          failures.push(`${provider} ${modality}: ${errorMessage(e)}`);
        }
      })
    );
    if (sequence === catalogSequence) {
      catalogError = failures.join('; ');
      catalogBusy = false;
    }
  }
  function engineOptions(key: 'image_model' | 'ref_image_model' | 'video_model'): string[] {
    return engineCatalogs[key === 'video_model' ? 'video' : 'image'] ?? [];
  }
  function videoModelHint(): string {
    const model = videoCapabilities.find(model => model.id === app?.video_model);
    return model
      ? `Durations: ${model.supported_durations?.join(', ')} seconds. Resolutions: ${model.supported_resolutions?.join(', ')}.`
      : 'Capabilities are checked before the selected provider receives a render request.';
  }

  let engineCustomOpen = $state<Record<string, boolean>>({});
  let engineCustomVal = $state<Record<string, string>>({});

  function onEngineSelect(key: keyof AppSettings, value: string, current: string) {
    if (value === CUSTOM) {
      engineCustomOpen[key as string] = true;
      engineCustomVal[key as string] = current;
      return;
    }
    engineCustomOpen[key as string] = false;
    if (value !== current) saveApp({ [key]: value } as Partial<AppSettings>);
  }
  function commitEngineCustom(key: keyof AppSettings, current: string) {
    const v = (engineCustomVal[key as string] ?? '').trim();
    engineCustomOpen[key as string] = false;
    if (v && v !== current) saveApp({ [key]: v } as Partial<AppSettings>);
  }

  // Render negatives — editable list saved as a whole.
  let newNegative = $state('');
  function addNegative() {
    const v = newNegative.trim();
    if (!v || !app) return;
    if (app.render_negatives.includes(v)) {
      newNegative = '';
      return;
    }
    const next = [...app.render_negatives, v];
    newNegative = '';
    saveApp({ render_negatives: next });
  }
  function removeNegative(idx: number) {
    if (!app) return;
    const next = app.render_negatives.filter((_, i) => i !== idx);
    saveApp({ render_negatives: next });
  }

  // ------------------------------------------------------------- theme
  function setTheme(value: 'light' | 'dark' | 'system') {
    theme = value;
    saveThemePreference(value);
  }
</script>

<svelte:head><title>Settings · VideoFlow</title></svelte:head>

<div class="settings-page mx-auto max-w-5xl p-4 sm:p-8">
  <div class="mb-6 space-y-1">
    <h1 class="text-2xl font-semibold tracking-tight">Settings</h1>
    <p class="text-sm text-muted-foreground">Configure AI models, provider keys, and studio defaults.</p>
  </div>

  {#if error}
    <Card class="mb-4 border-destructive/40">
      <CardContent class="space-y-3 p-4"><p role="alert"
        class="text-sm text-destructive">Settings could not load: {error}</p><Button variant="outline" onclick={retryLoad}>Try again</Button></CardContent>
    </Card>
  {/if}

  {#if !loaded}
    <div role="status" aria-busy="true" aria-label="Loading settings" class="space-y-6">
      <div aria-hidden="true" class="flex flex-wrap gap-2 border-b border-border/70 pb-3">{#each Array(5) as _, i (i)}<Skeleton
        aria-hidden="true"
        class="h-9 w-28 rounded-lg motion-reduce:animate-none" />{/each}</div>
      <div class="space-y-6"><Skeleton
        aria-hidden="true"
        class="h-8 w-36 motion-reduce:animate-none" /><Skeleton
        aria-hidden="true"
        class="h-24 w-full motion-reduce:animate-none" /><Skeleton
        aria-hidden="true"
        class="h-8 w-44 motion-reduce:animate-none" /><Skeleton
        aria-hidden="true"
        class="h-40 w-full motion-reduce:animate-none" /></div>
    </div>
  {:else if !error}
    <div class="space-y-6">
      <nav aria-label="Settings sections" class="flex flex-wrap gap-1 border-b border-border/70 pb-3">
        {#each [
            { id: 'ai', label: 'AI & Models' },
            { id: 'connections', label: 'API Keys' },
            { id: 'general', label: 'General' },
            { id: 'presets', label: 'Styles & Presets' },
            { id: 'advanced', label: 'Advanced' }
          ] as section}
          <button
            type="button"
            aria-label={section.label}
            aria-current={tab===section.id?'page':undefined}
            onclick={()=>chooseSection(section.id)}
            class="rounded-lg px-3.5 py-2 text-sm transition-colors {tab===section.id?'bg-accent font-medium text-foreground shadow-xs':'text-muted-foreground hover:bg-muted/60 hover:text-foreground'}">{section.label}</button>
        {/each}
      </nav>
      <div class="min-w-0 space-y-6" data-testid="settings-content">
        {#if saveStatus}
          <div class="flex items-center">
            <span
              role="status"
              aria-live="polite"
              class="inline-flex items-center rounded-full bg-accent px-3 py-1 text-xs font-medium text-foreground">{saveStatus}</span>
          </div>
        {/if}
      {#if tab === 'ai'}
        <AISetup onopen={chooseSection} />
        <details class="rounded-xl border border-border/70 bg-card px-4 py-1">
          <summary class="cursor-pointer py-2.5 text-sm font-medium text-muted-foreground hover:text-foreground">Advanced model overrides</summary>
          <div class="pb-3 pt-1">
        <ModelNamesSection
          mode="models"
          {app}
          {busy}
          {catalogBusy}
          {catalogError}
          {providerLabels}
          bind:engineCustomOpen
          bind:engineCustomVal
          customToken={CUSTOM}
          {videoModelHint}
          {engineOptions}
          onloadCatalogs={loadEngineCatalogs}
          onengineSelect={onEngineSelect}
          oncommitCustom={commitEngineCustom}
          onaddNegative={addNegative}
          onremoveNegative={removeNegative}
        />
          </div>
        </details>
      {/if}
      {#if tab === 'presets'}<CreativePresetManager />{/if}
      <!-- ============================================ APPEARANCE -->
      {#if tab === 'general'}
        <AppearanceSection {theme} onsetTheme={setTheme} />
      {/if}
      <!-- ============================================ PROVIDERS -->
      {#if tab === 'connections'}
      <section id="providers" class="settings-section">
        <Card>
          <CardHeader>
            <CardTitle role="heading" aria-level={2} class="flex items-center gap-2 text-base">
              <Plug class="size-4" />API Keys
            </CardTitle>
            <CardDescription>
              Keys are stored securely on the server and never shown again after saving.
            </CardDescription>
          </CardHeader>
          <CardContent class="space-y-3">
            {#each orderedProviders as p (p.name)}
              {@const cfg = provCfg[p.name]}
              {@const test = provTest[p.name]}
              <details
                class="rounded-xl border border-border/70 bg-background/40 px-4 py-1 transition-colors open:border-border open:bg-background/80"
                open={providerOpen[p.name] ?? (p.name === app?.default_image_provider || p.name === app?.default_video_provider)}
                ontoggle={e=>providerOpen[p.name]=e.currentTarget.open}>
                <summary class="flex cursor-pointer list-none items-center justify-between gap-2 py-2.5 text-sm font-medium">
                  <span>{providerLabels[p.name] ?? p.name}</span>
                  {#if cfg?.key_check?.state === 'rejected'}<span
                    class="rounded-full bg-destructive/15 px-2.5 py-0.5 text-xs font-medium text-destructive">Key rejected</span>{:else if cfg?.key_check?.state === 'no_credit'}<span
                    class="rounded-full bg-destructive/15 px-2.5 py-0.5 text-xs font-medium text-destructive">No balance</span>{:else if cfg?.configured}<span
                    class="rounded-full bg-emerald-500/15 px-2.5 py-0.5 text-xs font-medium text-emerald-500">Connected</span>{:else}<span
                    class="rounded-full bg-muted px-2.5 py-0.5 text-xs font-normal text-muted-foreground">Not set</span>{/if}
                </summary>
              <div class="pb-3 pt-1" data-provider={p.name}>
                {#if cfg?.configured}
                  <p class="settings-help mb-2">{cfg.from_db ? cfg.masked_key : 'Provided by the server environment'}</p>
                {/if}
                {#if cfg?.key_check?.message}
                  <p
                    class="mb-2 text-xs {cfg.key_check.state === 'rejected' || cfg.key_check.state === 'no_credit' ? 'text-destructive' : 'text-muted-foreground'}"
                    role="status">{cfg.key_check.message}</p>
                {/if}

                <div class="grid gap-2 sm:grid-cols-2">
                  <div>
                    <label class="mb-1 block text-xs text-muted-foreground" for="key-{p.name}">
                      API key
                    </label>
                    <div class="relative">
                      <KeyRound
                        class="absolute left-2 top-1/2 size-3.5 -translate-y-1/2 text-muted-foreground"
                      />
                      <Input
                        id="key-{p.name}"
                        type="password"
                        autocomplete="off"
                        class="pl-7"
                        placeholder={cfg?.configured ? '•••••• (leave blank to keep)' : 'Paste API key'}
                        bind:value={provKeyInput[p.name]}
                      />
                    </div>
                  </div>
                  {#if p.name === 'custom' || (app?.allow_custom_endpoints && p.name !== 'openai')}
                    <div>
                      <label class="mb-1 block text-xs text-muted-foreground" for="conn-url-{p.name}">
                        Base URL
                      </label>
                      <Input
                        id="conn-url-{p.name}"
                        placeholder="https://api.example.com/v1"
                        bind:value={provUrlInput[p.name]}
                      />
                    </div>
                  {/if}
                </div>
                <p class="settings-help mt-2" role="status">{providerDirty(p.name) ? 'Unsaved credential changes' : 'No unsaved credential changes'}</p>
                <div class="mt-2 flex flex-wrap items-center gap-2">
                  {#if p.name === 'openai'}<p
                    class="settings-help">Used for images when native Codex image generation is unavailable.</p>{:else if p.protocol === 'speech'}<p
                    class="settings-help">Choose the voice service in AI setup and each character's voice in <a
                    class="underline" href="/voices">Voices</a>. Configuration checks do not generate speech.</p>{:else}
                  {#if providerModelInput[p.name]}
                    <Input
                      class="max-w-64"
                      aria-label={`Custom test model for ${p.label ?? p.name}`}
                      placeholder="Model ID to test"
                      bind:value={providerModelCustom[p.name]}
                      onkeydown={(e) => e.key === 'Enter' && commitProviderCustomModel(p.name)}
                    />
                    <Button
                      size="sm"
                      disabled={!providerModelCustom[p.name]?.trim() || busy === `verify-${p.name}`}
                      onclick={() => {
                        commitProviderCustomModel(p.name);
                        verifyModel(p.name);
                      }}
                    >
                      Verify
                    </Button>
                  {:else}
                    <select
                      aria-label={`Test model for ${p.label ?? p.name}`}
                      class="w-64 rounded-md border border-input bg-background px-2 py-1.5 text-sm"
                      disabled={!cfg?.configured || busy === `verify-${p.name}`}
                      value={testModelInput[p.name] ?? ''}
                      onchange={(e) => onProviderModelSelect(p.name, (e.currentTarget as HTMLSelectElement).value)}
                    >
                      {#if providerModelOptions(p.name).length}
                        {#each providerModelOptions(p.name) as m (m)}
                          <option value={m}>{m}</option>
                        {/each}
                      {:else}
                        <option value="" disabled>Load or enter model</option>
                      {/if}
                      <option value={LOAD_MODELS}>Load models…</option>
                      <option value={CUSTOM}>Custom…</option>
                    </select>
                    <Button
                      size="sm"
                      variant="outline"
                      disabled={!cfg?.configured || !testModelInput[p.name]?.trim() || busy === `verify-${p.name}`}
                      onclick={() => verifyModel(p.name)}
                    >
                      Verify
                    </Button>
                  {/if}
                  <span
                    class="settings-help">{p.protocol === 'chat'
                        ? 'Text model tests consume provider usage.'
                        : 'Catalog checks do not submit generation or verify account/model access.'}</span>{/if}
                  <Button
                    size="sm"
                    disabled={!!busy || !providerDirty(p.name)}
                    title={!providerDirty(p.name) ? 'No unsaved changes to save' : undefined}
                    onclick={() => saveProvider(p.name)}
                  >
                    {busy === `prov-${p.name}` ? 'Saving…' : 'Save'}
                  </Button>
                  <Button
                    size="sm"
                    variant="outline"
                    disabled={busy === `test-${p.name}` || !cfg?.configured}
                    title={!cfg?.configured
                      ? 'Save an API key first to test the connection'
                      : providerDirty(p.name)
                        ? 'Save your changes above before testing the new key'
                        : undefined}
                    onclick={() => testProvider(p.name)}
                  >
                    {#if busy === `test-${p.name}`}
                      <LoaderCircle class="size-3.5 mr-1 animate-spin" />Testing…
                    {:else}
                      <Wifi
                        class="size-3.5 mr-1" />{cfg?.key_check?.state === 'no_credit'
                            ? 'Check again'
                            : p.protocol === 'chat'
                              ? 'Test connection'
                              : p.protocol === 'video' && p.name !== 'byteplus'
                                ? 'Check key'
                                : 'Check configuration'}
                    {/if}
                  </Button>
                  {#if cfg?.from_db}
                    <Button
                      size="sm"
                      variant="ghost"
                      class="text-destructive hover:text-destructive"
                      disabled={busy === `prov-${p.name}`}
                      onclick={() => (confirmClear = p.name)}
                    >
                      Clear key
                    </Button>
                  {/if}
                  {#if !cfg?.configured}
                    <span class="settings-help">{providerDirty(p.name) ? 'Click Save first to store and test this key.' : 'Paste an API key above and click Save to enable testing.'}</span>
                  {:else if providerDirty(p.name)}
                    <span class="settings-help">Unsaved edits above — Save first to test the updated key.</span>
                  {/if}

                  {#if confirmClear === p.name}
                    <div class="w-full space-y-2 border-t border-border pt-3" role="group" aria-label={`Remove ${providerLabels[p.name] ?? p.name} key`}>
                      <p class="text-sm">Remove the saved {providerLabels[p.name] ?? p.name} key? Requests using it will stop working unless an environment key is available. Projects and outputs are kept.</p>
                      <Button size="sm" variant="destructive" disabled={!!busy} onclick={() => clearProvider(p.name)}>Remove saved key</Button>
                      <Button size="sm" variant="outline" onclick={() => (confirmClear = '')}>Keep key</Button>
                    </div>
                  {/if}
                  {#if test}
                    {#if test.ok}
                      <span class="flex items-center gap-1 text-xs text-emerald-500">
                        <CircleCheck
                          class="size-3.5" />{test.checked === 'configuration'
                              ? 'Configuration checked'
                              : test.checked === 'key'
                                ? test.credentials_verified
                                  ? 'Key accepted'
                                  : 'Key could not be checked'
                                : 'Connected'}
                        {#if test.checked !== 'configuration' && test.checked !== 'key' && test.latency_ms != null}({test.latency_ms}ms){/if}
                      </span>
                    {:else}
                      <span class="text-xs text-destructive">{test.error ?? 'Connection failed'}</span>
                    {/if}
                  {/if}
                </div>
              </div>
              {#if p.name !== orderedProviders[orderedProviders.length - 1].name}
                <Separator />
              {/if}
              </details>
            {/each}

          </CardContent>
        </Card>
      </section>
      {/if}

      <!-- ============================================ DEFAULTS -->
      {#if tab === 'general'}
      <section id="defaults" class="settings-section">
        <Card>
          <CardHeader>
            <CardTitle role="heading" aria-level={2} class="text-base">Scene defaults</CardTitle>
            <CardDescription>Applied to new scenes and renders.</CardDescription>
          </CardHeader>
          <CardContent class="settings-section">
            {#if app}
              <div class="flex flex-wrap items-center gap-3">
                <div class="min-w-[180px] flex-1 text-sm font-medium">Default aspect ratio</div>
                <select
                  aria-label="Default aspect ratio"
                  class="w-48 rounded-md border border-input bg-background px-2 py-1.5 text-sm"
                  disabled={busy === 'app'}
                  value={app.default_aspect_ratio}
                  onchange={(e) =>
                    saveApp({ default_aspect_ratio: (e.currentTarget as HTMLSelectElement).value })}
                >
                  {#each ASPECT_RATIOS as r (r)}
                    <option value={r}>{r}</option>
                  {/each}
                </select>
              </div>

              <div class="flex flex-wrap items-center gap-3">
                <div class="min-w-[180px] flex-1 text-sm font-medium">Default resolution</div>
                <select
                  aria-label="Default resolution"
                  class="w-48 rounded-md border border-input bg-background px-2 py-1.5 text-sm"
                  disabled={busy === 'app'}
                  value={app.default_resolution ?? 'auto'}
                  onchange={(e) =>
                    saveApp({ default_resolution: (e.currentTarget as HTMLSelectElement).value })}
                >
                  <option value="auto">Model default</option>
                  <option value="480p">480p</option>
                  <option value="720p">720p</option>
                  <option value="1080p">1080p HD</option>
                  <option value="4k">4K UHD</option>
                </select>
              </div>

              <div class="flex flex-wrap items-start gap-3">
                <div class="min-w-[180px] flex-1"><label class="settings-label"
                  for="scene-duration">Default scene duration (s)</label><p id="duration-hint" class="settings-help">1–120 whole seconds.</p></div>
                <div><Input
                  id="scene-duration"
                  aria-label="Default scene duration (seconds)"
                  aria-invalid={durationError ? 'true' : undefined}
                  aria-describedby={durationError ? 'duration-hint duration-error' : 'duration-hint'}
                  type="number"
                  min="1"
                  max="120"
                  step="1"
                  class="h-8 w-24 text-sm"
                  disabled={busy === 'app'}
                  value={app.default_scene_duration}
                  onfocus={() => durationError = ''}
                  oninput={() => durationError = ''}
                  onchange={e => {
                    const input = e.currentTarget as HTMLInputElement;
                    const n = Number(input.value);
                    if (!input.value || !Number.isInteger(n) || n < 1 || n > 120) {
                      durationError = 'Enter a scene duration from 1 to 120 in whole seconds.';
                      return;
                    }
                    durationError = '';
                    if (n !== app!.default_scene_duration) void saveApp({ default_scene_duration: n });
                  }} />
                {#if durationError}<p id="duration-error" role="alert" class="mt-2 max-w-xs text-sm text-destructive">{durationError}</p>{/if}</div>
              </div>

              <div class="flex flex-wrap items-center gap-3">
                <div class="min-w-[180px] flex-1 text-sm font-medium">Dialogue language</div>
                <select
                  aria-label="Dialogue language"
                  class="w-48 rounded-md border border-input bg-background px-2 py-1.5 text-sm"
                  disabled={busy === 'app'}
                  value={dialogueValue(app.dialogue_language)}
                  onchange={(e) =>
                    saveApp({ dialogue_language: (e.currentTarget as HTMLSelectElement).value })}
                >
                  {#if !DIALOGUE_LANGUAGES.some(l => l.value === dialogueValue(app!.dialogue_language))}<option
                    value={app.dialogue_language}>{app.dialogue_language}</option>{/if}
                  {#each DIALOGUE_LANGUAGES as l (l.value)}
                    <option value={l.value}>{l.label}</option>
                  {/each}
                </select>
              </div>

              <div class="flex flex-wrap items-start gap-3">
                <div class="min-w-[180px] flex-1">
                  <div class="text-sm font-medium">Visual quality check</div>
                  <p class="settings-help">Balanced passes minor nitpicks and skips uploaded photos; Off skips automatic visual checks in Full auto.</p>
                </div>
                <select
                  aria-label="Visual quality check"
                  class="w-48 rounded-md border border-input bg-background px-2 py-1.5 text-sm"
                  disabled={busy === 'app'}
                  value={app.self_check_mode || 'balanced'}
                  onchange={(e) =>
                    saveApp({ self_check_mode: (e.currentTarget as HTMLSelectElement).value })}
                >
                  <option value="balanced">Balanced (Recommended)</option>
                  <option value="strict">Strict</option>
                  <option value="off">Off (Skip auto checks)</option>
                </select>
              </div>
            {/if}
          </CardContent>
        </Card>

      </section>
      {/if}

      <!-- ============================================ MODEL NAMES -->
      {#if tab === 'advanced'}
        <ModelNamesSection
          mode="negatives"
          {app}
          {busy}
          {catalogBusy}
          {catalogError}
          {providerLabels}
          bind:newNegative
          customToken={CUSTOM}
          {videoModelHint}
          {engineOptions}
          onloadCatalogs={loadEngineCatalogs}
          onengineSelect={onEngineSelect}
          oncommitCustom={commitEngineCustom}
          onaddNegative={addNegative}
          onremoveNegative={removeNegative}
        />
        <details class="rounded-xl border border-border/70 bg-card px-4 py-1">
          <summary class="cursor-pointer py-2.5 text-sm font-medium text-muted-foreground hover:text-foreground">Custom API base URLs (advanced)</summary>
          <div class="pb-3 pt-1">
        <EndpointsSection
          {orderedProviders}
          {providerLabels}
          {provCfg}
          bind:provUrlInput
          allowCustomEndpoints={!!app?.allow_custom_endpoints}
          {selectablePresets}
          {busy}
          bind:newLabel
          bind:newPreset
          bind:newProtocol
          bind:newModel
          bind:newUrl
          bind:newMode
          bind:newVision
          onchoosePreset={choosePreset}
          onaddConnection={addConnection}
          onsaveProvider={saveProvider}
        />
          </div>
        </details>
      {/if}

      </div>
    </div>
  {/if}
</div>

{#if tab==='advanced'}<GenerationRecovery/>{/if}
<svelte:window onhashchange={settingsHash} />

<style>
  .settings-page {
    --settings-label-size: 0.875rem;
    --settings-help-size: 0.75rem;
    --settings-section-gap: 1rem;
  }
  .settings-page :global(.settings-label) {
    font-size: var(--settings-label-size);
    line-height: 1.25rem;
    font-weight: 500;
  }
  .settings-page :global(.settings-help) {
    font-size: var(--settings-help-size);
    line-height: 1rem;
    color: var(--muted-foreground);
  }
  .settings-page :global(.settings-section > :not(:last-child)) {
    margin-bottom: var(--settings-section-gap);
  }

  .settings-page :global([data-slot='card']) {
    border-radius: 0.75rem;
    border: 1px solid color-mix(in oklab, var(--border) 80%, transparent);
    background: var(--card);
    box-shadow: 0 1px 2px 0 rgb(0 0 0 / 0.04);
  }
  .settings-page :global(select) {
    max-width: 100%;
    height: 2.25rem;
    border-radius: 0.5rem;
  }
  .settings-page :global(summary) {
    min-height: 2.75rem;
    align-content: center;
  }
  @media (max-width: 639px) {
    .settings-page :global(select) {
      width: 100%;
    }
  }
</style>
