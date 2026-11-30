import type { Node, Edge } from '@xyflow/svelte';
const W = 180,
  H = 60;
const IMG_RE = /\.(png|jpe?g|webp|gif)$/i;
export function nodeSize(n: Node): { w: number; h: number } {
  const d = (n.data ?? {}) as Record<string, unknown>;
  const kind = String(d.kind ?? '');
  let h = H;
  const hasPreview =
    (kind === 'asset' && IMG_RE.test(String(d.file_path ?? ''))) ||
    (kind === 'output' && !!d.thumbnail_path) ||
    (kind === 'character' && !!d.reference_preview_path);
  if (hasPreview) h += 70;
  if (kind === 'render_job') h += 26;
  if (kind === 'character') h += 58;
  if (kind === 'final_video') h += 40;
  if (kind === 'scene' && d.episode_number) h += 18;
  return { w: kind === 'scene' ? 190 : W, h };
}

export type Pos = { x: number; y: number };
export type LayoutBand = {
  id: string;
  kind: 'episode' | 'cast' | 'shared' | 'unlinked';
  title: string;
  subtitle?: string;
  showColumns?: boolean;
  x: number;
  y: number;
  width: number;
  height: number;
};

const GAP = 36,
  SCENE_GAP = 64,
  EPISODE_GAP = 120,
  BAND_GAP = 88,
  COLUMN = 290,
  COLS = 6;

const PAD_X = 28,
  PAD_TOP = 54,
  PAD_BOTTOM = 28;

const kind = (n: Node) => String(n.data?.kind ?? '');

function episodeKey(n: Node): string {
  const sid = n.data?.script_id;
  return sid ? `ep:${String(sid)}` : 'ep:__standalone__';
}

function episodeRank(n: Node): number {
  const num = Number(n.data?.episode_number);
  return n.data?.script_id && Number.isFinite(num) ? num : 1e9;
}

function compare(a: Node, b: Node) {
  if (kind(a) === 'scene' && kind(b) === 'scene') {
    const er = episodeRank(a) - episodeRank(b);
    if (er !== 0) return er;
    const ek = episodeKey(a).localeCompare(episodeKey(b));
    if (ek !== 0) return ek;
  }
  const field = kind(a) === 'scene' ? 'scene_order' : kind(a) === 'shot' ? 'shot_order' : null;
  const av = field ? Number(a.data?.[field]) : NaN,
    bv = field ? Number(b.data?.[field]) : NaN;
  if (Number.isFinite(av) && Number.isFinite(bv) && av !== bv) return av - bv;
  return (
    String(a.data?.label ?? a.id).localeCompare(String(b.data?.label ?? b.id), 'en', { numeric: true }) ||
    a.id.localeCompare(b.id)
  );
}

type Classification = {
  sorted: Node[];
  byId: Map<string, Node>;
  adjacent: Map<string, string[]>;
  characters: Node[];
  refs: Map<string, string[]>;
  references: Set<string>;
  sharedAssets: Set<string>;
  scenes: Node[];
  owner: Map<string, string>;
  episodes: {
    key: string;
    number: number;
    title: string;
    scenes: Node[];
    finals: Node[];
  }[];
  unpositionedFinals: Node[];
};

