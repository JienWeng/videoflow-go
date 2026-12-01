import assert from 'node:assert/strict';
import test from 'node:test';
import { layout, nodeSize, computeLayoutBands, findSharedAssetIds } from './layout.ts';
test('orphan image rows reserve their card height plus spacing', () => {
  const nodes = Array.from({ length: 12 }, (_, i) => ({
    id: 'image-' + i,
    type: 'entity',
    position: { x: 0, y: 0 },
    data: { kind: 'asset', label: 'Reference ' + i, file_path: 'reference.png' }
  }));
  const placed = layout(nodes, []);
  const first = placed.find(n => n.id === 'image-0'),
    next = placed.find(n => n.id === 'image-6');
  assert(next.position.y - first.position.y >= nodeSize(first).h + 24, 'Reference image rows overlap');
});

test('character reference cards reserve preview and action height', () => {
  const nodes = Array.from({ length: 12 }, (_, i) => ({
    id: 'character-' + i,
    type: 'entity',
    position: { x: 0, y: 0 },
    data: { kind: 'character', label: 'Character ' + i, reference_preview_path: 'reference.png' }
  }));
  const placed = layout(nodes, []),
    first = placed.find(n => n.id === 'character-0'),
    next = placed.find(n => n.id === 'character-6');
  assert(nodeSize(first).h >= 180, 'Character controls/preview not reserved');
  assert(next.position.y - first.position.y >= nodeSize(first).h + 24, 'Character reference rows overlap');
});

test('story stages and character references use separate ordered bands', () => {
  const node = (id, kind, data = {}) => ({ id, type: 'entity', position: { x: 0, y: 0 }, data: { kind, label: id, ...data } });
  const nodes = [
    node('scene', 'scene', { scene_order: 1 }),
    node('last', 'shot', { shot_order: 3 }),
    node('first', 'shot', { shot_order: 1 }),
    node('middle', 'shot', { shot_order: 2 }),
    node('Pip', 'character', { reference_preview_path: 'pip.png', reference_asset_ids_json: ['ref'] }),
    node('ref', 'asset', { file_path: 'pip.png' }),
    node('board', 'asset', { file_path: 'board.png' })
  ];
  const edges = [...['last', 'first', 'middle', 'Pip', 'board'].map(target => ({ source: 'scene', target })), { source: 'Pip', target: 'ref' }];
  const placed = layout(nodes, edges),
    p = Object.fromEntries(placed.map(n => [n.id, n.position]));
  assert(p.first.y < p.middle.y && p.middle.y < p.last.y, 'shots must follow shot_order');
  assert.equal(p.first.x, p.last.x);
  assert(p.Pip.y > p.last.y + nodeSize(nodes[1]).h);
  assert.equal(p.Pip.y, p.ref.y);
  assert(p.ref.x > p.Pip.x);
  assert(p.board.x > p.first.x);
  const shuffled = layout(nodes.slice().reverse(), edges.slice().reverse());
  assert.deepEqual(Object.fromEntries(shuffled.map(n => [n.id, n.position])), p);
});

test('fresh cards avoid pinned and other fresh cards using full card heights', async () => {
  const { layoutFresh } = await import('./layout.ts');
  const nodes = Array.from({ length: 5 }, (_, i) => ({
    id: String(i),
    type: 'entity',
    position: { x: 0, y: 0 },
    data: { kind: 'character', label: String(i), reference_preview_path: 'ref.png' }
  }));
  const saved = { '0': { x: 0, y: 250 } },
    placed = layoutFresh(nodes, [], saved);
  assert.deepEqual(placed[0].position, saved['0']);
  for (let i = 0; i < placed.length; i++)
    for (let j = i + 1; j < placed.length; j++) {
      const a = placed[i],
        b = placed[j],
        as = nodeSize(a),
        bs = nodeSize(b);
      assert(
        !(a.position.x < b.position.x + bs.w && a.position.x + as.w > b.position.x && a.position.y < b.position.y + bs.h && a.position.y + as.h > b.position.y),
        'cards overlap'
      );
    }
});

test('render and output descendants remain in their scene stage columns', () => {
  const nodes = [
    ['s', 'scene', { scene_order: 1 }],
    ['t', 'shot', { scene_id: 's', shot_order: 1 }],
    ['r', 'render_job', {}],
    ['o', 'output', {}]
  ].map(([id, kind, data]) => ({ id, type: 'entity', position: { x: 0, y: 0 }, data: { kind, ...data } }));
  const p = Object.fromEntries(layout(nodes, [{ source: 's', target: 't' }, { source: 't', target: 'r' }, { source: 'r', target: 'o' }]).map(n => [n.id, n.position]));
  assert(p.s.x < p.t.x && p.t.x < p.r.x && p.r.x < p.o.x);
  assert.equal(p.s.y, p.o.y);
});

