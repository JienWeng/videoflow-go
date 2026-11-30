import assert from 'node:assert/strict';
import test from 'node:test';
import { sceneStoryPositions, sortScenesByStoryOrder } from './order.ts';

test('sortScenesByStoryOrder groups scenes by script creation time and scene_order', () => {
  const scripts = [
    { id: 'sc-2', created_at: '2026-01-02T00:00:00Z' },
    { id: 'sc-1', created_at: '2026-01-01T00:00:00Z' }
  ];
  const scenes = [
    { id: 's-2b', script_id: 'sc-2', scene_order: 2, created_at: '2026-01-02T00:01:00Z', updated_at: '2026-01-05T00:00:00Z' },
    { id: 's-1b', script_id: 'sc-1', scene_order: 2, created_at: '2026-01-01T00:02:00Z', updated_at: '2026-01-01T00:02:00Z' },
    { id: 's-1a', script_id: 'sc-1', scene_order: 1, created_at: '2026-01-01T00:01:00Z', updated_at: '2026-01-03T00:00:00Z' }
  ];
  assert.deepEqual(
    sortScenesByStoryOrder(scenes, scripts, 'story').map(s => s.id),
    ['s-1a', 's-1b', 's-2b']
  );
  assert.deepEqual(
    sortScenesByStoryOrder(scenes, scripts, 'latest').map(s => s.id),
    ['s-2b', 's-1a', 's-1b']
  );
  const pos = sceneStoryPositions(scenes, scripts);
  assert.equal(pos.get('s-1a')?.order, 1);
  assert.equal(pos.get('s-2b')?.order, 10002);
});
