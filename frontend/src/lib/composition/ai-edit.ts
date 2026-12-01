interface SavedEditLike {
  created_at?: string;
  ai_edit?: {
    status: string;
    label?: string;
    pass?: number;
  } | null;
}

/** An AI edit proposal the owner has not accepted is not the project's current edit. */
export function isPendingProposal(saved: SavedEditLike | null | undefined): boolean {
  return !!saved?.ai_edit && saved.ai_edit.status !== 'accepted';
}

/** The newest saved edit that is not a pending AI edit proposal (null when none). */
export function latestEdit<T extends SavedEditLike>(saved: T[] | null | undefined): T | null {
  const current = (saved ?? []).filter(e => !isPendingProposal(e));
  current.sort((a, b) => String(b.created_at).localeCompare(String(a.created_at)));
  return current[0] ?? null;
}

/** A saved edit's label in the list of saved edits. */
export function savedEditLabel(saved: SavedEditLike | null | undefined): string {
  const note = saved?.ai_edit;
  if (!note) return '';
  const status =
    ({ proposed: 'waiting for you', accepted: 'accepted', discarded: 'discarded' } as Record<string, string>)[
      note.status
    ] ?? note.status;
  return `${note.label}${note.pass === 2 ? ' (refined by ear)' : ''} · ${status}`;
}

/** One line on how an AI edit run ended, for its card. */
export function aiEditHeadline(result: { status?: string; video_url?: string } | null | undefined): string {
  switch (result?.status) {
    case 'proposed':
      return 'The AI editor has a proposal. Look at it on the timeline, then accept or discard it.';
    case 'accepted':
      return result.video_url
        ? 'The AI edit passed every check, was kept and exported.'
        : 'The AI edit passed every check and was kept.';
    case 'rejected':
      return 'The AI edit was not kept: it broke a rule your film depends on. Your edit is unchanged.';
    case 'unchanged':
      return 'The AI editor proposed an edit you already have. Nothing changed.';
    default:
      return '';
  }
}
