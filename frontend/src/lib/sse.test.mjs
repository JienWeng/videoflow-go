import assert from 'node:assert/strict';
import test from 'node:test';
import { setScopedProjectId } from './api.ts';
import { subscribeJobs } from './sse.ts';

class FakeEventSource {
  static instances = [];
  onmessage = null;
  onerror = null;
  closed = false;
  url;
  constructor(url) {
    this.url = url;
    FakeEventSource.instances.push(this);
  }
  close() {
    this.closed = true;
  }
  emit(data) {
    this.onmessage?.({ data: JSON.stringify(data) });
  }
  fail() {
    this.onerror?.(new Event('error'));
  }
}

test('subscribeJobs multiplexes onto one singleton EventSource and delivers rapid events losslessly', () => {
  const prevES = globalThis.EventSource;
  FakeEventSource.instances = [];
  globalThis.EventSource = FakeEventSource;
  try {
    const aEvents = [];
    const bEvents = [];
    const unsubA = subscribeJobs((e) => aEvents.push(e));
    const unsubB = subscribeJobs((e) => bEvents.push(e));

    assert.equal(FakeEventSource.instances.length, 1);
    const sock = FakeEventSource.instances[0];
    assert.equal(sock.closed, false);

    // Burst of 3 distinct events back-to-back must all be delivered immediately without dropping.
    sock.emit({ type: 'job_updated', job_id: 'job_1', status: 'running' });
    sock.emit({ type: 'ai_edit_proposed', revision: 'rev_2' });
    sock.emit({ type: 'op_done', op_id: 'op_3', status: 'succeeded' });

    assert.equal(aEvents.length, 3);
    assert.equal(bEvents.length, 3);
    assert.deepEqual(
      aEvents.map((e) => e.type),
      ['job_updated', 'ai_edit_proposed', 'op_done']
    );

    unsubA();
    assert.equal(sock.closed, false, 'singleton stays open while subscriber B remains');

    unsubB();
    assert.equal(sock.closed, true, 'singleton closes when last subscriber leaves');

    const unsubC = subscribeJobs(() => {});
    assert.equal(FakeEventSource.instances.length, 2, 're-subscribing opens a fresh EventSource');
    unsubC();
  } finally {
    globalThis.EventSource = prevES;
  }
});

test('subscribeJobs triggers fallback polling after repeated failures and recovers on message', () => {
  const prevES = globalThis.EventSource;
  const prevSetTimeout = globalThis.setTimeout;
  const prevSetInterval = globalThis.setInterval;
  const prevClearInterval = globalThis.clearInterval;
  FakeEventSource.instances = [];
  globalThis.EventSource = FakeEventSource;

  const scheduledTimeouts = [];
  let intervalCb = null;
  let clearedInterval = false;
  globalThis.setTimeout = (fn) => {
    scheduledTimeouts.push(fn);
    return scheduledTimeouts.length;
  };
  globalThis.setInterval = (fn) => {
    intervalCb = fn;
    return 99;
  };
  globalThis.clearInterval = () => {
    clearedInterval = true;
    intervalCb = null;
  };

  try {
    let fallbacks = 0;
    const unsub = subscribeJobs(() => {}, () => fallbacks++);
    for (let i = 0; i < 4; i++) {
      FakeEventSource.instances.at(-1).fail();
      if (scheduledTimeouts.length) scheduledTimeouts.shift()();
    }
    assert.ok(intervalCb, 'expected fallback interval to start after >3 errors');
    intervalCb();
    assert.equal(fallbacks, 1);

    // New subscriber reconnects cleanly and clears fallback polling upon receiving an event.
    const unsubReconnect = subscribeJobs(() => {});
    const nextSock = FakeEventSource.instances.at(-1);
    assert.ok(nextSock && !nextSock.closed, 'expected new EventSource on reconnect');
    nextSock.emit({ type: 'job_updated', job_id: 'job_9' });
    assert.equal(clearedInterval, true, 'expected fallback polling cleared after recovery');
    unsub();
    unsubReconnect();
  } finally {
    globalThis.EventSource = prevES;
    globalThis.setTimeout = prevSetTimeout;
    globalThis.setInterval = prevSetInterval;
    globalThis.clearInterval = prevClearInterval;
  }
});

test('subscribeJobs appends project_id query parameter when scoped project is set', () => {
  const prevES = globalThis.EventSource;
  FakeEventSource.instances = [];
  globalThis.EventSource = FakeEventSource;
  try {
    setScopedProjectId('proj_sse_9');
    const unsub = subscribeJobs(() => {});
    assert.equal(FakeEventSource.instances.length, 1);
    assert.match(FakeEventSource.instances[0].url, /\/events\?project_id=proj_sse_9$/);
    unsub();
  } finally {
    setScopedProjectId(null);
    globalThis.EventSource = prevES;
  }
});
