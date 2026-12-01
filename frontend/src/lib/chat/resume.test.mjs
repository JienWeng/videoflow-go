import { test } from 'node:test';
import assert from 'node:assert/strict';
import {
  AUTOPILOT_LABELS,
  autopilotFailureChips,
  formatSceneOptionLabel,
  isStaleAutopilotMessage,
  restoredTurnDecision,
  reviewFindingsCount,
  stageNextChip,
  stripStaleAutopilotActivity
} from './resume.ts';

test('isStaleAutopilotMessage detects active autopilotOp and legacy pending placeholder activity', () => {
  assert.equal(AUTOPILOT_LABELS.has('Finishing your video'), true);
  assert.equal(isStaleAutopilotMessage({ role: 'assistant', autopilotOp: 'op_123' }), true);
  assert.equal(isStaleAutopilotMessage({ role: 'assistant', autopilotOp: 'op_123', video: '/media/out.mp4' }), false);
  assert.equal(
    isStaleAutopilotMessage({
      role: 'assistant',
      op: { label: 'Making scene videos', status: 'running' }
    }),
    true
  );
  assert.equal(
    isStaleAutopilotMessage({
      role: 'assistant',
      activity: [
        {
          kind: 'tool',
          title: 'Finishing your video',
          status: 'pending',
          detail: 'Check Activity for the current status. This saved view does not restart the request.'
        }
      ]
    }),
    true
  );
  assert.equal(
    isStaleAutopilotMessage({
      role: 'assistant',
      activity: [{ kind: 'tool', title: 'Generate shots', status: 'pending' }]
    }),
    false
  );
});

test('stripStaleAutopilotActivity drops placeholder entry while keeping real events', () => {
  const cleaned = stripStaleAutopilotActivity([
    { kind: 'tool', title: 'Storyboard', status: 'done' },
    {
      kind: 'tool',
      title: 'Finishing your video',
      status: 'pending',
      detail: 'Check Activity for the current status. This saved view does not restart the request.'
    }
  ]);
  assert.deepEqual(cleaned, [{ kind: 'tool', title: 'Storyboard', status: 'done' }]);
});

test('autopilotFailureChips offers direct recovery links by failure kind', () => {
  const exportChips = autopilotFailureChips('the scenes are ready but the export failed (stopped while waiting)');
  assert.equal(exportChips[0].label, 'Open Edit video to export');
  assert.equal(exportChips[0].href, '/?view=edit&panel=export');
  assert.equal(exportChips[1].label, 'Ask AI what to do next');

  const billingChips = autopilotFailureChips('ArgoLink returned 402 no balance');
  assert.equal(billingChips[0].href, '/settings#providers');

  const approvalChips = autopilotFailureChips('2 clips are unapproved');
  assert.equal(approvalChips[0].href, '/render');

  const voiceChips = autopilotFailureChips('Missing voice audio track');
  assert.equal(voiceChips[0].href, '/voices');

  const storyboardChips = autopilotFailureChips('Scene storyboard missing');
  assert.equal(storyboardChips[0].href, '/scenes');

  const otherChips = autopilotFailureChips('the video service timed out');
  assert.equal(otherChips.length, 1);
  assert.equal(otherChips[0].label, 'Ask AI how to continue');
});

test('stageNextChip maps export, edit, voices, watch_videos, and review findings count', () => {
  assert.deepEqual(
    stageNextChip({
      current: 'export',
      complete: false,
      summary: 'Export: ready — the latest edit has not been exported.',
      next: { action: 'open_editor', label: 'Export the video', editor_panel: 'export' },
      stages: [
        { id: 'review', label: 'Review', status: 'done', done: 3, total: 9, findings: [{ id: '1' }, { id: '2' }] }
      ]
    }),
    { label: 'Export the video', href: '/?view=edit&panel=export' }
  );

  assert.equal(
    reviewFindingsCount({
      current: 'export',
      complete: false,
      summary: '',
      stages: [{ id: 'review', label: 'Review', status: 'done', done: 3, total: 9, findings: [{ id: 'a' }, { id: 'b' }, { id: 'c' }] }]
    }),
    3
  );

  assert.deepEqual(
    stageNextChip({
      current: 'edit',
      complete: false,
      summary: 'Edit: ready',
      next: { action: 'finish_video', label: 'Join the scenes and export' },
      stages: []
    }),
    { label: 'Join the scenes and export', send: 'Join the scenes and export' }
  );

  assert.deepEqual(
    stageNextChip({
      current: 'voices',
      complete: false,
      summary: 'Voices: ready',
      next: { action: 'open_voices', label: 'Choose voices' },
      stages: []
    }),
    { label: 'Choose voices', href: '/voices' }
  );

  assert.deepEqual(
    stageNextChip({
      current: 'review',
      complete: false,
      summary: 'Review: ready',
      next: { action: 'watch_videos', label: 'Watch clips' },
      stages: []
    }),
    { label: 'Watch clips', href: '/render' }
  );

  assert.deepEqual(
    stageNextChip({
      current: 'clips',
      complete: false,
      summary: 'Clips: blocked',
      next: { action: 'open_settings', label: 'Open Settings' },
      stages: []
    }),
    { label: 'Open Settings', href: '/settings#providers' }
  );

  assert.deepEqual(
    stageNextChip({
      current: 'clips',
      complete: false,
      summary: 'Clips: blocked',
      next: { action: 'open_settings', label: '' },
      stages: []
    }),
    { label: 'Open Provider Settings', href: '/settings#providers' }
  );

  assert.equal(
    stageNextChip({
      current: 'export',
      complete: true,
      summary: 'Done',
      next: { action: 'open_editor', label: 'Export the video', editor_panel: 'export' },
      stages: []
    }),
    null
  );
});

test('restoredTurnDecision extracts ask options and assumptions, ignores empty decisions', () => {
  const ask = restoredTurnDecision({
    decision: {
      mode: 'ask',
      assumptions: ['Episode 3 · 我们是好朋友'],
      question: 'Which action do you prefer?',
      options: [{ label: 'Export now', value: 'Export the video now' }]
    }
  });
  assert.equal(ask?.mode, 'ask');
  assert.equal(ask?.options.length, 1);
  assert.equal(ask?.assumptions[0], 'Episode 3 · 我们是好朋友');

  const assumed = restoredTurnDecision({
    decision: { mode: 'act', assumptions: ['Kept 9:16 format'] }
  });
  assert.equal(assumed?.mode, 'act');
  assert.deepEqual(assumed?.assumptions, ['Kept 9:16 format']);

  assert.equal(restoredTurnDecision({ decision: { mode: 'inform', assumptions: [] } }), null);
  assert.equal(restoredTurnDecision({}), null);
});

test('formatSceneOptionLabel prefixes episode number when present', () => {
  assert.equal(formatSceneOptionLabel({ title: '我们是好朋友', episode_number: 3 }), 'Ep 3 · 我们是好朋友');
  assert.equal(formatSceneOptionLabel({ title: 'Solo scene' }), 'Solo scene');
});
