export interface A2UIComponent {
  id: string;
  component: string;
  [prop: string]: any;
}

/** One A2UI surface as the client holds it. */
export interface Surface {
  id: string;
  catalogId: string;
  components: Record<string, A2UIComponent>;
  data: any;
}

export const A2UI_VERSION = '1.0' as const;
/** The actions the app sends back (internal/api/a2ui.go). */
export const REPLY_ACTION = 'videoflow.reply' as const;
export const CARD_RESULT_ACTION = 'videoflow.card_result' as const;
/** The VideoFlowAction component's id in every turn surface. */
export const CARD_ID = 'card' as const;

export class A2UIUnavailable extends Error {
  constructor(message: string) {
    super(message);
    this.name = 'A2UIUnavailable';
  }
}

export class A2UIRunError extends Error {
  code?: string;
  constructor(message: string, code?: string) {
    super(message);
    this.name = 'A2UIRunError';
    this.code = code;
  }
  get status(): number {
    const m = /^http_(\d{3})$/.exec(this.code ?? '');
    if (m) return Number(m[1]);
    return this.code === 'chat_context_invalid' ? 409 : 500;
  }
}

export function createSSEParser(onMessage: (message: any) => void): { push(text: string): void; end(): void } {
  let buffer = '';
  function dispatch(block: string) {
    const data: string[] = [];
    for (const line of block.split(/\r\n|\r|\n/)) {
      if (line.startsWith('data:')) data.push(line.slice(line.startsWith('data: ') ? 6 : 5));
    }
    if (!data.length) return;
    onMessage(JSON.parse(data.join('\n')));
  }
  return {
    push(text: string) {
      buffer += text;
      for (let end = buffer.search(/\r\n\r\n|\n\n|\r\r/); end >= 0; end = buffer.search(/\r\n\r\n|\n\n|\r\r/)) {
        const block = buffer.slice(0, end);
        buffer = buffer.slice(end + (buffer.startsWith('\r\n\r\n', end) ? 4 : 2));
        dispatch(block);
      }
    },
    end() {
      if (buffer.trim()) dispatch(buffer);
      buffer = '';
    }
  };
}

