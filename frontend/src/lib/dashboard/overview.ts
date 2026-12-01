import { sessionState, type AIHealth, type SessionStatus } from '../director/session-state.ts';

export type OverviewItem = {
  id: string;
  label: string;
  detail: string;
  href: string;
  action: string;
  urgent: boolean;
};
export type OverviewAction = { id: string; label: string; detail: string; href: string };
export type RecentItem = {
  id: string;
  title: string;
  kind: string;
  href: string;
  status: string;
  time: number;
  date: string;
};

interface DatedRecord {
  id: string;
  status?: string;
  updated_at?: string;
  created_at?: string;
  kind?: string;
  scene_id?: string | null;
  shot_id?: string | null;
  type?: string;
  name?: string;
  title?: string;
  revision?: string;
  duration?: number;
  selected?: boolean;
  engine?: string;
  native_id?: string;
}

const timestamp = (item: { updated_at?: string; created_at?: string }): number => {
  const updated = Date.parse(item.updated_at ?? '');
  return Number.isFinite(updated) ? updated : Date.parse(item.created_at ?? '');
};

const unique = <T extends { id: string }>(items: T[]): T[] => [...new Map(items.map(item => [item.id, item])).values()];

const statusLabel = (value?: string): string =>
  (
    {
      pending: 'Queued',
      running: 'In progress',
      succeeded: 'Completed',
      failed: 'Failed',
      reconciliation_required: 'Review needed'
    } as Record<string, string>
  )[value ?? ''] ?? 'Saved';

const kindLabel = (value?: string): string =>
  (
    {
      video_generation: 'Story generation',
      insert_scenes: 'Add scenes',
      asset_tweak: 'Tweak image',
      character_references: 'Character pictures',
      storyboard: 'Storyboard images',
      assets: 'Asset generation',
      shots: 'Shot planning',
      caption: 'Captions',
      style_ingest: 'Project style'
    } as Record<string, string>
  )[value ?? ''] ?? String(value || 'Project task').replaceAll('_', ' ');

const operationHref = (op: DatedRecord): string =>
  op.kind === 'video_generation'
    ? `/?view=story&new_story=1&op_id=${encodeURIComponent(op.id)}`
    : op.scene_id
      ? `/?view=story&scene_id=${encodeURIComponent(op.scene_id)}`
      : ['assets', 'asset_tweak', 'style_ingest'].includes(op.kind ?? '')
        ? '/library?tab=media'
        : op.kind === 'character_references'
          ? '/library?tab=characters'
          : op.kind === 'caption'
            ? '/render'
            : '/?view=story';

