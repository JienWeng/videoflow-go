import assert from 'node:assert/strict';
import test from 'node:test';
import {errorAction,errorMessage,friendlyError} from './errors.ts';

test('errorMessage reads Error messages and strings, else falls back',()=>{
 assert.equal(errorMessage(new Error('boom')),'boom');
 assert.equal(errorMessage('plain'),'plain');
 assert.equal(errorMessage({message:'shaped'}),'shaped');
 assert.equal(errorMessage(null,'fallback'),'fallback');
 assert.equal(errorMessage(new Error(''),'fallback'),'fallback');
 assert.equal(errorMessage(42,'fallback'),'fallback');
});

test('friendlyError softens known provider failures',()=>{
 assert.equal(friendlyError('request timed out'),'The provider took too long to respond — try again.');
 assert.equal(friendlyError(new Error('429: Too Many Requests')),'Rate limited by the provider — wait a moment and retry.');
 assert.equal(friendlyError('Insufficient balance'),'The provider account is out of credit/quota — check balance or billing in Settings.');
 assert.equal(friendlyError('HTTP 402 Payment Required'),'The provider account is out of credit/quota — check balance or billing in Settings.');
 assert.equal(friendlyError('401: bad api key'),'Provider rejected the API key — check AI connections in Settings.');
 assert.equal(friendlyError('content policy violation'),'The prompt was blocked by the provider content filter.');
 assert.equal(friendlyError('ECONNREFUSED'),'Network error reaching the provider — check the connection.');
});

test('friendlyError respects status-code word boundaries',()=>{
 assert.equal(friendlyError('Job 5000 failed'),'Job 5000 failed');
 assert.equal(friendlyError('Asset 4012 missing'),'Asset 4012 missing');
 assert.equal(friendlyError('Clip 4020 skipped'),'Clip 4020 skipped');
});

test('friendlyError keeps unknown text, capped, and uses the fallback when empty',()=>{
 assert.equal(friendlyError('  odd failure  '),'odd failure');
 assert.equal(friendlyError('x'.repeat(200)),'x'.repeat(157)+'…');
 assert.equal(friendlyError(null),'Something went wrong (no detail provided).');
 assert.equal(friendlyError('',"Couldn't render"),"Couldn't render");
});

test('errorAction maps recoverable errors to targeted navigation actions',()=>{
 assert.deepEqual(errorAction({message:'Request exists',code:'interrupted_request'}),{
  label:'Review interrupted request',
  href:'/settings#advanced'
 });
 assert.deepEqual(errorAction({message:'Request exists',code:'interrupted_request',recovery_url:'/render?job=1'}),{
  label:'Review interrupted request',
  href:'/render?job=1'
 });
 assert.deepEqual(errorAction('Claude Code is signed out'),{
  label:'Open AI setup',
  href:'/settings#ai'
 });
 assert.deepEqual(errorAction('No local session ready'),{
  label:'Open AI setup',
  href:'/settings#ai'
 });
 assert.deepEqual(errorAction('Provider returned 402 no balance'),{
  label:'Open Settings',
  href:'/settings#providers'
 });
 assert.deepEqual(errorAction('Service did not accept this key'),{
  label:'Open Settings',
  href:'/settings#providers'
 });
 assert.equal(errorAction('unexpected EOF'),null);
});
