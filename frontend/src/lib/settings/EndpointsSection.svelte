<script lang="ts">
  import type { ProviderInfo } from '$lib/api-types';
  import { Button } from '$lib/components/ui/button';
  import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '$lib/components/ui/card';
  import { Input } from '$lib/components/ui/input';

  export interface EndpointPreset {
    label: string;
    protocol: 'chat' | 'responses' | 'anthropic' | 'codex' | 'media' | 'video' | 'speech';
    url: string;
    model: string;
    preset: string;
    mode: 'auto' | 'tools' | 'json' | 'prompt';
    vision: boolean;
  }

  let {
    orderedProviders,
    providerLabels,
    provCfg,
    provUrlInput = $bindable<Record<string, string>>({}),
    allowCustomEndpoints = false,
    selectablePresets,
    busy,
    newLabel = $bindable(''),
    newPreset = $bindable('openrouter'),
    newProtocol = $bindable('chat'),
    newModel = $bindable(''),
    newUrl = $bindable(''),
    newMode = $bindable('auto'),
    newVision = $bindable(true),
    onchoosePreset,
    onaddConnection,
    onsaveProvider
  }: {
    orderedProviders: ProviderInfo[];
    providerLabels: Record<string, string>;
    provCfg: Record<string, { base_url: string | null }>;
    provUrlInput?: Record<string, string>;
    allowCustomEndpoints?: boolean;
    selectablePresets: [string, EndpointPreset][];
    busy: string;
    newLabel: string;
    newPreset: string;
    newProtocol: string;
    newModel: string;
    newUrl: string;
    newMode: string;
    newVision: boolean;
    onchoosePreset: () => void;
    onaddConnection: () => void | Promise<void>;
    onsaveProvider?: (name: string) => void | Promise<void>;
  } = $props();
</script>

<section id="endpoints" class="settings-section">
  <Card>
    <CardHeader>
      <CardTitle role="heading" aria-level={2} class="text-base">Connection details</CardTitle>
      <CardDescription>
        The address each service is reached at, and extra named connections. Keys are saved in AI connections.
      </CardDescription>
    </CardHeader>
    <CardContent class="space-y-3">
      {#each orderedProviders as p (p.name)}
        {@const editable = p.name === 'custom' || (allowCustomEndpoints && p.name !== 'openai')}
        <div class="flex flex-wrap items-center gap-3">
          <label class="min-w-[180px] flex-1 text-sm font-medium" for="url-{p.name}">
            {providerLabels[p.name] ?? p.name} base URL
          </label>
          {#if editable}
            <Input
              id="url-{p.name}"
              class="h-8 w-full text-sm sm:w-80"
              placeholder="https://api.example.com/v1"
              bind:value={provUrlInput[p.name]}
            />
            {#if onsaveProvider}
              <Button
                size="sm"
                variant="outline"
                disabled={busy === `prov-${p.name}`}
                onclick={() => onsaveProvider(p.name)}
              >
                Save URL
              </Button>
            {/if}
          {:else}
            <Input id="url-{p.name}" class="h-8 w-full text-sm sm:w-96" readonly value={provCfg[p.name]?.base_url ?? ''} />
          {/if}
        </div>
      {/each}
      <details class="rounded-lg border p-4">
        <summary class="cursor-pointer text-sm font-medium">Additional connections</summary>
        <div class="mt-3 space-y-3">
          <p class="settings-help">
            Only add a named OpenRouter connection if you need a separate account or configuration. To set up your primary account, use OpenRouter in AI connections.
          </p>
          <div class="grid gap-3 sm:grid-cols-2">
            <label class="text-xs">Name<Input bind:value={newLabel} placeholder="My OpenRouter" /></label>
            <label class="text-xs">
              Provider
              <select class="block w-full rounded border bg-background p-2" bind:value={newPreset} onchange={onchoosePreset}>
                {#each selectablePresets as [id, p]}
                  <option value={id}>{p.label}</option>
                {/each}
              </select>
            </label>
            <label class="text-xs">
              Protocol
              <select class="block w-full rounded border bg-background p-2" bind:value={newProtocol}>
                <option value="chat">OpenRouter Chat Completions</option>
              </select>
            </label>
            <label class="text-xs">Default model<Input bind:value={newModel} placeholder="Model ID from your provider" /></label>
            <label class="text-xs">Base URL<Input bind:value={newUrl} /></label>
            <label class="text-xs">
              Chat Completions output mode
              <select class="block w-full rounded border bg-background p-2" bind:value={newMode} disabled={newProtocol !== 'chat'}>
                <option value="auto">Provider default</option>
                <option value="prompt">JSON in prompt</option>
              </select>
            </label>
          </div>
          <label class="flex items-center gap-2 text-xs">
            <input type="checkbox" bind:checked={newVision} />
            Models on this connection accept images
          </label>
          <Button size="sm" disabled={!newLabel.trim() || busy === 'add-connection'} onclick={onaddConnection}>
            Add connection
          </Button>
        </div>
      </details>
    </CardContent>
  </Card>
</section>
