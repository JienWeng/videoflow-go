import type { StageMap } from '../api-types.ts';
import { EDITOR_PANELS } from './action-helpers.ts';
import { normalizeDecision, type ChatDecision } from './decision.ts';

export const AUTOPILOT_LABELS = new Set([
  'Finishing your video',
  'Making scene videos',
  'Making scene photos'
]);

export interface ResumeMessageLike {
  role?: string;
  video?: string;
  autopilotOp?: string;
  op?: { label?: string; status?: string } | null;
  activity?: unknown[];
}

export interface ResumeChip {
  label: string;
  href?: string;
  send?: string;
  fill?: string;
  focusId?: string;
}

/** True when a restored chat turn still represents an in-flight or interrupted autopilot run. */
export function isStaleAutopilotMessage(msg: ResumeMessageLike | null | undefined): boolean {
  if (!msg || msg.video) return false;
  if (msg.autopilotOp) return true;
  if (msg.role !== 'assistant') return false;
  if (msg.op?.status === 'running' && typeof msg.op.label === 'string' && AUTOPILOT_LABELS.has(msg.op.label)) {
    return true;
  }
  if (Array.isArray(msg.activity)) {
    return msg.activity.some(entry => {
      if (!entry || typeof entry !== 'object') return false;
      const e = entry as { kind?: unknown; status?: unknown; title?: unknown };
      return e.kind === 'tool' && e.status === 'pending' && typeof e.title === 'string' && AUTOPILOT_LABELS.has(e.title);
    });
  }
  return false;
}

/** Removes the synthetic "check Activity" placeholder once real server state is reconciled. */
export function stripStaleAutopilotActivity(activity: unknown[] | undefined): unknown[] {
  if (!Array.isArray(activity)) return [];
  return activity.filter(entry => {
    if (!entry || typeof entry !== 'object') return true;
    const e = entry as { kind?: unknown; status?: unknown; title?: unknown; detail?: unknown };
    return !(
      e.kind === 'tool' &&
      typeof e.title === 'string' &&
      AUTOPILOT_LABELS.has(e.title) &&
      typeof e.detail === 'string' &&
      e.detail.includes('Check Activity for the current status')
    );
  });
}

/** Actionable recovery chips shown when an autopilot run stopped before finishing. */
export function autopilotFailureChips(errorText: string | null | undefined): ResumeChip[] {
  const msg = errorText ?? '';
  const askChip: ResumeChip = {
    label: 'Ask AI how to continue',
    send: 'The last video run stopped. Summarize what is saved right now and give me clear options to continue.'
  };
  if (/export|edit video/i.test(msg)) {
    return [
      { label: 'Open Edit video to export', href: '/?view=edit&panel=export' },
      { label: 'Ask AI what to do next', send: 'Summarize what is saved right now and help me decide what to do next.' }
    ];
  }
  if (/api key|credit|billing|balance|payment|\b402\b|\b401\b|unauthorized|forbidden/i.test(msg)) {
    return [{ label: 'Open Provider Settings', href: '/settings#providers' }, askChip];
  }
  if (/unapproved|approve.*clip|clip.*approv|needs review|review.*clip/i.test(msg)) {
    return [{ label: 'Review & approve clips', href: '/render' }, askChip];
  }
  if (/voice|speech|tts|audio track/i.test(msg)) {
    return [{ label: 'Open Voices', href: '/voices' }, askChip];
  }
  if (/too long|doesn.?t fit|does not fit|storyboard|scene photo|scene image|shot/i.test(msg)) {
    return [{ label: 'Review scenes & shots', href: '/scenes' }, askChip];
  }
  return [askChip];
}

/** Maps GET /stages' recommended next step into a clickable UI chip. */
export function stageNextChip(stageMap: StageMap | null | undefined): ResumeChip | null {
  if (!stageMap || stageMap.complete || !stageMap.next) return null;
  const next = stageMap.next;
  if (next.action === 'open_editor') {
    const panel = next.editor_panel ? (EDITOR_PANELS[next.editor_panel]?.panel ?? next.editor_panel) : '';
    return {
      label: next.label || 'Open Edit video',
      href: panel ? `/?view=edit&panel=${encodeURIComponent(panel)}` : '/?view=edit'
    };
  }
  if (next.action === 'open_voices') {
    return { label: next.label || 'Open voices', href: '/voices' };
  }
  if (next.action === 'watch_videos') {
    return { label: next.label || 'View videos', href: '/render' };
  }
  if (next.action === 'open_settings') {
    return { label: next.label || 'Open Provider Settings', href: '/settings#providers' };
  }
  if (!next.label) return null;
  return { label: next.label, send: next.label };
}

/** Number of review findings currently attached to the project's review stage. */
export function reviewFindingsCount(stageMap: StageMap | null | undefined): number {
  const review = stageMap?.stages?.find(s => s.id === 'review');
  return review?.findings?.length ?? 0;
}

/** Extracts a stored decision (assumptions or pending quick-reply question) from a persisted turn. */
export function restoredTurnDecision(resultJson: { decision?: unknown } | null | undefined): ChatDecision | null {
  if (!resultJson || !resultJson.decision || typeof resultJson.decision !== 'object') return null;
  const decision = normalizeDecision(resultJson.decision);
  if (decision.assumptions.length === 0 && decision.mode !== 'ask') return null;
  return decision;
}

/** Disambiguates multi-episode scenes with matching titles in dropdowns and confirmations. */
export function formatSceneOptionLabel(scene: {
  title?: string;
  name?: string;
  episode_number?: number;
}): string {
  const title = scene.title ?? scene.name ?? '';
  return scene.episode_number ? `Ep ${scene.episode_number} · ${title}` : title;
}