export function makeOverview(
  snapshot: {
    compositions?: { revision: string; duration: number; created_at?: string }[] | null;
    graph: { nodes?: { id: string; type: string; label?: string; data?: { video_path?: unknown } }[] } | null;
    assets: DatedRecord[];
    ops: DatedRecord[];
    jobs: DatedRecord[];
    sessions: (DatedRecord & SessionStatus)[] | null;
    aiHealth: AIHealth | null;
    appHealth: { missing_keys?: unknown[] } | null;
  },
  now = Date.now()
): {
  metrics: { scenes: number; characters: number; assets: number; videos: number };
  storyEmpty: boolean;
  primary: OverviewAction;
  attention: OverviewItem[];
  recent: RecentItem[];
  runningCount: number;
} {
  if (
    !Array.isArray(snapshot.graph?.nodes) ||
    !Array.isArray(snapshot.assets) ||
    !Array.isArray(snapshot.ops) ||
    !Array.isArray(snapshot.jobs)
  ) {
    throw new Error('Project data is incomplete. Refresh to try again.');
  }
  const nodes = snapshot.graph.nodes;
  const assets = unique(snapshot.assets);
  const ops = unique(snapshot.ops);
  const jobs = unique(snapshot.jobs);
  const sessions = snapshot.sessions ?? [];
  const selected = sessions.find(item => item.selected);
  const state = sessionState(selected, snapshot.aiHealth);
  const nodeByID = new Map(nodes.map(node => [node.id, node]));
  const metrics = {
    scenes: nodes.filter(node => node.type === 'scene').length,
    characters: nodes.filter(node => node.type === 'character').length,
    assets: assets.length,
    videos: nodes.filter(node => node.type === 'output' && node.data?.video_path).length
  };
  const storyEmpty = metrics.scenes === 0 && metrics.videos === 0;
  const attention: OverviewItem[] = [];
  const issue = (id: string, label: string, detail: string, href: string, action: string, urgent = false) => ({
    id,
    label,
    detail,
    href,
    action,
    urgent
  });
  const uncertainJobs = jobs.filter(job => job.status === 'reconciliation_required');
  const uncertainOps = ops.filter(op => op.status === 'reconciliation_required');
  if (uncertainJobs.length) {
    const jobScene = uncertainJobs.length === 1 ? uncertainJobs[0].scene_id : null;
    attention.push(
      issue(
        'uncertain-renders',
        'Review an unfinished render request',
        'Check existing provider work before starting another render.',
        jobScene ? `/render?scene_id=${encodeURIComponent(jobScene)}` : '/render',
        'Review renders',
        true
      )
    );
  }
  if (uncertainOps.length) {
    attention.push(
      issue(
        'uncertain-requests',
        'Review an interrupted generation request',
        'Open the saved workflow and review its status before starting again.',
        operationHref(uncertainOps[0]),
        'Review request',
        true
      )
    );
  }
  const target = (job: DatedRecord) =>
    job.shot_id ? `shot:${job.shot_id}` : job.scene_id ? `scene:${job.scene_id}` : null;
  const failed = jobs.filter(
    job =>
      job.status === 'failed' &&
      now - timestamp(job) >= 0 &&
      now - timestamp(job) < 86400000 &&
      !jobs.some(
        later =>
          later.status === 'succeeded' &&
          target(job) &&
          target(later) === target(job) &&
          timestamp(later) > timestamp(job)
      )
  );
  if (failed.length) {
    const failScene = failed.length === 1 ? failed[0].scene_id : null;
    attention.push(
      issue(
        'failed-renders',
        `${failed.length} ${failed.length === 1 ? 'render failed' : 'renders failed'} in the last 24 hours`,
        'Open the saved error and review the request before running again.',
        failScene ? `/render?scene_id=${encodeURIComponent(failScene)}` : '/render',
        'View renders',
        true
      )
    );
  }

  if (!snapshot.aiHealth || snapshot.sessions === null) {
    attention.push(
      issue(
        'ai-unknown',
        'AI setup status is unavailable',
        'Check your session setup before planning a story.',
        '/settings#ai',
        'Check AI setup'
      )
    );
  } else if (!selected || state.needsSetup) {
    attention.push(
      issue(
        'ai-setup',
        selected ? 'Your AI assistant needs setup' : 'Choose an AI session',
        selected ? state.help : 'Choose Codex, Claude Code or Gemini (AGY) for this project.',
        '/settings#ai',
        selected ? 'Set up AI' : 'Choose AI session'
      )
    );
  }
  if (!snapshot.appHealth) {
    attention.push(
      issue(
        'media-unknown',
        'Media setup status is unavailable',
        'Check provider settings before generating images or video.',
        '/settings#providers',
        'Check media setup'
      )
    );
  } else if (snapshot.appHealth.missing_keys?.length) {
    attention.push(
      issue(
        'media-setup',
        'Provider credentials need setup',
        'Add the required provider keys before generating media.',
        '/settings#providers',
        'Set up providers'
      )
    );
  }

  let primary: OverviewAction;
  const blocker = attention.find(item => item.urgent);
  const activeJob = jobs.find(job => ['running', 'pending'].includes(job.status ?? ''));
  const activeOp = ops.find(op => ['running', 'pending'].includes(op.status ?? ''));
  if (blocker) primary = { id: blocker.id, label: blocker.action, href: blocker.href, detail: blocker.detail };
  else if (activeJob || activeOp) {
    primary = {
      id: 'progress',
      label: 'View progress',
      href: activeJob
        ? activeJob.scene_id
          ? `/render?scene_id=${encodeURIComponent(activeJob.scene_id)}`
          : '/render'
        : operationHref(activeOp!),
      detail: 'Your project has work in progress. You can check its current status.'
    };
  } else if (selected?.status === 'running') {
    primary = {
      id: 'session-progress',
      label: 'View AI session',
      href: '/?view=studio',
      detail: 'Your assistant is working on a request.'
    };
  } else if (storyEmpty && attention.length) {
    const next = attention[0];
    primary = { id: next.id, label: next.action, href: next.href, detail: next.detail };
  } else {
    primary = storyEmpty
      ? {
          id: 'new-story',
          label: 'Create a story',
          href: '/?view=story&new_story=1',
          detail: 'Describe an idea, review the storyboard, then choose what to render.'
        }
      : {
          id: 'studio',
          label: 'Continue in Studio',
          href: '/?view=studio',
          detail: 'Open your canvas and chat to keep shaping this project.'
        };
  }

  const recent: RecentItem[] = [];
  const addRecent = (
    source: string,
    item: { id: string; updated_at?: string; created_at?: string; status?: string },
    title: string,
    kind: string,
    href: string,
    status = statusLabel(item.status)
  ) => {
    const time = timestamp(item);
    if (!Number.isFinite(time)) return;
    recent.push({ id: `${source}:${item.id}`, title, kind, href, status, time, date: new Date(time).toISOString() });
  };
  for (const job of jobs) {
    const scene = job.scene_id ? nodeByID.get(job.scene_id)?.label : undefined;
    addRecent(
      'job',
      job,
      scene ? `Render · ${scene}` : 'Video render',
      'Render',
      job.scene_id ? `/render?scene_id=${encodeURIComponent(job.scene_id)}` : '/render'
    );
  }
  for (const op of ops) addRecent('op', op, kindLabel(op.kind), 'Project task', operationHref(op));
  for (const asset of assets.filter(item => item.type !== 'output_video')) {
    addRecent('asset', asset, asset.name || 'Untitled asset', 'Asset', '/library?tab=media', 'Saved');
  }
  for (const session of sessions) {
    addRecent(
      'session',
      session,
      session.title || 'Untitled session',
      'AI session',
      '/?view=studio',
      sessionState(session, snapshot.aiHealth).label
    );
  }
  for (const edit of Array.isArray(snapshot.compositions) ? snapshot.compositions : []) {
    addRecent(
      'composition',
      { id: edit.revision, created_at: edit.created_at },
      `Saved composition · ${edit.duration}s`,
      'Composition',
      `/?view=edit&revision=${encodeURIComponent(edit.revision)}`,
      'Saved'
    );
  }
  recent.sort((a, b) => b.time - a.time || a.id.localeCompare(b.id));
  return {
    metrics,
    storyEmpty,
    primary,
    attention,
    recent: recent.slice(0, 5),
    runningCount: [...jobs, ...ops].filter(item => ['running', 'pending'].includes(item.status ?? '')).length
  };
}
