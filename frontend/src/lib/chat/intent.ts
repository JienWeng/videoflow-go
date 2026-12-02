import { CANONICAL_CHAT_ACTIONS } from './policy.ts';

function normalizeActionName(raw: string): string {
  const action = raw === 'create_script' || raw === 'add_scene' ? 'generate_script' : raw;
  return CANONICAL_CHAT_ACTIONS.has(action) ? action : 'unknown';
}

/** Normalize both current replies and cards restored from older browser sessions. */
export function normalizeChatIntent<T extends { action: string; steps?: Array<{ action: string }> }>(intent: T): T {
  const action = normalizeActionName(intent.action);
  if (!Array.isArray(intent.steps) || !intent.steps.length) {
    return { ...intent, action };
  }
  const steps = intent.steps.map(step => ({
    ...step,
    action: normalizeActionName(step.action)
  }));
  return { ...intent, action, steps };
}
