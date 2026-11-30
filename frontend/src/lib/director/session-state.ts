export type SessionStatus = { engine: string; status: string; native_id?: string };
export type AIHealth = {
  all_text_local?: boolean;
  engines?: { engine: string; installed: boolean; signed_in?: boolean }[];
};

export const DIRECTOR_ENGINE_NAMES: Record<string, string> = {
  codex: 'Codex',
  claude: 'Claude Code',
  agy: 'Gemini (AGY)'
};

export function directorEngineName(engine: string): string {
  return DIRECTOR_ENGINE_NAMES[engine] ?? engine;
}

export function sessionState(
  session: SessionStatus | undefined,
  health: AIHealth | null
): {
  label: string;
  help: string;
  canContinue: boolean;
  needsSetup: boolean;
} {
  const state = (label: string, help: string, canContinue = false, needsSetup = false) => ({
    label,
    help,
    canContinue,
    needsSetup
  });
  if (!session) return state('Choose a session', 'Create or select a session for this project.');
  if (session.status === 'running') {
    return state('Planning in progress', 'Your current request is still running. Refresh to check its progress.');
  }
  if (!health) return state('Checking AI setup', 'Checking whether your selected AI is installed.');
  if (health.all_text_local === false) {
    return state('AI sessions disabled', 'Enable local planning in the backend configuration.', false, true);
  }
  if (!health.engines?.some(item => item.engine === session.engine && item.installed === true)) {
    return state('AI setup required', 'Your session is saved. Set up the selected AI to start planning.', false, true);
  }
  if (health.engines?.some(item => item.engine === session.engine && item.signed_in === false)) {
    const name = directorEngineName(session.engine);
    return state('Sign-in needed', `Connect ${name} to start planning. It takes about a minute.`, false, true);
  }
  if (session.status !== 'ready') return state('Session unavailable', 'Refresh to check this session’s latest status.');
  const connected = health.engines?.some(item => item.engine === session.engine && item.signed_in === true);
  return state(
    session.native_id ? 'Session selected' : 'Session saved',
    connected
      ? 'Your AI is connected. Continue in Studio to start planning.'
      : 'AI sign-in and account access are checked when you send your first prompt.',
    true
  );
}