function classifyGraph(nodes: Node[], edges: Edge[]): Classification {
  const sorted = nodes.slice().sort((a, b) => kind(a).localeCompare(kind(b)) || compare(a, b));
  const byId = new Map(sorted.map(n => [n.id, n]));
  const adjacent = new Map(sorted.map(n => [n.id, [] as string[]]));
  for (const e of edges) {
    if (byId.has(e.source) && byId.has(e.target)) {
      adjacent.get(e.source)!.push(e.target);
      adjacent.get(e.target)!.push(e.source);
    }
  }
  for (const list of adjacent.values()) {
    list.sort((a, b) => a.localeCompare(b));
  }

  const characters = sorted.filter(n => kind(n) === 'character');
  const references = new Set<string>();
  const refs = new Map<string, string[]>();
  for (const c of characters) {
    const ids = [
      ...(Array.isArray(c.data?.reference_asset_ids_json) ? (c.data.reference_asset_ids_json as string[]) : []),
      ...adjacent.get(c.id)!
    ].filter(id => kind(byId.get(id) ?? c) === 'asset');
    const unique = [...new Set(ids)].filter(id => byId.has(id)).sort((a, b) => compare(byId.get(a)!, byId.get(b)!));
    refs.set(c.id, unique);
    unique.forEach(id => references.add(id));
  }

  const scenes = sorted.filter(n => kind(n) === 'scene').sort(compare);
  const sceneSet = new Set(scenes.map(s => s.id));

  // Identify shot -> scene links first so assets used via shots by >=2 scenes count as shared hubs.
  const shotScene = new Map<string, string>();
  for (const n of sorted) {
    if (kind(n) === 'shot') {
      const sid = String(n.data?.scene_id ?? '');
      if (sceneSet.has(sid)) shotScene.set(n.id, sid);
    }
  }
  for (const e of edges) {
    const src = byId.get(e.source);
    const dst = byId.get(e.target);
    if (!src || !dst) continue;
    if (kind(src) === 'scene' && kind(dst) === 'shot' && !shotScene.has(dst.id)) shotScene.set(dst.id, src.id);
    if (kind(dst) === 'scene' && kind(src) === 'shot' && !shotScene.has(src.id)) shotScene.set(src.id, dst.id);
  }

  const sharedAssets = new Set<string>();
  for (const n of sorted) {
    if (kind(n) !== 'asset' || references.has(n.id)) continue;
    const touching = new Set<string>();
    const meta = n.data?.metadata_json;
    const metaScene = meta && typeof meta === 'object' && 'scene_id' in meta ? meta.scene_id : undefined;
    const directScene = String(n.data?.scene_id ?? metaScene ?? '');
    if (sceneSet.has(directScene)) touching.add(directScene);
    for (const neighborId of adjacent.get(n.id) ?? []) {
      if (sceneSet.has(neighborId)) touching.add(neighborId);
      const viaShot = shotScene.get(neighborId);
      if (viaShot) touching.add(viaShot);
    }
    if (touching.size >= 2) sharedAssets.add(n.id);
  }

  const owner = new Map<string, string>();
  const blocked = (id: string) => {
    const k = kind(byId.get(id)!);
    return k === 'character' || k === 'final_video' || references.has(id) || sharedAssets.has(id);
  };
  for (const n of sorted) {
    if (blocked(n.id)) continue;
    const meta = n.data?.metadata_json;
    const metaScene = meta && typeof meta === 'object' && 'scene_id' in meta ? meta.scene_id : undefined;
    const id = String(n.data?.scene_id ?? metaScene ?? '');
    if (sceneSet.has(id)) owner.set(n.id, id);
  }
  for (const scene of scenes) owner.set(scene.id, scene.id);

  let frontier = scenes.flatMap(scene => sorted.filter(n => owner.get(n.id) === scene.id).map(n => n.id));
  while (frontier.length) {
    const next: string[] = [];
    for (const id of frontier) {
      for (const other of adjacent.get(id) ?? []) {
        if (owner.has(other) || blocked(other)) continue;
        owner.set(other, owner.get(id)!);
        next.push(other);
      }
    }
    frontier = next;
  }

  const episodeMap = new Map<string, { key: string; number: number; title: string; scenes: Node[]; finals: Node[] }>();
  const episodes: { key: string; number: number; title: string; scenes: Node[]; finals: Node[] }[] = [];
  for (const scene of scenes) {
    const key = episodeKey(scene);
    let g = episodeMap.get(key);
    if (!g) {
      g = {
        key,
        number: Number(scene.data?.episode_number ?? 0) || 0,
        title: String(scene.data?.episode_title ?? ''),
        scenes: [],
        finals: []
      };
      episodeMap.set(key, g);
      episodes.push(g);
    }
    g.scenes.push(scene);
  }

  const sceneToEp = new Map<string, string>();
  for (const s of scenes) sceneToEp.set(s.id, episodeKey(s));

  const finals = sorted.filter(n => kind(n) === 'final_video');
  const unpositionedFinals: Node[] = [];
  for (const f of finals) {
    let epKey = f.data?.script_id ? episodeKey(f) : '';
    if (!epKey || !episodeMap.has(epKey)) {
      const epVotes = new Map<string, number>();
      for (const neighbor of adjacent.get(f.id) ?? []) {
        const sc = owner.get(neighbor);
        const ek = sc ? sceneToEp.get(sc) : undefined;
        if (ek) epVotes.set(ek, (epVotes.get(ek) ?? 0) + 1);
      }
      let bestKey = '';
      let bestVotes = 0;
      for (const [ek, count] of [...epVotes.entries()].sort((a, b) => a[0].localeCompare(b[0]))) {
        if (count > bestVotes) {
          bestVotes = count;
          bestKey = ek;
        }
      }
      epKey = bestKey;
    }
    if (epKey && episodeMap.has(epKey)) {
      episodeMap.get(epKey)!.finals.push(f);
    } else {
      unpositionedFinals.push(f);
    }
  }

  return { sorted, byId, adjacent, characters, refs, references, sharedAssets, scenes, owner, episodes, unpositionedFinals };
}

