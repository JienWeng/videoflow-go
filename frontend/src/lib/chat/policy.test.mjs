import { test } from 'node:test';
import assert from 'node:assert/strict';
import {
  actionCostClass,
  nextQueuedMessage,
  partitionPlanSteps,
  resolveStepVariables,
  shouldAutoRunAction,
  shouldAutoRunPlan
} from './policy.ts';

test('actionCostClass mirrors backend cost tiers', () => {
  assert.equal(actionCostClass('create_scene'), 'free');
  assert.equal(actionCostClass('update_spoken_lines'), 'free');
  assert.equal(actionCostClass('steer_op'), 'free');
  assert.equal(actionCostClass('storyboard'), 'visual');
  assert.equal(actionCostClass('regenerate_asset'), 'visual');
  assert.equal(actionCostClass('render_scene'), 'paid');
  assert.equal(actionCostClass('resync_export'), 'paid');
  assert.equal(actionCostClass('export_composition'), 'free');
  assert.equal(actionCostClass('delete_scene'), 'destructive');
  assert.equal(actionCostClass('delete_output'), 'destructive');
});

test('3-mode confirmation policy pauses and auto-runs accurately', () => {
  // Manual mode pauses everything.
  assert.equal(shouldAutoRunAction('create_scene', 'manual', false), false);
  assert.equal(shouldAutoRunAction('storyboard', 'manual', false), false);
  assert.equal(shouldAutoRunAction('render_scene', 'manual', false), false);
  assert.equal(shouldAutoRunAction('delete_scene', 'manual', false), false);

  // Auto mode auto-runs free + visual, pauses on paid + destructive + generate_script + fit_script + update_character.
  assert.equal(shouldAutoRunAction('create_scene', 'auto', false), true);
  assert.equal(shouldAutoRunAction('update_spoken_lines', 'auto', false), true);
  assert.equal(shouldAutoRunAction('storyboard', 'auto', false), true);
  assert.equal(shouldAutoRunAction('tweak_asset', 'auto', false), true);
  assert.equal(shouldAutoRunAction('export_composition', 'auto', false), true);
  assert.equal(shouldAutoRunAction('fit_script', 'auto', false), false);
  assert.equal(shouldAutoRunAction('update_character', 'auto', false), false);
  assert.equal(shouldAutoRunAction('set_sound_mode', 'auto', false, { videoSwitch: true }), false);
  assert.equal(shouldAutoRunAction('set_sound_mode', 'auto', false, { videoSwitch: false }), true);
  assert.equal(shouldAutoRunAction('render_scene', 'auto', false), false);
  assert.equal(shouldAutoRunAction('resync_export', 'auto', false), false);
  assert.equal(shouldAutoRunAction('delete_scene', 'auto', false), false);
  assert.equal(shouldAutoRunAction('generate_script', 'auto', false), false);

  // Full auto runs free + visual + paid ("paid also just go only"), pausing ONLY on destructive, generate_script, update_character, or videoSwitch.
  assert.equal(shouldAutoRunAction('create_scene', 'full', false), true);
  assert.equal(shouldAutoRunAction('storyboard', 'full', false), true);
  assert.equal(shouldAutoRunAction('fit_script', 'full', false), true);
  assert.equal(shouldAutoRunAction('update_character', 'full', false), false);
  assert.equal(shouldAutoRunAction('set_sound_mode', 'full', false, { videoSwitch: true }), false);
  assert.equal(shouldAutoRunAction('render_scene', 'full', false), true);
  assert.equal(shouldAutoRunAction('render_scenes', 'full', false), true);
  assert.equal(shouldAutoRunAction('finish_video', 'full', false), true);
  assert.equal(shouldAutoRunAction('resync_export', 'full', false), true);
  assert.equal(shouldAutoRunAction('export_composition', 'full', false), true);
  assert.equal(shouldAutoRunAction('generate_voiceover', 'full', false), true);
  assert.equal(shouldAutoRunAction('delete_scene', 'full', false), false);
  assert.equal(shouldAutoRunAction('delete_output', 'full', false), false);
  assert.equal(shouldAutoRunAction('generate_script', 'full', false), false);

  // Asking and navigation/check actions never auto-run.
  assert.equal(shouldAutoRunAction('create_scene', 'full', true), false);
  assert.equal(shouldAutoRunAction('open_editor', 'full', false), false);
  assert.equal(shouldAutoRunAction('check_video', 'full', false), false);
});

