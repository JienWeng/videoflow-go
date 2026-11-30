export type ActivityStatus = 'pending' | 'running' | 'done' | 'failed' | 'skipped';
export type ActivityKind =
  | 'progress'
  | 'reasoning'
  | 'plan'
  | 'queue'
  | 'task'
  | 'tool'
  | 'terminal'
  | 'stack-trace'
  | 'test-results'
  | 'subagent'
  | 'sources'
  | 'inline-citation'
  | 'file-tree'
  | 'context';

export interface ActivityFile {
  name: string;
  path?: string;
  type: 'file' | 'folder';
  children: ActivityFile[];
}

export interface ActivityEvent {
  id?: string;
  kind: ActivityKind;
  title: string;
  status?: ActivityStatus;
  detail?: string;
  code?: string;
  items: { title: string; status?: ActivityStatus; detail?: string }[];
  sources: { title: string; url: string; description?: string }[];
  files: ActivityFile[];
  suggestions: string[];
  children: ActivityEvent[];
  usage?: { used: number; limit: number; input?: number; output?: number; reasoning?: number };
}

/** Public application telemetry only. Never pass private model reasoning to this module. */
export const ACTIVITY_LIMITS = Object.freeze({
  events: 80,
  depth: 5,
  text: 12000,
  title: 300,
  entries: 80,
  totalText: 120000
});

const kinds = new Set<string>([
  'progress',
  'reasoning',
  'plan',
  'queue',
  'task',
  'tool',
  'terminal',
  'stack-trace',
  'test-results',
  'subagent',
  'sources',
  'inline-citation',
  'file-tree',
  'context'
]);
const record = (value: unknown): value is Record<string, unknown> =>
  value !== null && typeof value === 'object' && !Array.isArray(value);
const isNonNegInt = (value: unknown): value is number => Number.isSafeInteger(value) && (value as number) >= 0;

export function normalizeActivity(input: unknown): ActivityEvent[] {
  let remaining = ACTIVITY_LIMITS.events;
  let textBudget = ACTIVITY_LIMITS.totalText;
  let fileBudget = ACTIVITY_LIMITS.entries;

  function text(value: unknown, max: number = ACTIVITY_LIMITS.text): string | undefined {
    if (typeof value !== 'string') return undefined;
    const result = value
      .slice(0, Math.min(max, textBudget))
      .replace(/[\u0000-\u0008\u000b\u000c\u000e-\u001f]/g, '')
      .trim();
    textBudget -= result.length;
    return result || undefined;
  }

  function status(value: unknown): ActivityStatus | undefined {
    return value === 'succeeded'
      ? 'done'
      : ['pending', 'running', 'done', 'failed', 'skipped'].includes(String(value))
        ? (value as ActivityStatus)
        : undefined;
  }

  function sources(input: unknown): ActivityEvent['sources'] {
    if (!Array.isArray(input)) return [];
    const seen = new Set<string>();
    return input.slice(0, ACTIVITY_LIMITS.entries).flatMap(source => {
      if (!record(source) || typeof source.url !== 'string' || source.url.length > 4096) return [];
      let url: URL;
      try {
        url = new URL(source.url);
      } catch {
        return [];
      }
      if (!['https:', 'http:'].includes(url.protocol) || url.username || url.password || seen.has(url.href)) {
        return [];
      }
      seen.add(url.href);
      return [
        {
          url: url.href,
          title: text(source.title, 300) || url.hostname,
          description: text(source.description)
        }
      ];
    });
  }

  function files(input: unknown, depth = 0): ActivityFile[] {
    if (!Array.isArray(input) || depth >= ACTIVITY_LIMITS.depth) return [];
    return input.slice(0, ACTIVITY_LIMITS.entries).flatMap(node => {
      if (fileBudget <= 0 || !record(node) || !['file', 'folder'].includes(String(node.type))) return [];
      const name = text(node.name, 300);
      if (!name) return [];
      fileBudget--;
      const kind = node.type as 'file' | 'folder';
      return [
        {
          name,
          path: text(node.path, 1000),
          type: kind,
          children: kind === 'folder' ? files(node.children, depth + 1) : []
        }
      ];
    });
  }

  function events(input: unknown, depth = 0): ActivityEvent[] {
    if (!Array.isArray(input) || depth >= ACTIVITY_LIMITS.depth) return [];
    return input.slice(0, ACTIVITY_LIMITS.events).flatMap(event => {
      if (remaining <= 0 || !record(event) || typeof event.kind !== 'string' || !kinds.has(event.kind)) return [];
      const title = text(event.title, ACTIVITY_LIMITS.title);
      if (!title) return [];
      remaining--;
      const result: ActivityEvent = {
        id: text(event.id, 200),
        kind: event.kind as ActivityKind,
        title,
        status: status(event.status),
        detail: text(event.detail),
        code: text(event.code),
        items: [],
        sources: sources(event.sources),
        files: files(event.files),
        suggestions: [],
        children: []
      };
      if (Array.isArray(event.items)) {
        result.items = event.items.slice(0, ACTIVITY_LIMITS.entries).flatMap(item => {
          if (!record(item)) return [];
          const itemTitle = text(item.title, 300);
          return itemTitle ? [{ title: itemTitle, status: status(item.status), detail: text(item.detail) }] : [];
        });
      }
      if (Array.isArray(event.suggestions)) {
        result.suggestions = event.suggestions.slice(0, 20).flatMap(value => {
          const s = text(value, 2000);
          return s ? [s] : [];
        });
      }
      if (event.kind === 'context') {
        const usage = event.usage;
        if (!record(usage) || !isNonNegInt(usage.used) || !isNonNegInt(usage.limit) || usage.limit === 0) return [];
        result.usage = { used: usage.used, limit: usage.limit };
        for (const field of ['input', 'output', 'reasoning'] as const) {
          if (isNonNegInt(usage[field])) result.usage[field] = usage[field];
        }
      }
      result.children = events(event.children, depth + 1);
      return [result];
    });
  }

  return events(input);
}
