import { test } from 'node:test';
import assert from 'node:assert/strict';
import {
  applyChatPlan,
  cancelRenderJob,
  deleteComposition,
  exportCompositionCaptionsUrl,
  get,
  mediaUrl,
  selectRenderOutput,
  setScopedProjectId,
  steerOp,
  thumbUrl,
  undoBatchRevision
} from './api.ts';

test('thumbUrl appends ?w= width parameter for images and videos only', () => {
  assert.equal(thumbUrl('storage/assets/asset_1.png', 160), 'http://localhost:8000/storage/assets/asset_1.png?w=160');
  assert.equal(thumbUrl('/data/storage/outputs/job-0.mp4', 320), 'http://localhost:8000/storage/outputs/job-0.mp4?w=320');
  assert.equal(thumbUrl('storage/voice/line.mp3', 320), mediaUrl('storage/voice/line.mp3'));
  assert.equal(thumbUrl(null), null);
});

test('concurrent GET requests coalesce in flight and clone results independently', async () => {
  const originalFetch = globalThis.fetch;
  let calls = 0;
  let release;
  const gate = new Promise(resolve => {
    release = resolve;
  });
  globalThis.fetch = async () => {
    calls++;
    await gate;
    return new Response(JSON.stringify([{ id: 's1', title: 'One' }]), {
      status: 200,
      headers: { 'Content-Type': 'application/json' }
    });
  };
  try {
    const p1 = get('/scenes-dedupe-test');
    const p2 = get('/scenes-dedupe-test');
    release();
    const [a, b] = await Promise.all([p1, p2]);
    assert.equal(calls, 1);
    assert.deepEqual(a, b);
    a[0].title = 'Mutated';
    assert.equal(b[0].title, 'One');

    // After settling, a new GET triggers a fresh fetch.
    await get('/scenes-dedupe-test');
    assert.equal(calls, 2);
  } finally {
    globalThis.fetch = originalFetch;
  }
});

test('get with AbortSignal bypasses inFlight coalescing and forwards signal', async () => {
  const originalFetch = globalThis.fetch;
  const seen = [];
  let release;
  const gate = new Promise(resolve => {
    release = resolve;
  });
  globalThis.fetch = async (url, init) => {
    seen.push({ url, hasSignal: !!init?.signal, signal: init?.signal });
    await gate;
    return new Response(JSON.stringify({ ok: true }), {
      status: 200,
      headers: { 'Content-Type': 'application/json' }
    });
  };
  try {
    const c1 = new AbortController();
    const pShared = get('/scenes-signal-test');
    const pAbortable = get('/scenes-signal-test', { signal: c1.signal });
    c1.abort();
    release();
    await Promise.all([pShared, pAbortable]);
    assert.equal(seen.length, 2);
    assert.equal(seen[0].hasSignal, false);
    assert.equal(seen[1].hasSignal, true);
    assert.equal(seen[1].signal, c1.signal);
    assert.equal(seen[1].signal.aborted, true);
  } finally {
    globalThis.fetch = originalFetch;
  }
});

test('Phase 4 typed API helpers hit expected methods, paths, and payloads', async () => {
  const originalFetch = globalThis.fetch;
  const calls = [];
  globalThis.fetch = async (url, init) => {
    calls.push({ url: String(url), method: init?.method ?? 'GET', body: init?.body ? JSON.parse(String(init.body)) : undefined });
    return new Response(JSON.stringify({ ok: true, applied_count: 1, reverted: 1 }), {
      status: 200,
      headers: { 'Content-Type': 'application/json' }
    });
  };
  try {
    await applyChatPlan({ label: 'edit scene', steps: [{ action: 'update_scene' }] });
    await undoBatchRevision('rev_123');
    await steerOp('op_1', { pause_after_stage: true, note: 'make hero grin' });
    await cancelRenderJob('job_9');
    await selectRenderOutput('out_2');
    await deleteComposition('rev_abc');

    assert.equal(calls[0].method, 'POST');
    assert.ok(calls[0].url.endsWith('/chat/apply-plan'));
    assert.deepEqual(calls[0].body, { label: 'edit scene', steps: [{ action: 'update_scene' }] });

    assert.ok(calls[1].url.endsWith('/revisions/undo-batch'));
    assert.deepEqual(calls[1].body, { revision_id: 'rev_123' });

    assert.ok(calls[2].url.endsWith('/ops/op_1/steer'));
    assert.deepEqual(calls[2].body, { pause_after_stage: true, note: 'make hero grin' });

    assert.ok(calls[3].url.endsWith('/render-jobs/job_9/cancel'));
    assert.ok(calls[4].url.endsWith('/outputs/out_2/select'));

    assert.equal(calls[5].method, 'DELETE');
    assert.ok(calls[5].url.endsWith('/compositions/rev_abc'));

    assert.equal(
      exportCompositionCaptionsUrl('rev_abc', 'srt', 'zh'),
      'http://localhost:8000/compositions/rev_abc/captions.srt?language=zh'
    );
  } finally {
    globalThis.fetch = originalFetch;
  }
});

test('setScopedProjectId attaches X-Project-Id header to requests', async () => {
  const originalFetch = globalThis.fetch;
  const seenHeaders = [];
  globalThis.fetch = async (_url, init) => {
    seenHeaders.push(init?.headers ?? {});
    return new Response(JSON.stringify({ ok: true }), {
      status: 200,
      headers: { 'Content-Type': 'application/json' }
    });
  };
  try {
    setScopedProjectId('proj_tab_42');
    await get('/scenes-scoped-test');
    assert.equal(seenHeaders[0]['X-Project-Id'], 'proj_tab_42');
  } finally {
    setScopedProjectId(null);
    globalThis.fetch = originalFetch;
  }
});
