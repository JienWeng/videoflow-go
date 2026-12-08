import {test} from 'node:test';import assert from 'node:assert/strict';import {splitClip,duplicateClip,defaults,clipStyle} from './edits.ts';
test('split conserves timing and source trim without changing original',()=>{const clip={id:'a',asset_id:'asset',start:2,trim:3,duration:6,speed:1};const result=splitClip(clip,4,'b');assert.deepEqual(result.map(c=>[c.start,c.trim,c.duration]),[[2,3,2],[4,5,4]]);assert.equal(clip.duration,6);assert.throws(()=>splitClip(clip,2,'b'));assert.throws(()=>splitClip(clip,8,'b'))});
test('split scales source trim by playback speed',()=>{const clip={id:'a',asset_id:'asset',start:1,trim:2,duration:4,speed:1.5};const result=splitClip(clip,3,'b');assert.deepEqual(result.map(c=>[c.start,c.trim,c.duration]),[[1,2,2],[3,5,2]])});
test('duplicate deep clones and offsets clip',()=>{const clip={id:'a',start:1,duration:2,adjustments:defaults()};const c=duplicateClip(clip,'b');c.adjustments.scale=2;assert.equal(c.start,3);assert.equal(clip.adjustments.scale,1);assert.equal(c.id,'b')});
test('preview and renderer adjustment contract',()=>{assert.match(clipStyle({adjustments:{...defaults(),fit:'cover',scale:2}}),/object-fit:cover/);assert.match(clipStyle({}),/brightness\(1\)/)});
import {trimStart,trimEnd,contentEnd} from './edits.ts';
{const clip={id:'a',start:2,trim:1,duration:4,speed:1};
 const left=trimStart(clip,3,24);assert.equal(left.start,3);assert.equal(left.trim,2);assert.equal(left.duration,3);
 const back=trimStart(clip,0,24);assert.equal(back.start,1);assert.equal(back.trim,0);assert.equal(back.duration,5);
 const tiny=trimStart(clip,10,24);assert.ok(tiny.duration>=1/24-1e-9&&tiny.start<6);
 assert.equal(trimEnd(clip,8,24).duration,6);assert.equal(trimEnd(clip,8,24,5).duration,5);assert.ok(trimEnd(clip,1,24).duration>0);
 assert.equal(contentEnd({clips:[clip],audio:[{start:0,duration:9}],captions:[{end:3}]}),9);
 assert.equal(contentEnd({clips:[clip],texts:[{end:14}]}),14);
 {const faded={id:'f1',asset_id:'a',start:0,trim:0,duration:6,speed:1,fade_in:2,fade_out:2,transition:'crossfade',transition_duration:1.5};
  const [left,right]=splitClip(faded,3,'f2');
  assert.equal(left.fade_in,2);assert.equal(left.fade_out,0);assert.equal(left.transition,'crossfade');assert.equal(left.transition_duration,1.5);
  assert.equal(right.fade_in,0);assert.equal(right.fade_out,2);assert.equal(right.transition,'');assert.equal(right.transition_duration,0);
  const slim=splitClip({id:'f3',asset_id:'a',start:0,trim:0,duration:4,speed:1,fade_in:3,fade_out:3},1,'f4');
  assert.equal(slim[0].fade_in,1);assert.equal(slim[1].fade_out,3);
  const tStart=trimStart({id:'f5',asset_id:'a',start:0,trim:0,duration:4,speed:1,fade_in:3,fade_out:3,transition_duration:2.5},3,24);
  assert.equal(tStart.duration,1);assert.equal(tStart.fade_in,0.5);assert.equal(tStart.fade_out,0.5);assert.equal(tStart.transition_duration,1);
  const tEnd=trimEnd({id:'f6',asset_id:'a',start:0,trim:0,duration:4,speed:1,fade_in:3,fade_out:3},0.5,24);
  assert.equal(tEnd.duration,0.5);assert.equal(tEnd.fade_in,0.25);assert.equal(tEnd.fade_out,0.25);}
 console.log('Trim checks passed');}
