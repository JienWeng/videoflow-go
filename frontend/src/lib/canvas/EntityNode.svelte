<script lang="ts">
  import { Handle, Position, type NodeProps } from '@xyflow/svelte';
  import { Users, Image, Clapperboard, ListVideo, Film, RefreshCw, Trophy } from '@lucide/svelte';
  import { Badge } from '$lib/components/ui/badge';
  import { thumbUrl, isImage, isVideo } from '$lib/api';
  import { editOutputHref } from '$lib/editor/links';
  import { kindColor, KIND_LABELS } from './transform';

  let { id, data, selected }: NodeProps = $props();

  const icons: Record<string, typeof Users> = {
    character: Users,
    asset: Image,
    scene: Clapperboard,
    shot: ListVideo,
    render_job: Film,
    output: Film,
    final_video: Trophy
  };

  const kind = $derived(String(data.kind ?? ''));
  const Icon = $derived(icons[kind] ?? Film);
  // Scenes are authored roots; render_job/output are machine-derived. Tinting
  // the card background by family makes that hierarchy readable at a glance.
  const isScene = $derived(kind === 'scene');
  const isFinal = $derived(kind === 'final_video');
  const isDerived = $derived(kind === 'render_job' || kind === 'output');
  const generated = $derived(isDerived || isFinal);
  const preview = $derived(
    kind === 'character' && isImage(data.reference_preview_path as string)
      ? thumbUrl(data.reference_preview_path as string, 320)
      : kind === 'asset' && isImage(data.file_path as string)
        ? thumbUrl(data.file_path as string, 320)
        : kind === 'output' && (data.thumbnail_path || isVideo(data.video_path as string))
          ? thumbUrl((data.thumbnail_path || data.video_path) as string, 320)
          : null
  );
  const status = $derived(kind === 'render_job' ? String(data.status ?? '') : null);
  const badgeVariant = $derived(
    status === 'succeeded' ? 'default' : status === 'failed' ? 'destructive' : 'secondary'
  );
</script>

<!-- Kind-tinted left border: at far zoom levels labels vanish, but the accent
  colors keep the graph readable as structure-by-color (matches the minimap).
  Scenes (authored roots) get a thicker, primary-ringed card; render_job/output
  (machine-derived) get a dashed border + muted background so the authored vs
  generated hierarchy reads at a glance. -->
<div
  class="rounded-lg border border-l-2 px-3 py-2 text-xs
    {selected ? 'ring-2 ring-primary ring-offset-2 ring-offset-background' : ''}
    {isScene
      ? 'w-[190px] border-primary/60 bg-card ring-1 ring-primary/30'
      : isFinal
        ? 'w-[180px] border-amber-400/60 bg-card ring-1 ring-amber-400/30'
      : isDerived
        ? 'w-[180px] border-dashed border-border bg-muted/40'
        : 'w-[180px] border-border bg-card'}"
  style="border-left-color: {kindColor(kind)}; border-left-style: solid;"
>
  <!-- A large, grabbable handle on EACH side. The default xyflow handles are
    ~2-3px wide — effectively un-grabbable once the user zooms to a workable
    level (the reported "can't drag asset→shot" bug). With connectionMode="loose"
    (set on SvelteFlow) every handle acts as both source and target, so a drag
    can begin/end on either side regardless of cluster layout direction.
    handleConnect normalizes by kind, so orientation doesn't matter. -->
  <Handle
    id="l"
    type="source"
    position={Position.Left}
    isConnectable={!generated}
    class="entity-handle"
    title={generated?'Generated relationship':'Connect cast, scene props or locations, or shot assets'}
  />
  <div class="mb-1 flex items-center gap-1.5 text-xs text-muted-foreground"><Icon
    class="size-3 shrink-0" /><span>{KIND_LABELS[kind] ?? kind}</span>{#if data.duration}<span class="ml-auto">{data.duration}s</span>{/if}</div>
  <div class="flex items-center gap-1.5">
    <span class="truncate text-[13px] font-semibold" title={String(data.label ?? '')}>{data.label}</span>
  </div>
  {#if isScene && data.episode_number}<div
    class="mt-0.5 truncate text-[11px] text-muted-foreground"
    title={`Episode ${data.episode_number} · ${data.episode_title ?? ''}`}>Episode {data.episode_number} · {data.episode_title}</div>{/if}
  {#if isFinal}<div
    class="mt-1 text-[11px] text-muted-foreground">Joins {data.scene_count} scene {Number(data.scene_count) === 1 ? 'video' : 'videos'}</div><div
    class="truncate text-[11px] text-muted-foreground"
    title={(data.scene_titles as string[] ?? []).join(' → ')}>{(data.scene_titles as string[] ?? []).join(' → ')}</div>{/if}
  {#if preview}
    <img src={preview} alt={String(data.label ?? '')} loading="lazy" class="mt-1 h-16 w-full rounded object-cover {kind === 'character' ? 'object-top' : 'object-center'}" />
  {/if}
  {#if kind==='scene'&&data.onOpenScene}<button
    type="button"
    class="nodrag nopan mt-1.5 flex min-h-7 w-full items-center justify-center gap-1 rounded-md border border-border px-2 text-[11px] text-muted-foreground hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
    onclick={event => {
      event.stopPropagation();
      (data.onOpenScene as () => void)();
    }}>Open scene</button>{/if}
  {#if kind==='output'&&id}<a
    href={editOutputHref(id)}
    class="nodrag nopan mt-1.5 flex min-h-7 w-full items-center justify-center gap-1 rounded-md border border-border px-2 text-[11px] text-muted-foreground hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
    onclick={event => event.stopPropagation()}>Edit video</a>{/if}
  {#if kind==='character'&&data.onReferenceImages}<button
    type="button"
    class="nodrag nopan mt-2 flex min-h-8 w-full items-center justify-center gap-1.5 rounded-md border border-border px-2 text-xs text-muted-foreground hover:bg-accent focus-visible:outline-2 focus-visible:outline-ring"
    aria-label={`Reference images for ${data.label}`}
    onclick={event => {
      event.stopPropagation();
      (data.onReferenceImages as () => void)();
    }}><RefreshCw class="size-3"/>Reference images</button>{#if data.reference_review==='rejected'}<p
      class="mt-1 text-xs text-muted-foreground">Image excluded</p>{/if}{/if}
  {#if status}
    <div class="mt-1">
      <Badge variant={badgeVariant}>{status}</Badge>
    </div>
  {/if}
  <Handle
    id="r"
    type="source"
    position={Position.Right}
    isConnectable={!generated}
    class="entity-handle"
    title={generated?'Generated relationship':'Connect cast, scene props or locations, or shot assets'}
  />
</div>

<style>
  /* Big, reliably grabbable hit area above the node content/image. The visible
     dot stays modest, but the pointer target is generous so a hand-aimed drag
     actually starts/ends on the handle. */
  :global(.svelte-flow__handle.entity-handle) {
    width: 14px;
    height: 14px;
    border-radius: 9999px;
    background: hsl(0 0% 60%);
    border: 2px solid hsl(0 0% 18%);
    z-index: 20;
    pointer-events: all;
  }
  /* Overlapping source+target on the same side: keep both fully clickable by
     letting the topmost win the visual but both share the same center. */
  :global(.svelte-flow__handle.entity-handle:hover) {
    background: hsl(150 60% 50%);
  }
</style>