const tokens = (pointer: string): string[] =>
  pointer === '' || pointer === '/'
    ? []
    : pointer
        .replace(/^\//, '')
        .split('/')
        .map(t => t.replace(/~1/g, '/').replace(/~0/g, '~'));

export function getAt(data: any, pointer: string): any {
  let node = data;
  for (const t of tokens(pointer)) {
    if (node === null || typeof node !== 'object') return undefined;
    node = node[t];
  }
  return node;
}

export function setAt(data: any, pointer: string, value: any): any {
  const path = tokens(pointer);
  if (!path.length) return value === null ? {} : value;
  const go = (node: any, i: number): any => {
    const key = path[i];
    const base = Array.isArray(node) ? [...node] : node && typeof node === 'object' ? { ...node } : {};
    if (i === path.length - 1) {
      if (value === null && !Array.isArray(base)) delete base[key];
      else base[key] = value;
      return base;
    }
    base[key] = go(base[key], i + 1);
    return base;
  };
  return go(data, 0);
}

export function applyMessage(surfaces: Record<string, Surface>, message: any): Record<string, Surface> {
  if (!message || typeof message !== 'object') return surfaces;
  if (message.createSurface) {
    const c = message.createSurface;
    const components: Record<string, A2UIComponent> = {};
    for (const comp of c.components ?? []) components[comp.id] = comp;
    return {
      ...surfaces,
      [c.surfaceId]: { id: c.surfaceId, catalogId: c.catalogId ?? '', components, data: c.dataModel ?? {} }
    };
  }
  if (message.updateComponents) {
    const u = message.updateComponents;
    const s = surfaces[u.surfaceId];
    if (!s) return surfaces;
    const components = { ...s.components };
    for (const comp of u.components ?? []) components[comp.id] = comp;
    return { ...surfaces, [s.id]: { ...s, components } };
  }
  if (message.updateDataModel) {
    const u = message.updateDataModel;
    const s = surfaces[u.surfaceId];
    if (!s) return surfaces;
    return {
      ...surfaces,
      [s.id]: { ...s, data: setAt(s.data, u.path ?? '/', u.value === undefined ? null : u.value) }
    };
  }
  if (message.deleteSurface) {
    const { [message.deleteSurface.surfaceId]: _gone, ...rest } = surfaces;
    return rest;
  }
  return surfaces;
}

export function resolve(value: any, data: any, scope?: any): any {
  if (value && typeof value === 'object' && !Array.isArray(value) && typeof value['@path'] === 'string') {
    const path = value['@path'] as string;
    return path.startsWith('/') ? getAt(data, path) : getAt(scope ?? data, '/' + path);
  }
  return value;
}

export function childList(children: any, data: any): [string, any][] {
  if (Array.isArray(children)) return children.filter(id => typeof id === 'string').map(id => [id, undefined]);
  if (children && typeof children === 'object' && typeof children.componentId === 'string') {
    const items = getAt(data, children.path ?? '');
    if (Array.isArray(items)) return items.map(item => [children.componentId as string, item]);
  }
  return [];
}

export function actionEvent(a: {
  name: string;
  surfaceId: string;
  sourceComponentId: string;
  context?: Record<string, unknown>;
}): { version: '1.0'; action: Record<string, unknown> } {
  return {
    version: A2UI_VERSION,
    action: { ...a, timestamp: new Date().toISOString(), context: a.context ?? {} }
  };
}

export async function runA2UI({
  url,
  body,
  headers: extraHeaders,
  surfaces: initial = {},
  onUpdate,
  signal,
  fetch: fetchImpl = fetch
}: {
  url: string;
  body: object;
  headers?: Record<string, string>;
  surfaces?: Record<string, Surface>;
  onUpdate?: (surface: Surface, message: any) => void;
  signal?: AbortSignal;
  fetch?: typeof fetch;
}): Promise<{ surface: Surface; result: any }> {
  let response: Response;
  try {
    response = await fetchImpl(url, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', Accept: 'text/event-stream', ...(extraHeaders ?? {}) },
      body: JSON.stringify(body),
      signal
    });
  } catch (e) {
    if (signal?.aborted) throw e;
    throw new A2UIUnavailable(e instanceof Error ? e.message : String(e));
  }
  if (!response.ok || !response.body || !(response.headers.get('Content-Type') ?? '').startsWith('text/event-stream')) {
    throw new A2UIUnavailable(`POST ${url} answered ${response.status}`);
  }
  let surfaces = initial;
  let surfaceId: string | null = null;
  const run = () => (surfaceId ? surfaces[surfaceId]?.data?.run : undefined);
  const ended = () => run()?.status === 'finished' || run()?.status === 'error';
  const parser = createSSEParser(message => {
    if (message?.version !== A2UI_VERSION) return;
    surfaces = applyMessage(surfaces, message);
    const id = (Object.values(message).find(v => v && typeof v === 'object' && typeof (v as any).surfaceId === 'string') as any)
      ?.surfaceId as string | undefined;
    if (id && surfaces[id]) {
      surfaceId ??= id;
      if (id === surfaceId) onUpdate?.(surfaces[id], message);
    }
  });
  const reader = response.body.getReader();
  const decoder = new TextDecoder();
  try {
    for (;;) {
      const { done, value } = await reader.read();
      if (done) break;
      parser.push(decoder.decode(value, { stream: true }));
      if (ended()) break;
    }
    parser.push(decoder.decode());
    parser.end();
  } catch (e) {
    if (!surfaceId && !signal?.aborted) throw new A2UIUnavailable(e instanceof Error ? e.message : String(e));
    if (!ended()) throw e;
  } finally {
    reader.cancel().catch(() => {});
  }
  if (!surfaceId) throw new A2UIUnavailable('the request never started');
  const r = run();
  if (r?.status === 'error') throw new A2UIRunError(r.message ?? 'The assistant could not answer', r.code);
  if (r?.status !== 'finished') throw new A2UIRunError('The answer stopped before it finished. Send your message again.');
  return { surface: surfaces[surfaceId], result: r.result };
}

export function stepsActivity(steps: { name: string; label?: string; status: 'running' | 'done' }[] | undefined): {
  kind: 'plan';
  id: string;
  title: string;
  status: 'running' | 'done';
  items: { title: string; status: 'running' | 'done' }[];
}[] {
  if (!Array.isArray(steps) || !steps.length) return [];
  return [
    {
      kind: 'plan',
      id: 'turn-steps',
      title: 'Steps',
      status: steps.every(s => s.status === 'done') ? 'done' : 'running',
      items: steps.map(s => ({ title: s.label || s.name, status: s.status }))
    }
  ];
}

export function localSurface(id: string, intent: any): Surface {
  const components: Record<string, A2UIComponent> = {};
  const body: string[] = [];
  if (Array.isArray(intent?.ui) && intent.ui.length) {
    for (const c of intent.ui) components[c.id] = c;
    body.push('ui-root');
  }
  if (intent?.action && intent.action !== 'unknown') {
    components[CARD_ID] = {
      id: CARD_ID,
      component: 'VideoFlowAction',
      intent: { '@path': '/intent' },
      result: { '@path': '/result' }
    };
    body.push(CARD_ID);
  }
  components.body = { id: 'body', component: 'Column', children: body };
  return { id, catalogId: '', components, data: { intent } };
}