/** Returns asset node IDs shared by 2+ scenes (either directly or via their shots). */
export function findSharedAssetIds(nodes: Node[], edges: Edge[]): Set<string> {
  return classifyGraph(nodes, edges).sharedAssets;
}

/** Episode-grouped stage layout: Episode swimlanes left-to-right, then shared cast/locations, then unlinked items. */
export function layout(nodes: Node[], edges: Edge[]): Node[] {
  const c = classifyGraph(nodes, edges);
  const positions = new Map<string, Pos>();
  let top = 0;

  for (const ep of c.episodes) {
    const epTop = top;
    let epBottom = epTop;
    for (const scene of ep.scenes) {
      let rowBottom = top;
      const group = c.sorted.filter(n => c.owner.get(n.id) === scene.id);
      const columns = [['scene'], ['shot'], ['asset'], ['render_job'], ['output']];
      columns.forEach((kinds, column) => {
        let y = top;
        for (const n of group.filter(n => kinds.includes(kind(n))).sort(compare)) {
          positions.set(n.id, { x: column * COLUMN, y });
          y += nodeSize(n).h + GAP;
          rowBottom = Math.max(rowBottom, y);
        }
      });
      epBottom = Math.max(epBottom, rowBottom);
      top = rowBottom + SCENE_GAP - GAP;
    }
    if (ep.finals.length > 0) {
      const contentBottom = Math.max(epTop, epBottom - GAP);
      const finalsH =
        ep.finals.reduce((sum, f) => sum + nodeSize(f).h, 0) + GAP * Math.max(0, ep.finals.length - 1);
      let fy = Math.max(epTop, Math.round((epTop + contentBottom - finalsH) / 2));
      for (const f of ep.finals) {
        positions.set(f.id, { x: 5 * COLUMN, y: fy });
        fy += nodeSize(f).h + GAP;
        epBottom = Math.max(epBottom, fy);
      }
    }
    top = epBottom + EPISODE_GAP;
  }

  const bandLeft = c.scenes.length ? COLUMN : 0;
  for (const ch of c.characters) {
    let height = nodeSize(ch).h;
    positions.set(ch.id, { x: bandLeft, y: top });
    let col = 1;
    for (const id of c.refs.get(ch.id) ?? []) {
      if (positions.has(id)) continue;
      const n = c.byId.get(id)!;
      positions.set(id, { x: bandLeft + col++ * COLUMN, y: top });
      height = Math.max(height, nodeSize(n).h);
    }
    top += height + GAP;
  }
  if (c.characters.length) top += BAND_GAP - GAP;

  const sharedList = c.sorted.filter(n => c.sharedAssets.has(n.id) && !positions.has(n.id)).sort(compare);
  for (let start = 0; start < sharedList.length; start += COLS) {
    const row = sharedList.slice(start, start + COLS);
    row.forEach((n, i) => positions.set(n.id, { x: bandLeft + i * COLUMN, y: top }));
    top += Math.max(...row.map(n => nodeSize(n).h)) + GAP;
  }
  if (sharedList.length) top += BAND_GAP - GAP;

  const remaining = c.sorted.filter(n => !positions.has(n.id));
  for (let start = 0; start < remaining.length; start += COLS) {
    const row = remaining.slice(start, start + COLS);
    row.forEach((n, i) => positions.set(n.id, { x: i * COLUMN, y: top }));
    top += Math.max(...row.map(n => nodeSize(n).h)) + GAP;
  }

  return nodes.map(n => ({ ...n, position: positions.get(n.id)! }));
}

function wrapBand(
  id: string,
  kindName: LayoutBand['kind'],
  title: string,
  subtitle: string | undefined,
  bandNodes: Node[],
  showColumns = false
): LayoutBand | null {
  if (bandNodes.length === 0) return null;
  let minX = Infinity,
    minY = Infinity,
    maxX = -Infinity,
    maxY = -Infinity;
  for (const n of bandNodes) {
    if (!n.position || !Number.isFinite(n.position.x) || !Number.isFinite(n.position.y)) continue;
    const sz = nodeSize(n);
    minX = Math.min(minX, n.position.x);
    minY = Math.min(minY, n.position.y);
    maxX = Math.max(maxX, n.position.x + sz.w);
    maxY = Math.max(maxY, n.position.y + sz.h);
  }
  if (!Number.isFinite(minX)) return null;
  return {
    id,
    kind: kindName,
    title,
    subtitle,
    showColumns,
    x: minX - PAD_X,
    y: minY - PAD_TOP,
    width: Math.max(260, maxX - minX + PAD_X * 2),
    height: maxY - minY + PAD_TOP + PAD_BOTTOM
  };
}

