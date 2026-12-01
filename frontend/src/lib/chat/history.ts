/** Chat requests are recorded as intent_agent by the local text engine.
 * Internal planning/image turns are not conversation messages.
 */
export function conversationTurns<
  T extends { kind: string; request_json?: { user_message?: unknown } | null }
>(turns: T[]): T[] {
  return turns.filter(
    t =>
      ['chat', 'intent_agent', 'specialist_review', 'composition_planner'].includes(t.kind) &&
      typeof t.request_json?.user_message === 'string' &&
      Boolean(t.request_json.user_message.trim())
  );
}

/** Preserve the richer current-tab view only when it matches the saved conversation.
 * New server messages always win over a stale panel snapshot.
 */
export function conversationView<
  T extends {
    role: string;
    text: string;
    op?: { status?: string; label?: string };
    activity?: unknown[];
  }
>(server: T[], cached: unknown): T[] {
  if (
    !Array.isArray(cached) ||
    !cached.length ||
    !cached.every(m => m && ['user', 'assistant'].includes(m.role) && typeof m.text === 'string')
  ) {
    return server;
  }
  const typedCached = cached as T[];
  const users = (messages: T[]) => messages.filter(m => m.role === 'user').map(m => m.text);
  if (JSON.stringify(users(server)) !== JSON.stringify(users(typedCached))) return server;
  const lastUser = server.map(m => m.role).lastIndexOf('user');
  const replies = server.slice(lastUser + 1).filter(m => m.role === 'assistant');
  if (!replies.every(reply => typedCached.some(m => !m.op && m.role === 'assistant' && m.text === reply.text))) {
    return server;
  }
  return typedCached.map(m =>
    m.op?.status === 'running'
      ? {
          ...m,
          op: undefined,
          text:
            m.text ||
            `${m.op.label} was running when you left. Check Activity for its current status before retrying.`,
          activity: [
            ...(m.activity ?? []),
            {
              kind: 'tool',
              title: m.op.label,
              status: 'pending',
              detail: 'Check Activity for the current status. This saved view does not restart the request.'
            }
          ]
        }
      : m
  );
}
