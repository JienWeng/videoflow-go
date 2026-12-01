<script lang="ts">
  import { isImage, mediaUrl } from '$lib/api';
  import type { Asset, AssetUsage, Character } from '$lib/api-types';
  import AssetDescription from '$lib/assets/AssetDescription.svelte';
  import AssetDescriptionEditor from '$lib/assets/AssetDescriptionEditor.svelte';
  import { nodeTools } from '$lib/canvas/tools';
  import { Badge } from '$lib/components/ui/badge';
  import { Button } from '$lib/components/ui/button';
  import { Input } from '$lib/components/ui/input';
  import * as Dialog from '$lib/components/ui/dialog';
  import SelfCheck from '$lib/selfcheck/SelfCheck.svelte';
  import { selfCheckKindFor } from '$lib/selfcheck/selfcheck';
  import { Pin, Sparkles, Trash2, Upload } from '@lucide/svelte';
  import { mediaKind, typeLabel } from './catalog';

  let {
    detail,
    detailedView = $bindable(false),
    assets,
    characters,
    usage,
    usageError,
    assetTypeDraft = $bindable('other'),
    assetNameDraft = $bindable(''),
    assetDescriptionDraft = $bindable(''),
    identityTraits = $bindable<{ name: string; value: string }[]>([]),
    identityBusy,
    reviewBusy,
    regenerating,
    replaceBusy = false,
    tweakBusy = false,
    styleBusy,
    editableTypes,
    canonical,
    normalizeEditableType,
    assetDetailsDirty,
    versionGroup,
    onclose,
    onopenDetail,
    onreviewReference,
    onrequestRegeneration,
    onreplaceImage,
    ontweakImage,
    onloadUsage,
    onsaveIdentity,
    onopenDescribe,
    onderiveStyleFrom,
    onprepareDelete
  }: {
    detail: Asset | null;
    detailedView: boolean;
    assets: Asset[];
    characters: Character[];
    usage: Record<string, AssetUsage>;
    usageError: Record<string, string>;
    assetTypeDraft: string;
    assetNameDraft: string;
    assetDescriptionDraft: string;
    identityTraits: { name: string; value: string }[];
    identityBusy: boolean;
    reviewBusy: boolean;
    regenerating: string;
    replaceBusy?: boolean;
    tweakBusy?: boolean;
    styleBusy: string;
    editableTypes: string[];
    canonical: (t: string | null | undefined) => string;
    normalizeEditableType: (t: string | null | undefined) => string;
    assetDetailsDirty: () => boolean;
    versionGroup: (asset: Asset) => string;
    onclose: () => void;
    onopenDetail: (asset: Asset) => void;
    onreviewReference: (approved: boolean) => void;
    onrequestRegeneration: (asset: Asset) => void;
    onreplaceImage?: (asset: Asset, file: File) => void;
    ontweakImage?: (asset: Asset, instruction: string) => Promise<boolean> | void;
    onloadUsage: (id: string) => void;
    onsaveIdentity: () => void;
    onopenDescribe: (asset: Asset) => void;
    onderiveStyleFrom: (asset: Asset) => void;
    onprepareDelete: (asset: Asset) => void;
  } = $props();

  let tweakText = $state('');
  let replaceInput = $state<HTMLInputElement | null>(null);
  let lastDetailId = '';
  $effect(() => {
    const id = detail?.id ?? '';
    if (id !== lastDetailId) {
      lastDetailId = id;
      tweakText = '';
    }
  });
</script>