/** Compute non-interactive backdrop swimlane boxes around arranged nodes. */
export function computeLayoutBands(nodes: Node[], edges: Edge[]): LayoutBand[] {
  if (nodes.length <= 1) return [];
  const c = classifyGraph(nodes, edges);
  const byId = new Map(nodes.map(n => [n.id, n]));
  const assigned = new Set<string>();
  const bands: LayoutBand[] = [];

  for (const ep of c.episodes) {
    const sceneSet = new Set(ep.scenes.map(s => s.id));
    const list: Node[] = [];
    for (const [id, scId] of c.owner.entries()) {
      if (sceneSet.has(scId) && byId.has(id)) {
        list.push(byId.get(id)!);
        assigned.add(id);
      }
    }
    for (const f of ep.finals) {
      if (byId.has(f.id)) {
        list.push(byId.get(f.id)!);
        assigned.add(f.id);
      }
    }
    const title =
      ep.number > 0 ? `Episode ${ep.number}${ep.title ? ` · ${ep.title}` : ''}` : 'Scenes';
    const subtitle = `${ep.scenes.length} ${ep.scenes.length === 1 ? 'scene' : 'scenes'}`;
    const b = wrapBand(`band:${ep.key}`, 'episode', title, subtitle, list, true);
    if (b) bands.push(b);
  }

  if (c.characters.length > 0) {
    const castNodes: Node[] = [];
    for (const ch of c.characters) {
      if (byId.has(ch.id) && !assigned.has(ch.id)) {
        castNodes.push(byId.get(ch.id)!);
        assigned.add(ch.id);
      }
      for (const refId of c.refs.get(ch.id) ?? []) {
        if (byId.has(refId) && !assigned.has(refId)) {
          castNodes.push(byId.get(refId)!);
          assigned.add(refId);
        }
      }
    }
    const b = wrapBand(
      'band:cast',
      'cast',
      'Cast & references',
      `${c.characters.length} ${c.characters.length === 1 ? 'character' : 'characters'}`,
      castNodes
    );
    if (b) bands.push(b);
  }

  const sharedNodes = nodes.filter(n => c.sharedAssets.has(n.id) && !assigned.has(n.id));
  for (const n of sharedNodes) assigned.add(n.id);
  const sharedBand = wrapBand(
    'band:shared',
    'shared',
    'Shared locations & props',
    `${sharedNodes.length} ${sharedNodes.length === 1 ? 'asset' : 'assets'}`,
    sharedNodes
  );
  if (sharedBand) bands.push(sharedBand);

  const unlinked = nodes.filter(n => !assigned.has(n.id));
  if (unlinked.length > 0 && bands.length > 0) {
    const b = wrapBand(
      'band:unlinked',
      'unlinked',
      'Unlinked items',
      `${unlinked.length} ${unlinked.length === 1 ? 'item' : 'items'}`,
      unlinked
    );
    if (b) bands.push(b);
  }

  return bands;
}

/** Preserve manual positions and fit new cards around actual occupied bounds. */
export function layoutFresh(nodes: Node[], edges: Edge[], saved: Record<string, Pos>): Node[] {
  const valid = (id: string) => saved[id] && Number.isFinite(saved[id].x) && Number.isFinite(saved[id].y);
  const occupied = nodes.filter(n => valid(n.id)).map(n => ({ ...saved[n.id], ...nodeSize(n) }));
  return layout(nodes, edges).map(n => {
    if (valid(n.id)) return { ...n, position: { ...saved[n.id] } };
    const size = nodeSize(n),
      p = { ...n.position };
    let collisions;
    do {
      collisions = occupied.filter(
        r => p.x < r.x + r.w + GAP && p.x + size.w + GAP > r.x && p.y < r.y + r.h + GAP && p.y + size.h + GAP > r.y
      );
      if (collisions.length) p.y = Math.max(...collisions.map(r => r.y + r.h + GAP));
    } while (collisions.length);
    occupied.push({ ...p, ...size });
    return { ...n, position: p };
  });
}
