import {test} from 'node:test';import assert from 'node:assert/strict';import {normalizeChatIntent} from './intent.ts';
test('keeps insert_scenes intent without downgrading to unknown or generate_script',()=>{assert.equal(normalizeChatIntent({action:'insert_scenes',after_scene_id:'scene_3',scene_count:2}).action,'insert_scenes')});
test('legacy story actions become generate_script',()=>{assert.equal(normalizeChatIntent({action:'add_scene'}).action,'generate_script');assert.equal(normalizeChatIntent({action:'create_script'}).action,'generate_script')});
test('current actions are kept with their details',()=>{assert.deepEqual(normalizeChatIntent({action:'render_scene',scene_id:'s1'}),{action:'render_scene',scene_id:'s1'})});
test('removed actions restored from an older session become help, not a card',()=>{for(const action of['make_clip','caption','invented'])assert.equal(normalizeChatIntent({action,reply:'Old card',clip:{prompt:'dance'}}).action,'unknown')});
test('the all-characters picture action is a card',()=>{assert.equal(normalizeChatIntent({action:'generate_character_references',character_ids:['a','b']}).action,'generate_character_references')});
test('fit script to clips is a supported action',()=>{assert.equal(normalizeChatIntent({action:'fit_script',scene_id:'s1'}).action,'fit_script')});
test('repairing a clip\'s speech is a supported action',()=>{assert.equal(normalizeChatIntent({action:'repair_clip_speech',output_id:'o1'}).action,'repair_clip_speech')});
test('voice first actions are cards',()=>{assert.equal(normalizeChatIntent({action:'set_sound_mode',sound_mode:'voice_first'}).action,'set_sound_mode');assert.equal(normalizeChatIntent({action:'make_voice_tracks',scene_id:'s1'}).action,'make_voice_tracks')});
test('the AI edit is a supported action',()=>{assert.equal(normalizeChatIntent({action:'ai_edit',script_id:'s1'}).action,'ai_edit')});
test('approving all passed clips is a supported action',()=>{assert.equal(normalizeChatIntent({action:'approve_clips',script_id:'s1'}).action,'approve_clips')});
test('legacy saved scene cards become runnable script cards without losing their idea', () => {
  const old = { action: 'add_scene', idea: '猫和孩子捉迷藏', scene_count: 3 };
  assert.deepEqual(normalizeChatIntent(old), { ...old, action: 'generate_script' });
  assert.equal(old.action, 'add_scene');
});
test('unsupported actions map to unknown and supported scene actions stay runnable', () => {
  for (const action of ['none', 'invented_action', 'caption', '', null]) {
    assert.equal(normalizeChatIntent({ action }).action, 'unknown');
  }
  assert.equal(normalizeChatIntent({ action: 'generate_shots' }).action, 'generate_shots');
  assert.equal(normalizeChatIntent({ action: 'set_scene_background' }).action, 'set_scene_background');
  assert.equal(normalizeChatIntent({ action: 'generate_storyboards' }).action, 'generate_storyboards');
});
test('all direct CRUD chat actions remain supported and normalize cleanly', () => {
  for (const action of [
    'create_character',
    'delete_character',
    'manage_scene_cast',
    'manage_asset_link',
    'create_shot',
    'delete_shot',
    'reorder_shots',
    'reorder_scenes',
    'tweak_asset',
    'update_asset',
    'delete_asset',
    'delete_episode',
    'delete_output'
  ]) {
    assert.equal(normalizeChatIntent({ action }).action, action);
  }
});

test('all Phase 1-3 extended actions and steps[] normalize cleanly', () => {
  const extended = [
    'create_scene',
    'update_scene',
    'update_scene_production',
    'split_scene',
    'merge_scenes',
    'duplicate_scene',
    'rename_episode',
    'conversationalize_scenes',
    'update_shot',
    'split_shot',
    'merge_shots',
    'duplicate_shot',
    'update_spoken_lines',
    'fit_script_duration',
    'review_asset',
    'regenerate_asset',
    'recognise_asset',
    'select_storyboard',
    'select_take',
    'run_selfcheck',
    'accept_selfcheck',
    'undo_edit',
    'cancel_op',
    'cancel_render_job',
    'steer_op',
    'update_settings',
    'update_style',
    'update_brand',
    'generate_character_bible',
    'assign_voice',
    'auto_assign_voices',
    'update_voice_preferences',
    'resync_export',
    'edit_timeline',
    'generate_captions',
    'localize_captions',
    'generate_voiceover',
    'accept_ai_edit',
    'discard_ai_edit',
    'listen_composition',
    'export_composition',
    'open_voices',
    'watch_videos',
    'open_settings'
  ];
  for (const action of extended) {
    assert.equal(normalizeChatIntent({ action }).action, action);
  }

  const compound = normalizeChatIntent({
    action: 'create_scene',
    steps: [
      { action: 'create_scene' },
      { action: 'create_script' },
      { action: 'invented_bad_step' }
    ]
  });
  assert.equal(compound.steps?.[0].action, 'create_scene');
  assert.equal(compound.steps?.[1].action, 'generate_script');
  assert.equal(compound.steps?.[2].action, 'unknown');
});