test('scenes group by episode in scene_order with episode final_video centered in column 5', () => {
  const mk = (id, kind, data = {}) => ({ id, type: 'entity', position: { x: 0, y: 0 }, data: { kind, label: id, ...data } });
  const nodes = [
    mk('ep2_s1', 'scene', { script_id: 'sc2', episode_number: 2, episode_title: 'Part Two', scene_order: 1 }),
    mk('ep1_s2', 'scene', { script_id: 'sc1', episode_number: 1, episode_title: 'Part One', scene_order: 2 }),
    mk('ep1_s1', 'scene', { script_id: 'sc1', episode_number: 1, episode_title: 'Part One', scene_order: 1 }),
    mk('ep1_out1', 'output', { scene_id: 'ep1_s1' }),
    mk('ep1_out2', 'output', { scene_id: 'ep1_s2' }),
    mk('ep1_final', 'final_video', { script_id: 'sc1', episode_number: 1, episode_title: 'Part One' }),
    mk('ep2_final', 'final_video', { script_id: 'sc2', episode_number: 2, episode_title: 'Part Two' })
  ];
  const edges = [
    { source: 'ep1_s1', target: 'ep1_out1' },
    { source: 'ep1_s2', target: 'ep1_out2' },
    { source: 'ep1_out1', target: 'ep1_final' },
    { source: 'ep1_out2', target: 'ep1_final' }
  ];
  const p = Object.fromEntries(layout(nodes, edges).map(n => [n.id, n.position]));
  assert(p.ep1_s1.y < p.ep1_s2.y, 'ep1 scene 1 should be above ep1 scene 2');
  assert(p.ep1_s2.y < p.ep2_s1.y, 'episode 1 scenes must come above episode 2 scenes');
  assert.equal(p.ep1_final.x, 5 * 290, 'final_video belongs in column 5');
  assert(p.ep1_final.y >= p.ep1_s1.y && p.ep1_final.y <= p.ep1_s2.y, 'ep1 final_video centers beside ep1 scenes');
  assert(p.ep2_final.y >= p.ep2_s1.y, 'ep2 final_video sits in ep2 band');
});

test('shared assets used by multiple scenes move out of single scene rows into shared band', () => {
  const mk = (id, kind, data = {}) => ({ id, type: 'entity', position: { x: 0, y: 0 }, data: { kind, label: id, ...data } });
  const nodes = [
    mk('s1', 'scene', { scene_order: 1 }),
    mk('s2', 'scene', { scene_order: 2 }),
    mk('park_tree', 'asset', { file_path: 'tree.png' }),
    mk('s1_board', 'asset', { scene_id: 's1', file_path: 's1.png' })
  ];
  const edges = [
    { source: 's1', target: 'park_tree', data: { rel: 'uses' } },
    { source: 's2', target: 'park_tree', data: { rel: 'uses' } },
    { source: 's1', target: 's1_board', data: { rel: 'storyboard' } }
  ];
  const shared = findSharedAssetIds(nodes, edges);
  assert(shared.has('park_tree'), 'asset touched by 2 scenes must be classified as shared');
  assert(!shared.has('s1_board'), 'single-scene storyboard stays scene-owned');

  const p = Object.fromEntries(layout(nodes, edges).map(n => [n.id, n.position]));
  assert.equal(p.s1_board.y, p.s1.y, 'single-scene storyboard stays in scene row');
  assert(p.park_tree.y > p.s2.y, 'shared tree sits in shared band below scenes');
});

test('computeLayoutBands wraps episode, cast, shared and unlinked groups cleanly', () => {
  const mk = (id, kind, data = {}) => ({ id, type: 'entity', position: { x: 0, y: 0 }, data: { kind, label: id, ...data } });
  const nodes = [
    mk('s1', 'scene', { script_id: 'sc1', episode_number: 1, episode_title: 'Lost Ball', scene_order: 1 }),
    mk('s2', 'scene', { script_id: 'sc1', episode_number: 1, episode_title: 'Lost Ball', scene_order: 2 }),
    mk('hero', 'character', { reference_preview_path: 'hero.png', reference_asset_ids_json: ['hero_ref'] }),
    mk('hero_ref', 'asset', { file_path: 'hero.png' }),
    mk('shared_park', 'asset', { file_path: 'park.png' }),
    mk('orphan_note', 'asset', { file_path: 'extra.png' })
  ];
  const edges = [
    { source: 's1', target: 'hero', data: { rel: 'casts' } },
    { source: 'hero', target: 'hero_ref', data: { rel: 'reference' } },
    { source: 's1', target: 'shared_park', data: { rel: 'uses' } },
    { source: 's2', target: 'shared_park', data: { rel: 'uses' } }
  ];
  const placed = layout(nodes, edges);
  const bands = computeLayoutBands(placed, edges);
  assert.deepEqual(
    bands.map(b => b.kind),
    ['episode', 'cast', 'shared', 'unlinked']
  );
  assert.equal(bands[0].title, 'Episode 1 · Lost Ball');
  assert.equal(bands[0].showColumns, true);
  assert(bands[0].y + bands[0].height < bands[1].y || bands[0].y < bands[1].y);
  assert(bands[1].y < bands[2].y && bands[2].y < bands[3].y);
});
