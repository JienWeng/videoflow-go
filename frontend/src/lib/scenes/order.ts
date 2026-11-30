export interface StoryScriptLike {
  id: string;
  created_at?: string;
}

export interface StorySceneLike {
  id: string;
  script_id?: string | null;
  scene_order?: number;
  created_at?: string;
  updated_at?: string;
}

export interface StoryPosition {
  time: number;
  order: number;
}

/** Map each scene in a known script to its script timestamp and scene index for story-order sorting. */
export function sceneStoryPositions<S extends StorySceneLike>(
  scenes: readonly S[],
  scripts: readonly StoryScriptLike[]
): Map<string, StoryPosition> {
  const positions = new Map<string, StoryPosition>();
  const sortedScripts = scripts.slice().sort((a, b) => (a.created_at ?? '').localeCompare(b.created_at ?? ''));
  for (let scriptIndex = 0; scriptIndex < sortedScripts.length; scriptIndex += 1) {
    const script = sortedScripts[scriptIndex];
    const scriptScenes = scenes
      .filter(scene => scene.script_id === script.id)
      .sort(
        (a, b) =>
          (a.scene_order ?? Number.MAX_SAFE_INTEGER) - (b.scene_order ?? Number.MAX_SAFE_INTEGER) ||
          (a.created_at ?? '').localeCompare(b.created_at ?? '')
      );
    for (const [sceneIndex, scene] of scriptScenes.entries()) {
      positions.set(scene.id, {
        time: new Date(script.created_at ?? scene.created_at ?? 0).getTime(),
        order: scriptIndex * 10000 + (scene.scene_order ?? sceneIndex)
      });
    }
  }
  return positions;
}

/** Sort scenes by most recently updated/created or by chronological story order. */
export function sortScenesByStoryOrder<S extends StorySceneLike>(
  scenes: readonly S[],
  scripts: readonly StoryScriptLike[],
  mode: 'latest' | 'story' = 'story'
): S[] {
  const positions = mode === 'story' ? sceneStoryPositions(scenes, scripts) : null;
  return scenes.slice().sort((a, b) => {
    if (mode === 'latest') {
      return (b.updated_at ?? b.created_at ?? '').localeCompare(a.updated_at ?? a.created_at ?? '');
    }
    const aPos = positions!.get(a.id) ?? { time: new Date(a.created_at ?? 0).getTime(), order: 0 };
    const bPos = positions!.get(b.id) ?? { time: new Date(b.created_at ?? 0).getTime(), order: 0 };
    return aPos.time - bPos.time || aPos.order - bPos.order;
  });
}
