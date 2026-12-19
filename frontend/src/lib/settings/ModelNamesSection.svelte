<script lang="ts">
  import { Button } from '$lib/components/ui/button';
  import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '$lib/components/ui/card';
  import { Input } from '$lib/components/ui/input';
  import { Sparkles, Trash2, Plus } from '@lucide/svelte';

  type ModelKey = 'image_model' | 'ref_image_model' | 'video_model';

  export interface ModelSettingsApp {
    default_image_provider: string;
    default_video_provider: string;
    image_model: string;
    ref_image_model: string;
    video_model: string;
    render_negatives: string[];
  }

  let {
    mode,
    app,
    busy,
    catalogBusy,
    catalogError,
    providerLabels,
    engineCustomOpen = $bindable<Record<string, boolean>>({}),
    engineCustomVal = $bindable<Record<string, string>>({}),
    newNegative = $bindable(''),
    customToken,
    videoModelHint,
    engineOptions,
    onloadCatalogs,
    onengineSelect,
    oncommitCustom,
    onaddNegative,
    onremoveNegative
  }: {
    mode: 'models' | 'negatives';
    app: ModelSettingsApp | null;
    busy: string;
    catalogBusy: boolean;
    catalogError: string;
    providerLabels: Record<string, string>;
    engineCustomOpen?: Record<string, boolean>;
    engineCustomVal?: Record<string, string>;
    newNegative?: string;
    customToken: string;
    videoModelHint: () => string;
    engineOptions: (key: ModelKey) => string[];
    onloadCatalogs: () => void | Promise<void>;
    onengineSelect: (key: ModelKey, value: string, current: string) => void;
    oncommitCustom: (key: ModelKey, current: string) => void;
    onaddNegative: () => void | Promise<void>;
    onremoveNegative: (index: number) => void | Promise<void>;
  } = $props();
</script>

{#if mode === 'models'}
  <section id="engines" class="settings-section">
    <Card>
      <CardHeader>
        <CardTitle role="heading" aria-level={2} class="flex items-center gap-2 text-base">
          <Sparkles class="size-4" />Exact model names
        </CardTitle>
        <CardDescription>
          The exact model each service is asked for. The service itself is chosen in AI & Models.
        </CardDescription>
      </CardHeader>
      <CardContent class="settings-section">
        <Button size="sm" variant="outline" disabled={catalogBusy} onclick={onloadCatalogs}>
          {catalogBusy ? 'Loading catalogs…' : 'Refresh model catalogs'}
        </Button>
        {#if catalogError}
          <div role="alert" class="flex flex-wrap items-center gap-2 text-sm text-destructive">
            <span>{catalogError}</span>
            <Button size="sm" variant="outline" disabled={catalogBusy} onclick={onloadCatalogs}>Retry</Button>
          </div>
        {/if}
        {#if app}
          {@const engines = [
            {
              key: 'image_model' as const,
              label: 'Image model',
              hint: `Image generation via ${providerLabels[app.default_image_provider] ?? app.default_image_provider}.`
            },
            {
              key: 'ref_image_model' as const,
              label: 'Character and prop image model',
              hint: `Character references and props via ${providerLabels[app.default_image_provider] ?? app.default_image_provider}.`
            },
            { key: 'video_model' as const, label: 'Video model', hint: videoModelHint() }
          ]}
          {#each engines as eng (eng.key)}
            {@const cur = app[eng.key]}
            <div class="flex flex-wrap items-center gap-3">
              <div class="min-w-[180px] flex-1">
                <div class="settings-label">{eng.label}</div>
                <div class="settings-help">{eng.hint}</div>
              </div>
              <div class="flex items-center gap-2">
                {#if app.default_image_provider === 'openai' && (eng.key === 'image_model' || eng.key === 'ref_image_model')}
                  <span class="text-sm">{cur}</span>
                {:else if engineCustomOpen[eng.key]}
                  <Input
                    class="h-8 w-64 text-sm"
                    placeholder="Custom model id"
                    bind:value={engineCustomVal[eng.key]}
                    onkeydown={e => e.key === 'Enter' && oncommitCustom(eng.key, cur)}
                  />
                  <Button size="sm" disabled={busy === 'app'} onclick={() => oncommitCustom(eng.key, cur)}>Save</Button>
                  <Button size="sm" variant="ghost" onclick={() => (engineCustomOpen[eng.key] = false)}>Cancel</Button>
                {:else}
                  <select
                    aria-label={eng.label}
                    class="w-64 rounded-md border border-input bg-background px-2 py-1.5 text-sm"
                    disabled={busy === 'app'}
                    value={cur}
                    onchange={e => onengineSelect(eng.key, e.currentTarget.value, cur)}
                  >
                    {#if cur && !engineOptions(eng.key).includes(cur)}
                      <option value={cur}>{cur} — unverified custom ID</option>
                    {/if}
                    {#each engineOptions(eng.key) as m (m)}
                      <option value={m}>{m}</option>
                    {/each}
                    <option value={customToken}>Custom…</option>
                  </select>
                {/if}
              </div>
            </div>
          {/each}
        {/if}
      </CardContent>
    </Card>
  </section>
{:else}
  <section aria-label="Render preferences">
    <Card class="mt-4">
      <CardHeader>
        <CardTitle role="heading" aria-level={2} class="text-base">Render negative prompts</CardTitle>
        <CardDescription>Fragments appended to every render to steer the model away from common artefacts.</CardDescription>
      </CardHeader>
      <CardContent class="space-y-3">
        {#if app}
          {#if app.render_negatives.length}
            <div class="flex flex-wrap gap-2">
              {#each app.render_negatives as neg, i (neg)}
                <span class="inline-flex items-center gap-1 rounded-md border border-border bg-muted/40 px-2 py-1 text-xs">
                  {neg}
                  <button
                    type="button"
                    class="text-muted-foreground hover:text-destructive disabled:opacity-40"
                    title="Remove"
                    aria-label="Remove {neg}"
                    disabled={busy === 'app'}
                    onclick={() => onremoveNegative(i)}
                  >
                    <Trash2 class="size-3" />
                  </button>
                </span>
              {/each}
            </div>
          {:else}
            <p class="settings-help">No negative prompts yet.</p>
          {/if}
          <form
            class="flex items-center gap-2"
            onsubmit={e => {
              e.preventDefault();
              onaddNegative();
            }}
          >
            <Input
              class="h-8 max-w-xs text-sm"
              aria-label="New negative prompt"
              placeholder="e.g. blurry, extra fingers"
              bind:value={newNegative}
              disabled={busy === 'app'}
            />
            <Button type="submit" size="sm" variant="outline" disabled={busy === 'app' || !newNegative.trim()}>
              <Plus class="mr-1 size-3.5" />Add
            </Button>
          </form>
        {/if}
      </CardContent>
    </Card>
  </section>
{/if}
