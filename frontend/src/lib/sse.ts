import { API_BASE } from './api.ts';

/** Any event from /events: render-job events carry job_id, background-op events carry op_id. */
export type StreamEvent = {
  type?: string;
  job_id?: string;
  op_id?: string;
  kind?: string;
  status?: string;
  stage?: string;
  phase?: string;
  step?: number;
  total_steps?: number;
  scene_id?: string;
  output_id?: string;
  revision?: string;
  open_revision?: string;
  decision?: string;
  error?: string;
};
export type JobEvent = StreamEvent;

type Subscriber = {
  onEvent: (e: StreamEvent) => void;
  onFallback?: () => void;
};

const listeners = new Set<Subscriber>();
let es: EventSource | null = null;
let reconnectTimer: ReturnType<typeof setTimeout> | null = null;
let pollTimer: ReturnType<typeof setInterval> | null = null;
let retries = 0;

function stopFallbackPolling() {
  if (pollTimer) {
    clearInterval(pollTimer);
    pollTimer = null;
  }
}

function startFallbackPolling() {
  if (pollTimer) return;
  pollTimer = setInterval(() => {
    for (const sub of [...listeners]) {
      try {
        sub.onFallback?.();
      } catch {
        /* isolate subscriber errors */
      }
    }
  }, 5000);
}

function connect() {
  if (listeners.size === 0 || es) return;
  if (reconnectTimer) {
    clearTimeout(reconnectTimer);
    reconnectTimer = null;
  }
  const ES = globalThis.EventSource;
  if (!ES) {
    startFallbackPolling();
    return;
  }
  es = new ES(`${API_BASE}/events`);
  es.onmessage = (ev) => {
    retries = 0;
    stopFallbackPolling();
    let parsed: StreamEvent;
    try {
      parsed = JSON.parse(ev.data) as StreamEvent;
    } catch {
      return;
    }
    for (const sub of [...listeners]) {
      try {
        sub.onEvent(parsed);
      } catch {
        /* isolate subscriber errors */
      }
    }
  };
  es.onerror = () => {
    es?.close();
    es = null;
    if (listeners.size === 0) return;
    if (++retries > 3) {
      startFallbackPolling();
    } else if (!reconnectTimer) {
      reconnectTimer = setTimeout(() => {
        reconnectTimer = null;
        connect();
      }, 1000 * retries);
    }
  };
}

function teardownIfUnused() {
  if (listeners.size > 0) return;
  es?.close();
  es = null;
  if (reconnectTimer) {
    clearTimeout(reconnectTimer);
    reconnectTimer = null;
  }
  stopFallbackPolling();
  retries = 0;
}

/**
 * Subscribe to the shared multiplexed /events stream. Falls back to polling
 * via onFallback after repeated EventSource failures.
 */
export function subscribeJobs(onEvent: (e: StreamEvent) => void, onFallback?: () => void): () => void {
  const entry: Subscriber = { onEvent, onFallback };
  listeners.add(entry);
  connect();
  return () => {
    listeners.delete(entry);
    teardownIfUnused();
  };
}
