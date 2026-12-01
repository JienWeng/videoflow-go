import assert from 'node:assert/strict';
import test from 'node:test';
import { makeOverview } from './overview.ts';

const now = Date.parse('2026-11-12T10:00:00Z');
const snapshot = (extra = {}) => ({
  graph: { nodes: [], edges: [] }, assets: [], ops: [], jobs: [], sessions: [],
  aiHealth: { all_text_local: true, engines: [{ engine: 'codex', installed: true }] },
  appHealth: { missing_keys: [] }, ...extra
});
const session = { id: 'session', title: 'Story', engine: 'codex', status: 'ready', selected: true };

test('counts saved project records and actual outputs, not successful job totals', () => {
  const model = makeOverview(snapshot({
    graph: { nodes: [{ type: 'scene' }, { type: 'character' }, { type: 'output', data: { video_path: 'storage/clip.mp4' } }, { type: 'output' }] },
    assets: [{ id: 'a' }], jobs: [{ id: 'j', status: 'succeeded' }, { id: 'j2', status: 'succeeded' }]
  }), now);
  assert.deepEqual(model.metrics, { scenes: 1, characters: 1, assets: 1, videos: 1 });
  assert.equal(model.storyEmpty, false);
});
test('empty story with saved characters still gets a first action', () => {
  const model = makeOverview(snapshot({ graph: { nodes: [{ type: 'character' }] } }), now);
  assert.equal(model.storyEmpty, true);
  assert.equal(model.primary.href, '/settings#ai');
});
test('missing engine and missing credentials are not described as ready', () => {
  const model = makeOverview(snapshot({ sessions: [session], aiHealth: { engines: [{ engine: 'codex', installed: false }] }, appHealth: { missing_keys: ['FAL_KEY'] } }), now);
  assert.equal(model.primary.label, 'Set up AI');
  assert(model.attention.some(item => item.id === 'media-setup'));
});
test('unknown optional setup status is different from missing setup', () => {
  const model = makeOverview(snapshot({ sessions: null, aiHealth: null, appHealth: null }), now);
  assert.equal(model.primary.label, 'Check AI setup');
  assert(model.attention.some(item => item.id === 'ai-unknown'));
  assert.equal(model.attention.some(item => item.id === 'ai-setup'), false);
});
test('recent activity is sorted and deduplicated without inventing timestamps', () => {
  const job = { id: 'j', status: 'running', created_at: '2026-11-12T09:50:00Z' };
  const model = makeOverview(snapshot({ jobs: [job, job], ops: [{ id: 'op', kind: 'video_generation', status: 'succeeded', created_at: '2026-11-12T09:30:00Z' }], assets: [{ id: 'a', name: 'Photo', created_at: 'invalid' }] }), now);
  assert.deepEqual(model.recent.map(item => item.id), ['job:j', 'op:op']);
  assert.equal(model.runningCount, 1);
});
test('uncertain work has recovery links while pending images do not demand approval', () => {
  const model = makeOverview(snapshot({ jobs: [{ id: 'j', status: 'reconciliation_required' }], assets: [{ id: 'a', metadata_json: { consistency_review: 'pending' } }] }), now);
  assert.equal(model.primary.href, '/render');
  assert(!model.attention.some(item => item.id === 'reference-review'));
  assert.equal(model.attention.some(item => /retry|resubmit/i.test(item.label)), false);
});
test('old failures and failures followed by successful renders do not create alert fatigue', () => {
  const model = makeOverview(snapshot({ jobs: [
    { id: 'old', status: 'failed', created_at: '2026-10-01T00:00:00Z' },
    { id: 'failed', scene_id: 'scene', status: 'failed', created_at: '2026-11-12T08:00:00Z' },
    { id: 'success', scene_id: 'scene', status: 'succeeded', created_at: '2026-11-12T09:00:00Z' }
  ] }), now);
  assert.equal(model.attention.some(item => item.id === 'failed-renders'), false);
});
test('configured empty project can create a story; a populated project resumes Studio', () => {
  assert.equal(makeOverview(snapshot({ sessions: [session] }), now).primary.href, '/?view=story&new_story=1');
  assert.equal(makeOverview(snapshot({ sessions: [session], graph: { nodes: [{ type: 'scene' }] } }), now).primary.href, '/?view=studio');
});
test('interrupted story generation links to its saved workflow', () => {
  const model = makeOverview(snapshot({ ops: [{ id: 'op', kind: 'video_generation', status: 'reconciliation_required' }] }), now);
  assert.equal(model.primary.href, '/?view=story&new_story=1&op_id=op');
});
test('an older running story opens its own progress instead of the newest story', () => {
  const model = makeOverview(snapshot({ ops: [{ id: 'running-story', kind: 'video_generation', status: 'running' }] }), now);
  assert.equal(model.primary.href, '/?view=story&new_story=1&op_id=running-story');
});
test('missing required graph data fails instead of showing false zero totals', () => {
  assert.throws(() => makeOverview(snapshot({ graph: null }), now), /project data/i);
});

test('saved composition revisions appear in recent work with exact reopen links', () => {
 const snapshot={graph:{nodes:[]},assets:[],ops:[],jobs:[],sessions:[],aiHealth:{engines:[]},appHealth:{missing_keys:[]},compositions:[{revision:'saved-revision',created_at:'2026-11-12T09:00:00Z',duration:4}]};
 const overview=makeOverview(snapshot);
 assert.equal(overview.recent[0].kind,'Composition');
 assert.equal(overview.recent[0].href,'/?view=edit&revision=saved-revision');
});

test('render attention and recent links scope to a single scene_id or fall back to /render', () => {
  const singleUncertain = makeOverview(snapshot({
    jobs: [{ id: 'j1', scene_id: 'sc-1', status: 'reconciliation_required', created_at: '2026-11-12T09:50:00Z' }]
  }), now);
  assert.equal(singleUncertain.primary.href, '/render?scene_id=sc-1');

  const multiUncertain = makeOverview(snapshot({
    jobs: [
      { id: 'j1', scene_id: 'sc-1', status: 'reconciliation_required', created_at: '2026-11-12T09:50:00Z' },
      { id: 'j2', scene_id: 'sc-2', status: 'reconciliation_required', created_at: '2026-11-12T09:49:00Z' }
    ]
  }), now);
  assert.equal(multiUncertain.primary.href, '/render');

  const singleFailed = makeOverview(snapshot({
    jobs: [{ id: 'jf', scene_id: 'sc-fail', status: 'failed', created_at: '2026-11-12T09:00:00Z' }]
  }), now);
  assert.equal(singleFailed.primary.href, '/render?scene_id=sc-fail');

  const multiFailed = makeOverview(snapshot({
    jobs: [
      { id: 'jf1', scene_id: 'sc-1', status: 'failed', created_at: '2026-11-12T09:00:00Z' },
      { id: 'jf2', scene_id: 'sc-2', status: 'failed', created_at: '2026-11-12T09:01:00Z' }
    ]
  }), now);
  assert.equal(multiFailed.primary.href, '/render');

  const activeRunning = makeOverview(snapshot({
    jobs: [{ id: 'jr', scene_id: 'sc-run', status: 'running', created_at: '2026-11-12T09:55:00Z' }]
  }), now);
  assert.equal(activeRunning.primary.href, '/render?scene_id=sc-run');
  assert.equal(activeRunning.recent[0].href, '/render?scene_id=sc-run');
});
