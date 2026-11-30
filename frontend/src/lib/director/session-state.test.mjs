import assert from 'node:assert/strict';
import test from 'node:test';
import { directorEngineName, sessionState } from './session-state.ts';

const saved = { engine: 'codex', status: 'ready' };
const available = { all_text_local: true, engines: [{ engine: 'codex', installed: true }] };

test('a saved session with an unavailable engine requires setup', () => {
  const state = sessionState(saved, { all_text_local: true, engines: [{ engine: 'codex', installed: false }] });
  assert.equal(state.label, 'AI setup required');
  assert.equal(state.canContinue, false);
  assert.equal(state.needsSetup, true);
});
test('unknown engine status never implies readiness', () => {
  assert.equal(sessionState(saved, null).canContinue, false);
  assert.equal(sessionState(saved, null).label, 'Checking AI setup');
});
test('detected executable allows first use without claiming authenticated access', () => {
  const state = sessionState(saved, available);
  assert.equal(state.label, 'Session saved');
  assert.equal(state.canContinue, true);
  assert.match(state.help, /sign-in.*first prompt/i);
});
test('an existing native conversation is described as resumable', () => {
  assert.equal(sessionState({ ...saved, native_id: 'conversation' }, available).label, 'Session selected');
});
test('a running session waits for its request', () => {
  assert.equal(sessionState({ ...saved, status: 'running' }, available).label, 'Planning in progress');
  assert.equal(sessionState({ ...saved, status: 'running' }, available).canContinue, false);
});
test('disabled local routing cannot be presented as usable', () => {
  const state = sessionState(saved, { ...available, all_text_local: false });
  assert.equal(state.canContinue, false);
  assert.equal(state.needsSetup, true);
});

test('confirmed sign-in state gates and reassures', () => {
  const session = { engine: 'claude', status: 'ready' };
  const out = sessionState(session, { engines: [{ engine: 'claude', installed: true, signed_in: false }] });
  assert.equal(out.needsSetup, true);
  assert.equal(out.canContinue, false);
  assert.match(out.help, /Connect Claude Code/);
  const ready = sessionState(session, { engines: [{ engine: 'claude', installed: true, signed_in: true }] });
  assert.equal(ready.canContinue, true);
  assert.match(ready.help, /connected/);

  assert.equal(directorEngineName('agy'), 'Gemini (AGY)');
  const agySession = { engine: 'agy', status: 'ready' };
  const agyOut = sessionState(agySession, { engines: [{ engine: 'agy', installed: true, signed_in: false }] });
  assert.equal(agyOut.needsSetup, true);
  assert.equal(agyOut.canContinue, false);
  assert.match(agyOut.help, /Connect Gemini \(AGY\)/);
  const agyReady = sessionState(agySession, { engines: [{ engine: 'agy', installed: true, signed_in: true }] });
  assert.equal(agyReady.canContinue, true);
  assert.match(agyReady.help, /connected/);
});
