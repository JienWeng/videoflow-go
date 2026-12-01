export interface SceneRenderJobInput {
  status?: string;
  scene_id?: string | null;
  shot_id?: string | null;
  request_json?: unknown;
  render_unit?: { key?: string; index?: number; count?: number };
  render_plan_id?: string;
}

/** Whole-scene versions are alternatives; every unique unit of a grouped plan must finish. */
export function completeSceneRenders(jobs: SceneRenderJobInput[]): Set<string> {
  const complete = new Set<string>();
  const plans = new Map<string, { scene: string; count: number; seen: Set<number> }>();
  for (const job of jobs) {
    if (job.status !== 'succeeded' || !job.scene_id || job.shot_id) continue;
    let request = (job.request_json ?? {}) as {
      render_unit?: { key?: string; index?: number; count?: number };
      render_plan_id?: string;
    };
    if (typeof request === 'string') {
      try {
        request = JSON.parse(request);
      } catch {
        continue;
      }
    }
    const unit = job.render_unit ?? request.render_unit;
    if (!unit?.key) {
      complete.add(job.scene_id);
      continue;
    }
    const plan = job.render_plan_id ?? request.render_plan_id ?? unit.key.split(':')[0];
    if (
      !plan ||
      !Number.isInteger(unit.count) ||
      (unit.count as number) < 1 ||
      (unit.count as number) > 600 ||
      !Number.isInteger(unit.index) ||
      (unit.index as number) < 0 ||
      (unit.index as number) >= (unit.count as number)
    ) {
      continue;
    }
    const key = job.scene_id + ':' + plan;
    let group = plans.get(key);
    if (!group) {
      group = { scene: job.scene_id, count: unit.count as number, seen: new Set<number>() };
      plans.set(key, group);
    }
    if (group.count === unit.count) group.seen.add(unit.index as number);
  }
  for (const group of plans.values()) {
    if (group.seen.size === group.count) complete.add(group.scene);
  }
  return complete;
}
