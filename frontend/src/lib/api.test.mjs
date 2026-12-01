import { test } from 'node:test';
import assert from 'node:assert/strict';
import { get, mediaUrl, thumbUrl } from './api.ts';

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