test('shouldAutoRunPlan enforces policy across all steps in a batch', () => {
  assert.equal(
    shouldAutoRunPlan([{ action: 'create_scene' }, { action: 'storyboard' }], 'auto', false),
    true
  );
  assert.equal(
    shouldAutoRunPlan([{ action: 'create_scene' }, { action: 'render_scene' }], 'auto', false),
    false
  );
  assert.equal(
    shouldAutoRunPlan([{ action: 'create_scene' }, { action: 'render_scene' }], 'full', false),
    true
  );
  assert.equal(
    shouldAutoRunPlan([{ action: 'create_scene' }, { action: 'delete_scene' }], 'full', false),
    false
  );
  assert.equal(shouldAutoRunPlan([], 'full', false), false);
});

test('partitionPlanSteps & resolveStepVariables handle mixed batches and $step_N refs', () => {
  const steps = [
    { action: 'create_scene', instruction: 'intro' },
    { action: 'create_shot', scene_id: '$step_0.id' },
    { action: 'storyboard', scene_id: '$step_0.id' },
    { action: 'update_spoken_lines', scene_id: '$step_0.id', spoken_lines_op: { mode: 'add', lines: [{ shot_id: '$step_1.id', text: 'Hi' }] } },
    { action: 'delete_shot', shot_id: '$step_1.id' }
  ];

  // Uncheck final destructive step (index 4).
  const chunks = partitionPlanSteps(steps, [true, true, true, true, false]);
  assert.equal(chunks.length, 3);
  assert.equal(chunks[0].kind, 'batch');
  assert.deepEqual(chunks[0].indices, [0, 1]);
  assert.equal(chunks[1].kind, 'single');
  assert.equal(chunks[1].index, 2);
  assert.equal(chunks[2].kind, 'batch');
  assert.deepEqual(chunks[2].indices, [3]);

  const resolvedByIndex = {
    0: { id: 'scene_new_1' },
    1: { id: 'shot_new_1' }
  };
  const resolvedStoryboard = resolveStepVariables(chunks[1].step, resolvedByIndex);
  assert.equal(resolvedStoryboard.scene_id, 'scene_new_1');

  const resolvedLines = resolveStepVariables(chunks[2].steps[0], resolvedByIndex, { 3: 0 });
  assert.equal(resolvedLines.scene_id, 'scene_new_1');
  assert.equal(resolvedLines.spoken_lines_op.lines[0].shot_id, 'shot_new_1');

  // Inside an initial batch before execution, orig index 1 remaps to local batch index 0 when index 0 is unchecked.
  const partialBatch = partitionPlanSteps(
    [{ action: 'delete_scene' }, { action: 'create_scene' }, { action: 'create_shot', scene_id: '$step_1.id' }],
    [false, true, true]
  );
  const localMap = { 1: 0, 2: 1 };
  const remapped = resolveStepVariables(partialBatch[0].steps[1], {}, localMap);
  assert.equal(remapped.scene_id, '$step_0.id');
});

test('nextQueuedMessage dequeues FIFO without mutating original array', () => {
  const queue = [{ id: '1', text: 'first' }, { id: '2', text: 'second' }];
  const { next, rest } = nextQueuedMessage(queue);
  assert.deepEqual(next, { id: '1', text: 'first' });
  assert.deepEqual(rest, [{ id: '2', text: 'second' }]);
  assert.equal(queue.length, 2);
});