<Dialog.Root open={detail !== null} onOpenChange={open => !open && onclose()}>
  <Dialog.Content class="max-h-[90vh] max-w-4xl overflow-y-auto sm:max-w-4xl">
    <Dialog.Header>
      <Dialog.Title class="truncate">{detail?.name || detail?.id}</Dialog.Title>
      <Dialog.Description>{canonical(detail?.type).replaceAll('_', ' ')}</Dialog.Description>
      <div class="flex gap-1 pt-2" role="group" aria-label="Asset view">
        <Button size="sm" variant={!detailedView ? 'secondary' : 'ghost'} aria-pressed={!detailedView} onclick={() => (detailedView = false)}>
          Simple
        </Button>
        <Button size="sm" variant={detailedView ? 'secondary' : 'ghost'} aria-pressed={detailedView} onclick={() => (detailedView = true)}>
          Details{assetDetailsDirty() ? ' · Unsaved' : ''}
        </Button>
      </div>
    </Dialog.Header>
    {#if detail}
      {@const current = detail}
      <div class="grid items-start gap-6 md:grid-cols-[minmax(0,1fr)_280px]">
        <div class="flex h-[45dvh] items-center justify-center overflow-hidden rounded-md bg-muted md:h-[60dvh]">
          {#if mediaKind(detail) === 'video'}
            <!-- svelte-ignore a11y_media_has_caption -->
            <video controls preload="metadata" src={mediaUrl(detail.file_path)} class="h-full w-full rounded-md bg-black object-contain"></video>
          {:else if mediaKind(detail) === 'audio'}
            {#if mediaUrl(detail.file_path)}
              <audio controls preload="metadata" src={mediaUrl(detail.file_path)} class="w-full"></audio>
            {:else}
              <p class="p-8 text-sm text-muted-foreground">This audio file has no playable local URL.</p>
            {/if}
          {:else if mediaUrl(detail.file_path) && mediaKind(detail) === 'image'}
            <img class="h-full w-full rounded-md object-contain" src={mediaUrl(detail.file_path)} alt={detail.name || detail.id} />
          {:else}
            <div class="p-8 text-sm text-muted-foreground">This file type cannot be previewed here.</div>
          {/if}
        </div>
        <div class="space-y-3 text-xs">
          {#if mediaKind(detail) === 'image' && (onreplaceImage || ontweakImage)}
            <div class="space-y-2 rounded-md border border-border/70 bg-muted/20 p-2.5">
              <div class="flex items-center justify-between gap-2">
                <div>
                  <div class="font-medium">Update image</div>
                  <div class="text-[11px] text-muted-foreground">Keeps all scene &amp; canvas links</div>
                </div>
                {#if onreplaceImage}
                  <input
                    bind:this={replaceInput}
                    type="file"
                    accept="image/png,image/jpeg,image/gif,image/webp"
                    class="hidden"
                    onchange={(e) => {
                      const f = e.currentTarget.files?.[0];
                      e.currentTarget.value = '';
                      if (f) onreplaceImage(current, f);
                    }}
                  />
                  <Button
                    variant="outline"
                    size="sm"
                    disabled={replaceBusy || tweakBusy || identityBusy || reviewBusy}
                    onclick={() => replaceInput?.click()}
                  >
                    <Upload class="mr-1 size-3" />{replaceBusy ? 'Replacing…' : 'Replace image'}
                  </Button>
                {/if}
              </div>
              {#if ontweakImage}
                <form
                  class="flex gap-1.5"
                  onsubmit={async (e) => {
                    e.preventDefault();
                    const text = tweakText.trim();
                    if (!text || tweakBusy || replaceBusy) return;
                    const ok = await ontweakImage(current, text);
                    if (ok !== false) tweakText = '';
                  }}
                >
                  <Input
                    class="h-8 text-xs"
                    placeholder="AI tweak: e.g. sunset light, fuller leaves"
                    disabled={replaceBusy || tweakBusy || identityBusy || reviewBusy}
                    bind:value={tweakText}
                  />
                  <Button
                    type="submit"
                    variant="outline"
                    size="sm"
                    disabled={replaceBusy || tweakBusy || identityBusy || reviewBusy || !tweakText.trim()}
                  >
                    <Sparkles class="mr-1 size-3" />{tweakBusy ? 'Tweaking…' : 'AI tweak'}
                  </Button>
                </form>
              {/if}
            </div>
          {/if}
          {#if !detailedView}
            <AssetDescription description={detail.description ?? ''} />
          {/if}
          {#if detail.metadata_json?.consistency_review === 'rejected'}
            <p class="text-sm">Excluded from generation.</p>
          {/if}
          {#if selfCheckKindFor(detail.type)}
            {#key detail.id + ':' + (detail.file_path ?? '')}
              <SelfCheck kind={selfCheckKindFor(detail.type)} id={detail.id} record={detail.metadata_json} />
            {/key}
          {/if}
          {#if detailedView && detail.metadata_json?.consistency_review}
            <Button
              variant="outline"
              size="sm"
              disabled={reviewBusy || identityBusy || assetDetailsDirty()}
              onclick={() => onreviewReference(current.metadata_json?.consistency_review === 'rejected')}
            >
              {current.metadata_json?.consistency_review === 'rejected' ? 'Allow reuse' : 'Exclude from generation'}
            </Button>
          {/if}
          {#if detailedView && ['prop', 'location'].includes(detail.type)}
            <section aria-label="Asset versions">
              <h3 class="font-semibold">Versions</h3>
              <p class="mt-2 text-xs text-muted-foreground">
                Generate a candidate with the same identity locks. Scenes keep their selected version until you explicitly replace it.
              </p>
              <ul class="mt-2 space-y-1">
                {#each assets.filter(a => versionGroup(a) === versionGroup(current)) as version}
                  <li>
                    <button
                      type="button"
                      class="min-h-11 text-left underline underline-offset-4"
                      disabled={version.id === detail.id}
                      onclick={() => onopenDetail(version)}
                    >
                      {version.name} · {version.id === detail.id
                        ? 'Viewing'
                        : version.metadata_json?.consistency_review === 'rejected'
                          ? 'Excluded'
                          : 'Ready'}
                    </button>
                  </li>
                {/each}
              </ul>
              <Button
                variant="outline"
                size="sm"
                disabled={!!regenerating || identityBusy || reviewBusy}
                onclick={() => onrequestRegeneration(current)}
              >
                {regenerating === detail.id ? 'Generating version…' : 'Generate new version'}
              </Button>
            </section>
          {/if}
          <details>
            <summary class="cursor-pointer py-2 font-semibold">Used in this project</summary>
            <section aria-label="Asset usage">
              {#if usageError[detail.id]}
                <p class="mt-2 text-muted-foreground">{usageError[detail.id]}</p>
                <Button variant="outline" size="sm" onclick={() => onloadUsage(current.id)}>Reload usage</Button>
              {:else if !usage[detail.id]}
                <p class="mt-2 text-muted-foreground" role="status">Checking usage…</p>
              {:else if usage[detail.id].uses.length}
                <ul class="mt-2 space-y-2">
                  {#each usage[detail.id].uses as use}
                    <li>
                      {#if use.kind === 'scene'}
                        <a class="inline-flex min-h-11 items-center underline underline-offset-4" href={`/?view=story&scene_id=${encodeURIComponent(use.id)}`}>
                          {use.name} · Scene studio
                        </a>
                      {:else if use.kind === 'character'}
                        <a class="inline-flex min-h-11 items-center underline underline-offset-4" href={`/characters/${encodeURIComponent(use.id)}`}>
                          {use.name} · Character
                        </a>
                      {:else}
                        <span>{use.name} · {use.kind}</span>
                      {/if}
                    </li>
                  {/each}
                </ul>
                <p class="mt-2 text-xs text-muted-foreground">
                  Deleting this asset will detach it from the active bindings above; existing renders retain their saved files.
                </p>
              {:else}
                <p class="mt-2 text-muted-foreground">No active bindings. This asset is available for reuse.</p>
              {/if}
            </section>
          </details>
          {#if detailedView}
            <section aria-label="Asset identity locks">
              <h3 class="font-semibold">Asset details &amp; identity</h3>
              <div class="mt-3 space-y-3">
                <label class="block text-sm">
                  Asset type
                  <select
                    class="mt-1 w-full rounded-md border border-input bg-background px-3 py-2 text-sm"
                    disabled={identityBusy || reviewBusy || !editableTypes.includes(normalizeEditableType(detail.type))}
                    bind:value={assetTypeDraft}
                  >
                    {#each editableTypes.includes(normalizeEditableType(detail.type)) ? editableTypes : [normalizeEditableType(detail.type)] as t}
                      <option value={t}>{typeLabel(t)}</option>
                    {/each}
                  </select>
                </label>
                <label class="block text-sm">
                  Asset name
                  <input
                    class="mt-1 w-full rounded-md border border-input bg-background px-3 py-2"
                    disabled={identityBusy || reviewBusy}
                    bind:value={assetNameDraft}
                  />
                </label>
                <AssetDescriptionEditor bind:value={assetDescriptionDraft} disabled={identityBusy || reviewBusy} />
              </div>
              <p class="text-muted-foreground">
                Keep specific traits across scenes, for example kind: car and color: red. Select this reference in each scene studio. Changed appearances may need a new storyboard image.
              </p>
              {#each identityTraits as row, i}
                <div class="mt-2 flex gap-2">
                  <input
                    aria-label={`Trait ${i + 1} name`}
                    class="w-1/3 min-w-0 rounded border p-2"
                    disabled={identityBusy || reviewBusy}
                    bind:value={row.name}
                    placeholder="color"
                  />
                  <input
                    aria-label={`Trait ${i + 1} value`}
                    class="min-w-0 flex-1 rounded border p-2"
                    disabled={identityBusy || reviewBusy}
                    bind:value={row.value}
                    placeholder="red"
                  />
                  <button
                    aria-label={`Remove trait ${i + 1}`}
                    disabled={identityBusy || reviewBusy}
                    onclick={() => (identityTraits = identityTraits.filter((_, n) => n !== i))}
                  >
                    Remove
                  </button>
                </div>
              {/each}
              <Button
                size="sm"
                variant="outline"
                disabled={identityBusy || identityTraits.length >= 32}
                onclick={() => (identityTraits = [...identityTraits, { name: '', value: '' }])}
              >
                Add trait
              </Button>
              <Button size="sm" disabled={identityBusy || reviewBusy || !assetDetailsDirty()} onclick={onsaveIdentity}>
                {identityBusy ? 'Saving…' : 'Save asset details'}
              </Button>
            </section>

            {#each nodeTools('asset', detail.id, detail).filter(tool => tool.href.startsWith('/?view=edit')) as tool}
              <Button variant="outline" href={tool.href}>{tool.label}</Button>
            {/each}
            {#if detail.character_id}
              <div>
                <div class="mb-0.5 text-muted-foreground">Character</div>
                <div>{characters.find(c => c.id === current.character_id)?.name ?? current.character_id}</div>
              </div>
            {/if}
            {#if detail.tags_json?.length}
              <div>
                <div class="mb-1 text-muted-foreground">Tags</div>
                <div class="flex flex-wrap gap-1">
                  {#each detail.tags_json as tag}
                    <Badge variant="outline">{tag}</Badge>
                  {/each}
                </div>
              </div>
            {/if}
            <details>
              <summary class="cursor-pointer py-2 font-semibold">Technical information</summary>
              <p class="mb-2 break-all text-muted-foreground">{detail.id}</p>
              <div>
                <div class="mb-0.5 text-muted-foreground">File</div>
                <div class="break-all">{detail.file_path ?? '—'}</div>
              </div>
              {#if detail.created_at}
                <div>
                  <div class="mb-0.5 text-muted-foreground">Created</div>
                  <div>{detail.created_at}</div>
                </div>
              {/if}
              {#if detail.metadata_json && Object.keys(detail.metadata_json).length}
                <div>
                  <div class="mb-0.5 text-muted-foreground">Metadata</div>
                  <pre class="whitespace-pre-wrap break-all rounded-md bg-muted p-2 text-[11px]">{JSON.stringify(detail.metadata_json, null, 2)}</pre>
                </div>
              {/if}
            </details>
            <div class="flex flex-wrap gap-1 pt-1">
              <Button variant="outline" size="sm" onclick={() => onopenDescribe(current)}>
                <Sparkles class="mr-1 size-3" />Describe with AI
              </Button>
              {#if isImage(detail.file_path)}
                <Button variant="outline" size="sm" disabled={!!styleBusy} onclick={() => onderiveStyleFrom(current)}>
                  <Pin class="mr-1 size-3" />Derive visual style
                </Button>
              {/if}
              <Button
                variant="ghost"
                size="sm"
                class="text-destructive hover:text-destructive"
                onclick={() => onprepareDelete(current)}
              >
                <Trash2 class="mr-1 size-3" />Delete
              </Button>
            </div>
          {/if}
        </div>
      </div>
    {/if}
  </Dialog.Content>
</Dialog.Root>
