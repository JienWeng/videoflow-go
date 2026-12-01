import type { Edge, Node } from '@xyflow/svelte';

export interface ConnectionTarget {
  path: string;
  label: string;
  scene?: string;
}

/** User-editable relationships. Generated provenance stays read-only. */
export function connectionRoute(a: Node | undefined, b: Node | undefined): ConnectionTarget | null {
  if (!a || !b || a.id === b.id) return null;
  const pair = (x: string, y: string): [Node, Node] | null =>
    a.data?.kind === x && b.data?.kind === y
      ? [a, b]
      : a.data?.kind === y && b.data?.kind === x
        ? [b, a]
        : null;
  let p = pair('scene', 'character');
  if (p) {
    return {
      path: `/scenes/${encodeURIComponent(p[0].id)}/cast/${encodeURIComponent(p[1].id)}`,
      label: 'Cast member'
    };
  }
  p = pair('shot', 'asset');
  if (p) {
    return {
      path: `/shots/${encodeURIComponent(p[0].id)}/assets/${encodeURIComponent(p[1].id)}`,
      label: 'Shot asset'
    };
  }
  p = pair('scene', 'asset');
  if (p && ['prop', 'location'].includes(String(p[1].data?.asset_type))) {
    return {
      path: `/scenes/${encodeURIComponent(p[0].id)}/references/${encodeURIComponent(p[1].id)}`,
      scene: p[0].id,
      label: 'Scene reference'
    };
  }
  return null;
}

export function editableConnection(
  edge: Edge,
  a: Node | undefined,
  b: Node | undefined
): ConnectionTarget | null {
  const route = connectionRoute(a, b);
  return route && ['casts', 'uses'].includes(String(edge.data?.rel)) ? route : null;
}

export const relationshipLabels: Record<string, string> = {
  casts: 'Cast member',
  uses: 'Uses asset',
  reference: 'Character reference',
  shot: 'Shot in scene',
  render: 'Render job',
  output: 'Rendered video',
  storyboard: 'Generated storyboard',
  prop: 'Generated prop',
  location: 'Generated location'
};
