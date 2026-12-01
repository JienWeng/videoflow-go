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
