<script lang="ts">
  import { errorAction, errorMessage } from '$lib/errors';
  import { randomId } from '$lib/ids';
  import { editHref, editOutputHref, editSceneHref } from '$lib/editor/links';
  import { editChanges } from '$lib/composition/proposals';
  import StyleReference from '$lib/brief/StyleReference.svelte';
  import * as Dialog from '$lib/components/ui/dialog';
  import FinishCost from '$lib/costs/FinishCost.svelte';
  import ScenesCard from './ScenesCard.svelte';
  import VideoSwitchCard from './VideoSwitchCard.svelte';
  import StuckVideo from '$lib/production/StuckVideo.svelte';
  import SelfCheck from '$lib/selfcheck/SelfCheck.svelte';
  import { upload as apiUpload } from '$lib/api';
  import { directorEngineName } from '$lib/director/session-state';
  import type { Op } from '$lib/ops';
  import type { ApiGraph } from '$lib/canvas/transform';
  import type { CompositionManifest } from '$lib/composition/types';
  import type {
    Asset,
    Character,
    DirectorSession,
    DirectorStatus,
    DirectorTurn,
    EnsuredSession,
    OpStarted,
    Project,
    ProjectProgress,
    SceneProgress,
    SelfCheckFlag,
    ProjectStylePreset,
    StageMap,
    StyleFields,
    StyleGuide
  } from '$lib/api-types';
  import type {
    ChatCapabilities,
    ChatIntent,
    ChatOptions,
    ChatProjectState,
    ChatReply,
    ChatReview,
    RunContext,
    SpecialistResult,
    StuckCheck
  } from './types';
  // Auto: the assistant carries out free planning steps itself. Manual: every step waits for a click.
  // Full auto: after one confirmation the app also renders, edits and exports the video.
  type Mode = 'manual' | 'auto' | 'full';
  let mode = $state<Mode>('manual');
  try {
    const saved = localStorage.getItem('videoflow.chat.mode');
    mode =
      saved === 'auto' || saved === 'full'
        ? saved
        : localStorage.getItem('videoflow.chat.auto') === '1'
          ? 'auto'
          : 'manual';
  } catch {}
  const autoMode = $derived(mode !== 'manual');
  function setMode(next: Mode) {
    mode = next;
    try {
      localStorage.setItem('videoflow.chat.mode', next);
    } catch {}
  }
  let checkpoints = $state<boolean>(true);
  try {
    const savedCheckpoints = localStorage.getItem('videoflow.chat.checkpoints');
    if (savedCheckpoints === '0' || savedCheckpoints === 'false') checkpoints = false;
  } catch {}
  function setCheckpoints(next: boolean) {
    checkpoints = next;
    try {
      localStorage.setItem('videoflow.chat.checkpoints', next ? '1' : '0');
    } catch {}
  }
  // Make scene videos hands-free on the server: finish a story (render every scene, join,
  // caption and export) or make the videos of chosen scenes side by side.
  // character_pictures: Full auto first makes the missing reference pictures of the scenes' cast.
  // full_auto: the run checks the pictures before any video and the clips after (self-check).
  type VideoRun = {
    script_id?: string;
    scene_ids?: string[];
    videos_only?: boolean;
    keyframes_only?: boolean;
    join_only?: boolean;
    resync_export?: boolean;
    character_pictures?: boolean;
    reference_assets?: boolean;
    confirm_visuals?: boolean;
    confirm_export?: boolean;
    ai_edit?: boolean;
  };
  let stoppingOps = $state(false);
  async function stopAutopilotOp(m: Msg) {
    const id = m.autopilotOp;
    if (!id || m.cancellingOp) return;
    m.cancellingOp = true;
    m.text = 'Stopping run cleanly and saving completed work…';
    try {
      await cancelOp(id, { cancelRenderJobs: true });
    } catch (e) {
      m.cancellingOp = false;
      m.warnings = [...(m.warnings ?? []), `Could not stop run: ${errorMessage(e)}`];
    }
  }
  async function stopRunningOps() {
    if (stoppingOps) return;
    const targets = messages.filter(m => m.op?.status === 'running' && (m.autopilotOp || m.op?.serverOpId));
    if (!targets.length) return;
    stoppingOps = true;
    try {
      for (const m of targets) {
        if (m.autopilotOp) {
          await stopAutopilotOp(m);
        } else if (m.op?.serverOpId) {
          m.cancellingOp = true;
          await cancelOp(m.op.serverOpId, { cancelRenderJobs: true });
        }
      }
    } finally {
      stoppingOps = false;
    }
  }
  function confirmCheckpointRun(m: Msg) {
    if (m.checkpointConfirmed || !m.run) return;
    m.checkpointConfirmed = true;
    if (m.checkpoint === 'visuals_ready') {
      void startVideos({
        ...m.run,
        confirm_visuals: false,
        confirm_export: m.run.videos_only ? false : checkpoints
      });
      return;
    }
    if (m.checkpoint === 'clips_ready' && m.run.script_id) {
      void startVideos({
        script_id: m.run.script_id,
        join_only: true
      });
      return;
    }
    if (m.checkpoint === 'steered_pause') {
      void startVideos({ ...m.run });
    }
  }
  async function applyAutopilotOutcome(m: Msg, op: Op) {
    const rj = op.result_json ?? {};
    m.cancellingOp = false;
    m.activity = stripStaleAutopilotActivity(m.activity);
    if (rj.history) {
      m.opProgress = {
        phase: rj.phase ?? m.opProgress?.phase,
        step: rj.step ?? m.opProgress?.step,
        total_steps: rj.total_steps ?? m.opProgress?.total_steps,
        stage: rj.stage ?? m.opProgress?.stage,
        history: rj.history
      };
    }
    if (Array.isArray(rj.photos) && rj.photos.length) m.photos = rj.photos;
    if (Array.isArray(rj.references) && rj.references.length) m.references = rj.references;
    if (Array.isArray(rj.clips) && rj.clips.length) m.clips = rj.clips;
    if (typeof rj.voice_warning === 'string' && rj.voice_warning) {
      m.warnings = [...(m.warnings ?? []).filter(w => w !== rj.voice_warning), rj.voice_warning];
    }
    if (op.status === 'canceled') {
      if (m.op) {
        m.op.status = 'done';
        m.op.detail = 'Stopped by user';
      }
      m.text = rj.summary ?? op.error ?? 'Stopped by user. Everything already created was saved.';
      m.chips = [
        { label: 'View Story', href: '/?view=story' },
        { label: 'Review Assets', href: '/library?tab=media' }
      ];
      if (m.run && !messages.some(x => x.role === 'assistant' && x.text === 'Edit anything above, or resume when ready.')) {
        messages.push({
          role: 'assistant',
          text: 'Edit anything above, or resume when ready.',
          intent: m.run.keyframes_only && m.run.script_id
            ? { action: 'generate_storyboards', script_id: m.run.script_id }
            : m.run.videos_only
              ? {
                  action: 'render_scenes',
                  scene_ids: m.run.scene_ids,
                  scenes: (m.run.scene_ids ?? []).map(id => ({ id, title: '' }))
                }
              : { action: 'finish_video', script_id: m.run.script_id }
        });
      }
      await onmutate?.();
      void refreshChips();
      return;
    }
    if (op.status === 'succeeded' && rj.awaiting_confirmation) {
      if (m.op) m.op.status = 'done';
      m.checkpoint = rj.checkpoint ?? (rj.phase === 'confirm_export' ? 'clips_ready' : 'visuals_ready');
      m.checkpointConfirmed = false;
      m.text = rj.summary ?? 'Stage complete. Inspect the results below and confirm to continue.';
      m.chips =
        m.checkpoint === 'clips_ready'
          ? [
              { label: 'Edit video', href: `/?view=edit&script_id=${encodeURIComponent(rj.script_id ?? '')}` },
              { label: 'All videos', href: '/render' }
            ]
          : [
              { label: 'Review in Story', href: '/?view=story' },
              { label: 'Review Library', href: '/library?tab=media' }
            ];
      await onmutate?.();
      void refreshChips();
      return;
    }
    if (rj.needs_review) {
      // Full auto's clip check flagged something: nothing is re-made by itself; ask.
      if (m.op) m.op.status = 'done';
      m.text = rj.summary ?? 'The videos are made. The check found something worth a look before going on.';
      m.chips = [{ label: 'Review & approve clips', href: '/render' }];
      if (!messages.some(x => x.role === 'assistant' && x.selfChecks?.length && x.text.startsWith('Here is what the check saw.'))) {
        messages.push({
          role: 'assistant',
          text: 'Here is what the check saw. Re-rendering uses video credits, so it is your call.',
          intent: { action: 'unknown', decision: rj.decision } as ChatIntent,
          selfChecks: rj.self_check ?? []
        });
      }
      await onmutate?.();
      void refreshChips();
      return;
    }
    if (op.status === 'succeeded' && rj.keyframes_only) {
      if (m.op) m.op.status = 'done';
      m.photos = (rj.photos as Msg['photos']) ?? [];
      m.text = `${rj.summary ? rj.summary + ' ' : ''}Review or tweak each scene photo below or in Story before spending video credits.`;
      m.chips = [{ label: 'Review in Story', href: '/?view=story' }];
      const nextScript = (rj.script_id as string | undefined) || m.run?.script_id;
      if (nextScript && !messages.some(x => x.intent?.action === 'finish_video' && x.intent.script_id === nextScript && !x.dismissed)) {
        messages.push({
          role: 'assistant',
          text: 'Ready to turn these scene photos into the final video?',
          intent: { action: 'finish_video', script_id: nextScript }
        });
      } else if (
        !nextScript &&
        m.run?.scene_ids?.length &&
        !messages.some(x => x.intent?.action === 'render_scenes' && !x.dismissed)
      ) {
        messages.push({
          role: 'assistant',
          text: 'Ready to make videos for these scenes?',
          intent: {
            action: 'render_scenes',
            scene_ids: m.run.scene_ids,
            scenes: m.run.scene_ids.map(id => ({ id, title: '' }))
          }
        });
      }
      await onmutate?.();
      void refreshChips();
      return;
    }
    if (op.status === 'succeeded' && rj.videos_only) {
      if (m.op) m.op.status = 'done';
      const titles = (rj.scene_titles ?? []).map(t => `“${t}”`).join(', ');
      m.text = `The videos are ready for ${titles}. ${rj.summary ? rj.summary + ' ' : ''}Say “finish the video” when you want them joined and exported.`;
      m.chips = [
        { label: 'Edit video', href: '/?view=edit' },
        { label: 'All videos', href: '/render' }
      ];
      await onmutate?.();
      void refreshChips();
      return;
    }
    if (op.status === 'succeeded') {
      if (m.op) m.op.status = 'done';
      m.video = rj.video_url;
      let aiEditNote = '';
      if (rj.ai_edit) {
        const ae = rj.ai_edit;
        const who = ae.engine ? `${directorEngineName(ae.engine)} subagent` : 'AI editor subagent';
        const skills = ae.skills?.length ? ` (${ae.skills.join(', ')})` : '';
        if (ae.status === 'accepted') {
          const detail = ae.changes?.length ? ae.changes.join(', ') : ae.summary;
          aiEditNote = ` ${who}${skills} applied polish${detail ? `: ${detail}.` : '.'}`;
        } else if (ae.status === 'rejected' || ae.status === 'failed') {
          aiEditNote = ` ${who}${skills} proposal was not kept${ae.reason ? ` (${ae.reason})` : ''}; exported the joined cut as-is.`;
        } else if (ae.status === 'skipped') {
          aiEditNote = ` ${who} skipped${ae.reason ? ` (${ae.reason})` : ''}.`;
        }
      }
      m.text = `Your video is ready. ${rj.summary ? rj.summary + ' ' : ''}${aiEditNote ? aiEditNote + ' ' : ''}Watch it here, download it, or open it in the editor to change anything.`;
      m.chips = [
        { label: 'Edit this video', href: `/?view=edit&script_id=${encodeURIComponent(rj.script_id ?? '')}` },
        { label: 'All videos', href: '/render' }
      ];
      await onmutate?.();
      void refreshChips();
      return;
    }
    if (m.op) {
      m.op.status = 'failed';
      m.op.detail = op.error ?? 'stopped';
    }
    m.text = (op.error ?? 'The video could not be finished.') + ' Everything made so far is kept.' + (rj.summary ? ' ' + rj.summary : '');
    m.chips = autopilotFailureChips(op.error);
    if (rj.stuck?.job_id) m.stuck = rj.stuck;
    if (rj.self_check?.length) {
      // The picture check stopped the run before any video: show what it saw, then offer to carry on.
      m.selfChecks = rj.self_check;
      if (m.run && !messages.some(x => x.text === 'Keep the pictures or make them again, then carry on.'))
        messages.push({
          role: 'assistant',
          text: 'Keep the pictures or make them again, then carry on.',
          intent: m.run.videos_only
            ? { action: 'render_scenes', scene_ids: m.run.scene_ids, scenes: (m.run.scene_ids ?? []).map(id => ({ id, title: '' })) }
            : { action: 'finish_video', script_id: m.run.script_id }
        });
    }
  }
  async function watchAutopilot(m: Msg) {
    const id = m.autopilotOp;
    if (!id) return;
    const generation = conversationGeneration;
    let wakeup: (() => void) | null = null;
    const unsubscribe = subscribeJobs(ev => {
      if (ev.op_id !== id || generation !== conversationGeneration) return;
      if (ev.stage || ev.phase || ev.step) {
        m.opProgress = {
          phase: ev.phase ?? m.opProgress?.phase,
          step: ev.step ?? m.opProgress?.step,
          total_steps: ev.total_steps ?? m.opProgress?.total_steps,
          stage: ev.stage ?? m.opProgress?.stage,
          history: m.opProgress?.history
        };
        if (ev.stage) m.text = ev.stage + '…';
      }
      wakeup?.();
    });
    try {
      for (let i = 0; i < 900; i++) {
        if (generation !== conversationGeneration) return;
        let op: Op;
        try {
          op = await get<Op>('/ops/' + encodeURIComponent(id));
        } catch {
          await new Promise<void>(r => {
            wakeup = r;
            setTimeout(r, 3000);
          });
          wakeup = null;
          continue;
        }
        if (generation !== conversationGeneration) return;
        const rj = op.result_json ?? {};
        if (op.status !== 'running') {
          await applyAutopilotOutcome(m, op);
          return;
        }
        if (rj.stage || rj.phase || rj.step || rj.history) {
          m.opProgress = {
            phase: rj.phase ?? m.opProgress?.phase,
            step: rj.step ?? m.opProgress?.step,
            total_steps: rj.total_steps ?? m.opProgress?.total_steps,
            stage: rj.stage ?? m.opProgress?.stage,
            history: rj.history ?? m.opProgress?.history
          };
        }
        if (rj.stage) m.text = rj.stage + '…';
        await new Promise<void>(r => {
          wakeup = r;
          setTimeout(r, 3000);
        });
        wakeup = null;
      }
      if (m.op) m.op.status = 'done';
      m.text = 'Still working in the background. You can keep chatting, or ask me how the videos are doing in a minute.';
      m.chips = [
        { label: 'Check status', send: 'Check how my video run is doing right now.' },
        { label: 'Open My videos', href: '/render' }
      ];
    } finally {
      unsubscribe();
    }
  }
  async function reconcileAutopilotOps() {
    const generation = conversationGeneration;
    try {
      const project = await get<Project | null>('/projects/active');
      if (!project?.id || generation !== conversationGeneration) return;
      const ops = await get<Op[] | null>(`/ops?project_id=${encodeURIComponent(project.id)}&kind=autopilot&limit=5`);
      if (generation !== conversationGeneration || !Array.isArray(ops) || !ops.length) return;
      const byId = new Map(ops.map(op => [op.id, op]));
      for (const m of messages) {
        if (!isStaleAutopilotMessage(m)) continue;
        let op = m.autopilotOp ? byId.get(m.autopilotOp) : ops[0];
        if (!op && m.autopilotOp) {
          op = await get<Op>('/ops/' + encodeURIComponent(m.autopilotOp)).catch(() => undefined);
        }
        if (generation !== conversationGeneration || !op) continue;
        const label =
          m.op?.label ||
          (op.result_json?.keyframes_only
            ? 'Making scene photos'
            : op.result_json?.videos_only
              ? 'Making scene videos'
              : 'Finishing your video');
        m.activity = stripStaleAutopilotActivity(m.activity);
        m.autopilotOp = op.id;
        if (op.status === 'running') {
          m.op = { id: op.id, label, status: 'running' };
          if (op.result_json) {
            m.opProgress = {
              phase: op.result_json.phase,
              step: op.result_json.step,
              total_steps: op.result_json.total_steps,
              stage: op.result_json.stage,
              history: op.result_json.history
            };
          }
          if (op.result_json?.stage) m.text = op.result_json.stage + '…';
          void watchAutopilot(m);
        } else {
          if (!m.op) m.op = { id: op.id, label, status: 'running' };
          await applyAutopilotOutcome(m, op);
        }
      }
      const latest = ops[0];
      if (latest?.status === 'running' && !messages.some(m => m.autopilotOp === latest.id)) {
        const label = latest.result_json?.keyframes_only
          ? 'Making scene photos'
          : latest.result_json?.videos_only
            ? 'Making scene videos'
            : 'Finishing your video';
        messages.push({
          role: 'assistant',
          text: (latest.result_json?.stage ?? 'Working on your video') + '…',
          autopilotOp: latest.id,
          op: { id: latest.id, label, status: 'running' },
          ...(latest.result_json
            ? {
                opProgress: {
                  phase: latest.result_json.phase,
                  step: latest.result_json.step,
                  total_steps: latest.result_json.total_steps,
                  stage: latest.result_json.stage,
                  history: latest.result_json.history
                }
              }
            : {})
        });
        void watchAutopilot(messages[messages.length - 1]);
      }
    } catch {
      /* Reconciliation stays non-fatal if /ops is momentarily unavailable. */
    }
  }
  async function startVideos(run: VideoRun, onAccepted?: () => void) {
    const key = run.keyframes_only
      ? 'photos:' + (run.script_id ?? (run.scene_ids ?? []).join(','))
      : run.join_only
        ? 'join:' + run.script_id
        : run.videos_only
          ? 'scenes:' + (run.scene_ids ?? []).join(',')
          : 'story:' + run.script_id;
    if (messages.some(m => m.autopilotScript === key && m.op?.status === 'running')) return;
    onAccepted?.();
    const shouldConfirmVisuals =
      !run.join_only &&
      !run.keyframes_only &&
      (run.confirm_visuals !== undefined ? run.confirm_visuals : checkpoints && mode === 'full');
    const shouldConfirmExport =
      !run.join_only &&
      !run.keyframes_only &&
      !run.videos_only &&
      (run.confirm_export !== undefined ? run.confirm_export : checkpoints);
    const prepareRefs =
      !!run.keyframes_only || shouldConfirmVisuals || !!run.character_pictures || (!run.join_only && mode === 'full');
    const includeAIEdit =
      mode !== 'manual' && !run.videos_only && !run.keyframes_only && run.ai_edit !== false;
    const effectiveRun: VideoRun = {
      ...run,
      ...(prepareRefs ? { character_pictures: true, reference_assets: true } : {}),
      ...(shouldConfirmVisuals ? { confirm_visuals: true } : {}),
      ...(shouldConfirmExport ? { confirm_export: true } : {}),
      ...(includeAIEdit ? { ai_edit: true } : {}),
      ...(mode === 'full' && !run.join_only ? { character_pictures: true, reference_assets: true } : {})
    };
    const m: Msg = run.keyframes_only
      ? {
          role: 'assistant',
          text: 'Starting: preparing cast & location reference images and opening scene photos (no video credits)…',
          op: { id: randomId(), label: 'Preparing visuals & references', status: 'running' },
          autopilotScript: key,
          run: effectiveRun
        }
      : run.join_only
        ? {
            role: 'assistant',
            text: includeAIEdit
              ? 'Starting: joining approved clips, delegating polish to the AI editor subagent (HyperFrames & earshot skills), and exporting final video…'
              : 'Starting: joining approved clips, adding captions, and exporting final video…',
            op: { id: randomId(), label: 'Exporting final video', status: 'running' },
            autopilotScript: key,
            run: effectiveRun
          }
        : shouldConfirmVisuals
          ? {
              role: 'assistant',
              text: 'Step 1: preparing & auditing reference images and scene visuals before video rendering…',
              op: { id: randomId(), label: 'Preparing visuals for confirmation', status: 'running' },
              autopilotScript: key,
              run: effectiveRun
            }
          : run.videos_only
            ? {
                role: 'assistant',
                text: 'Starting: making the scene videos side by side…',
                op: { id: randomId(), label: 'Making scene videos', status: 'running' },
                autopilotScript: key,
                run: effectiveRun
              }
            : {
                role: 'assistant',
                text: 'Starting: making the video for every scene…',
                op: { id: randomId(), label: 'Finishing your video', status: 'running' },
                autopilotScript: key,
                run: effectiveRun
              };
    messages.push(m);
    const live = messages[messages.length - 1];
    try {
      const started = await post<OpStarted>('/autopilot/finish?background=true', {
        ...effectiveRun,
        ...(mode === 'full' ? { full_auto: true } : {})
      });
      live.autopilotOp = started.op_id;
      void watchAutopilot(live);
    } catch (e) {
      const errMsg = errorMessage(e);
      if (live.op) {
        live.op.status = 'failed';
        live.op.detail = errMsg;
      }
      live.text = (run.keyframes_only ? 'Could not start making scene photos. ' : 'Could not start making the videos. ') + errMsg;
      live.chips = /storyboard|scene photo|opening photo/i.test(errMsg)
        ? [
            { label: 'Make scene photos first', send: 'Make opening scene photos for this story first.' },
            { label: 'Open Scenes', href: '/scenes' }
          ]
        : autopilotFailureChips(errMsg);
    }
  }
  const startAutopilot = (scriptId: string, onAccepted?: () => void) =>
    scriptId ? startVideos({ script_id: scriptId }, onAccepted) : undefined;
  const startKeyframes = (scriptId: string, onAccepted?: () => void) =>
    scriptId ? startVideos({ script_id: scriptId, keyframes_only: true, character_pictures: true }, onAccepted) : undefined;
  const startScenes = (ids: string[], onAccepted?: () => void) =>
    ids.length ? startVideos({ scene_ids: ids, videos_only: true }, onAccepted) : undefined;
  // Once the scene a run stopped on is settled, offer to carry on with the same run.
  function offerResume(m: Msg, check: StuckCheck) {
    const run = m.run;
    m.stuck = undefined;
    void onmutate?.();
    void refreshChips();
    if (!run) return;
    const text =
      check.outcome === 'failed'
        ? 'That scene can be made again now. Carry on when you are ready.'
        : 'Nothing is lost: that video is being saved. Carry on when you are ready.';
    messages.push({
      role: 'assistant',
      text,
      intent: run.videos_only
        ? {
            action: 'render_scenes',
            scene_ids: run.scene_ids,
            scenes: (run.scene_ids ?? []).map(id => ({ id, title: '' }))
          }
        : { action: 'finish_video', script_id: run.script_id }
    });
  }
  // After a waiting video is settled as not made, offer to make that scene again (a priced card, not a planner turn).
  function offerMakeAgain(check: StuckCheck, title: string) {
    if (check.outcome !== 'failed' || !check.scene_id) return;
    messages.push({
      role: 'assistant',
      text: `“${title || 'This scene'}” can be made again now.`,
      intent: {
        action: 'render_scenes',
        scene_ids: [check.scene_id],
        scenes: [{ id: check.scene_id, title: title || 'This scene' }]
      }
    });
  }
  let referenceOpen = $state(false);
  let referenceURL = $state('');
  // Media pasted, dropped, picked or linked into the next message.
  type Attached = { id: string; name: string; kind: string; file_path: string };
  const ATTACH_MAX = 4;
  let attachments = $state<Attached[]>([]),
    attaching = $state(0),
    attachError = $state(''),
    dragging = $state(false);
  const attachKind = (path: string, mime = '') => {
    if (mime.startsWith('image/') || /\.(png|jpe?g|gif|webp)$/i.test(path)) return 'image';
    if (mime.startsWith('audio/') || /\.(mp3|wav|m4a|ogg|flac|aac|opus)$/i.test(path)) return 'audio';
    return 'video';
  };
  function attached(asset: Asset, mime = '') {
    if (attachments.some(a => a.id === asset.id)) return;
    attachments = [
      ...attachments,
      { id: asset.id, name: asset.name, kind: attachKind(asset.file_path ?? '', mime), file_path: asset.file_path }
    ];
  }
  function attachExistingAsset(item: { id: string; label: string }) {
    if (attachments.some(a => a.id === item.id)) return;
    const node = graphData?.nodes?.find(n => n.id === item.id);
    const filePath = String(node?.data?.file_path ?? '');
    const assetType = String(node?.data?.asset_type ?? '');
    const kind = assetType.startsWith('audio') ? 'audio' : attachKind(filePath);
    attachments = [...attachments, { id: item.id, name: item.label, kind, file_path: filePath }];
  }
  async function attachFiles(files: Iterable<File>) {
    attachError = '';
    for (const file of files) {
      if (attachments.length + attaching >= ATTACH_MAX) {
        attachError = `You can attach up to ${ATTACH_MAX} files to one message.`;
        break;
      }
      const isSupportedMime =
        /^image\/(png|jpeg|gif|webp)$|^video\/(mp4|quicktime|webm)$|^audio\/(mpeg|mp3|wav|x-wav|mp4|m4a|ogg|webm|flac|aac|opus)$/i.test(
          file.type
        );
      const isSupportedExt = /\.(png|jpe?g|gif|webp|mp4|mov|webm|mp3|wav|m4a|ogg|flac|aac|opus)$/i.test(file.name);
      if (!isSupportedMime && !isSupportedExt) {
        attachError = 'Attach a picture (PNG, JPEG, GIF, WebP), video (MP4, MOV, WebM), or audio (MP3, WAV, M4A, OGG).';
        continue;
      }
      if (file.size > 50 * 1024 * 1024) {
        attachError = `${file.name || 'That file'} is larger than 50 MB.`;
        continue;
      }
      attaching++;
      try {
        const data = new FormData();
        const ext = (
          {
            'image/png': '.png',
            'image/jpeg': '.jpg',
            'image/gif': '.gif',
            'image/webp': '.webp',
            'video/mp4': '.mp4',
            'video/quicktime': '.mov',
            'video/webm': '.webm',
            'audio/mpeg': '.mp3',
            'audio/mp3': '.mp3',
            'audio/wav': '.wav',
            'audio/x-wav': '.wav',
            'audio/mp4': '.m4a',
            'audio/m4a': '.m4a',
            'audio/ogg': '.ogg',
            'audio/webm': '.webm',
            'audio/flac': '.flac',
            'audio/aac': '.aac',
            'audio/opus': '.opus'
          } as Record<string, string>
        )[file.type] ?? '';
        const fallbackKind = attachKind(file.name, file.type);
        data.append('file', file, /\.[a-z0-9]{2,5}$/i.test(file.name) ? file.name : `pasted-${Date.now()}${ext}`);
        data.append('type', fallbackKind === 'audio' ? 'audio_reference' : 'other');
        attached(await apiUpload<Asset>('/assets/upload', data), file.type);
      } catch (e) {
        attachError = `Couldn't add ${file.name || 'that file'}. ${errorMessage(e)}`;
      } finally {
        attaching--;
      }
    }
  }
  async function attachLink(url: string) {
    if (attachments.length + attaching >= ATTACH_MAX) {
      attachError = `You can attach up to ${ATTACH_MAX} files to one message.`;
      return false;
    }
    attachError = '';
    attaching++;
    try {
      attached(await post<Asset>('/assets/import-link', { url }));
      return true;
    } catch (e) {
      attachError = errorMessage(e).replace(/^\d+:\s*/, '');
      return false;
    } finally {
      attaching--;
    }
  }
  function onComposerPaste(e: ClipboardEvent) {
    const files = [...(e.clipboardData?.files ?? [])];
    if (files.length) {
      e.preventDefault();
      void attachFiles(files);
      return;
    }
    const text = (e.clipboardData?.getData('text/plain') ?? '').trim();
    // A bare link pasted on its own is fetched and attached; the text stays if that fails.
    if (/^https:\/\/\S+$/i.test(text)) {
      e.preventDefault();
      void attachLink(text).then(ok => {
        if (!ok) input = (input ? input + ' ' : '') + text;
      });
    }
  }
  function onComposerDrop(e: DragEvent) {
    dragging = false;
    if (!e.dataTransfer) return;
    const files = [...e.dataTransfer.files];
    if (files.length) {
      e.preventDefault();
      void attachFiles(files);
      return;
    }
    const link = (e.dataTransfer.getData('text/uri-list') || e.dataTransfer.getData('text/plain')).trim().split(/\s+/)[0];
    if (/^https:\/\/\S+$/i.test(link ?? '')) {
      e.preventDefault();
      void attachLink(link);
    }
  }
  function referenceSaved(preset: ProjectStylePreset, style: StyleFields) {
    referenceOpen = false;
    input = '';
    const current = activeCreativeBrief()
      ? [...messages].reverse().find(m => m.intent?.action === 'generate_script' && !m.dismissed)
      : undefined;
    if (current?.intent) {
      const brief = { ...activeCreativeBrief(), style_preset_id: preset.id, style_fingerprint: preset.fingerprint };
      current.intent = { ...current.intent, creation_brief: brief };
      void send('Use the saved project reference style for this story and keep my other choices.');
    } else {
      messages.push({
        role: 'assistant',
        text: `Reference style saved: ${style.name}. ${style.style_prompt} Tell me your story idea and we can use this project style.`
      });
      reusePrompt('Help me plan a story using the project reference style: ');
    }
  }
  import { completeSceneRenders } from '$lib/production/completion';
  import { conversationTurns, conversationView } from './history';
  import { answerChips, assumptionLine, decisionLabel, isAsking, normalizeDecision, rejectionKey } from './decision';
  import {
    autopilotFailureChips,
    isStaleAutopilotMessage,
    restoredTurnDecision,
    reviewFindingsCount,
    stageNextChip,
    stripStaleAutopilotActivity
  } from './resume';
  import type { DecisionAnswer, ProjectDecision } from './types';
  import { subscribeJobs } from '$lib/sse';
  import { cancelOp, runBackgroundOp } from '$lib/ops';
  import { workflowNext, storyReferencesApproved, hasPendingSceneReferences } from './workflow';
  import { protectDraft } from '$lib/protect-draft';
  import { onMount, tick } from 'svelte';
  import { API_BASE, APIError, del, get, mediaUrl, post, put, thumbUrl } from '$lib/api';
  import { A2UIRunError, A2UIUnavailable, CARD_RESULT_ACTION, CARD_ID, REPLY_ACTION, actionEvent, localSurface, runA2UI, stepsActivity } from '$lib/a2ui/a2ui';
  import type { Surface } from '$lib/a2ui/a2ui';
  import A2UINode from '$lib/a2ui/A2UINode.svelte';
  import ActionCard from '$lib/chat/ActionCard.svelte';
  import PlanCard from '$lib/chat/PlanCard.svelte';
  import { EXTENDED_PLAN_ACTIONS, nextQueuedMessage, shouldAutoRunPlan } from './policy';
  import ChatComposer, { type MentionItem } from '$lib/chat/ChatComposer.svelte';
  import ChatEditProposal from '$lib/chat/ChatEditProposal.svelte';
  import Response from '$lib/components/ai-elements/response/response.svelte';
  import { Button } from '$lib/components/ui/button';
  import * as Tooltip from '$lib/components/ui/tooltip';
  import * as Message from '$lib/components/ui/message';
  import * as Bubble from '$lib/components/ui/bubble';
  import * as MessageScroller from '$lib/components/ui/message-scroller';
  import ScrollFollow from './ScrollFollow.svelte';
  import * as Trace from '$lib/components/ui/trace';
  import * as Marker from '$lib/components/ui/marker';
  import ActivityView from './ActivityView.svelte';
  import { normalizeActivity } from './activity';
  import LoaderCircle from '@lucide/svelte/icons/loader-circle';
  import ArrowUpRight from '@lucide/svelte/icons/arrow-up-right';
  import MessageSquare from '@lucide/svelte/icons/message-square';
  import X from '@lucide/svelte/icons/x';
  import PenLine from '@lucide/svelte/icons/pen-line';
  import TriangleAlert from '@lucide/svelte/icons/triangle-alert';
  import Crosshair from '@lucide/svelte/icons/crosshair';
  import RotateCcw from '@lucide/svelte/icons/rotate-ccw';
  import Wrench from '@lucide/svelte/icons/wrench';
  import ListChecks from '@lucide/svelte/icons/list-checks';
  import Download from '@lucide/svelte/icons/download';
  import Pencil from '@lucide/svelte/icons/pencil';
  import Bookmark from '@lucide/svelte/icons/bookmark';
  import BookmarkCheck from '@lucide/svelte/icons/bookmark-check';
  import CornerDownLeft from '@lucide/svelte/icons/corner-down-left';
  import ArrowRight from '@lucide/svelte/icons/arrow-right';
  import Sparkles from '@lucide/svelte/icons/sparkles';
  import Square from '@lucide/svelte/icons/square';
  import Check from '@lucide/svelte/icons/check';
  import IconTip from './IconTip.svelte';

  /**
   * Next-step chip: `send` posts the message immediately, `fill` pre-fills the
   * prompt input for the user to finish (e.g. refine instructions), `href`
   * links to a page.
   */
  interface Chip {
    label: string;
    send?: string;
    fill?: string;
    href?: string;
    focusId?: string;
  }

  /** In-chat progress row for a background op (storyboard/assets/shots). */
  interface OpProgress {
    id: string;
    serverOpId?: string;
    label: string;
    status: 'running' | 'done' | 'failed';
    /** Error or restore note shown under the row. */
    detail?: string;
  }

  interface Msg {
    editProposal?: { base: string; manifest: CompositionManifest; changes: string[]; applied?: boolean; error?: string };
    role: 'user' | 'assistant';
    autoRun?: boolean;
    autoExecuted?: boolean;
    autopilotOp?: string;
    autopilotScript?: string;
    video?: string;
    photos?: { scene_id: string; title: string; asset_id?: string; file_path?: string }[];
    references?: { asset_id: string; name: string; kind: string; file_path: string; character_id?: string; scene_ids?: string[] }[];
    clips?: { scene_id: string; title: string; output_id?: string; video_path?: string }[];
    checkpoint?: string;
    checkpointConfirmed?: boolean;
    opProgress?: { phase?: string; step?: number; total_steps?: number; stage?: string; history?: { phase?: string; stage: string; step?: number; at?: string }[] };
    cancellingOp?: boolean;
    /** A video run stopped on a scene the video service never answered about. */
    stuck?: { job_id: string; scene_id?: string; service: string; message: string };
    /** Pictures or clips Full auto's self-check flagged. */
    selfChecks?: SelfCheckFlag[];
    run?: VideoRun;
    attachments?: { id: string; name: string; kind: string; file_path: string }[];
    retry?: string;
    retryAction?: { label: string; href: string } | null;
    cardBusy?: boolean;
    storyOperationId?: string;
    storyStage?: string;
    storyReady?: boolean;
    storyMissingRefs?: { label: string; href: string }[];
    storyCheckError?: string;
    referenceIds?: string[];
    castIds?: string[];
    repairContext?: boolean;
    activity?: unknown[];
    dismissed?: boolean;
    briefSuperseded?: boolean;
    text: string;
    intent?: ChatIntent;
    options?: ChatOptions;
    /** Prerequisite warnings from the backend, shown above the action card. */
    warnings?: string[];
    /** Project-state snapshot from the backend (drives the unknown card). */
    state?: ChatProjectState;
    /** Inline next-step suggestions rendered inside the bubble. */
    chips?: Chip[];
    /** Background-op progress row (spinner → check/cross). */
    op?: OpProgress;
    /** Generated-image thumbnails (storyboard / assets results). */
    thumbs?: { src: string; alt: string }[];
    /** The A2UI surface of this turn (POST /a2ui): the assistant's own interface and
     * the card; running the card reports its result on this surface. */
    surface?: Surface;
    toolReported?: boolean;
  }

  interface SelectedNode {
    id: string;
    kind: string;
    label: string;
  }

  let {
    onfocus,
    onguide,
    onmutate,
    onclear,
    selected = null,
    editing,
    hideExtras = false,
    wide = false
  }: {
    onfocus?: (id: string) => void;
    onguide?: (id: string) => void;
    onmutate?: () => void | Promise<void>;
    onclear?: () => void;
    selected?: SelectedNode | null;
    editing?: { draft: CompositionManifest; selected: string; apply: (draft: CompositionManifest) => void };
    hideExtras?: boolean;
    wide?: boolean;
  } = $props();

  const greeting = (): Msg => ({
    role: 'assistant',
    text: 'Describe your story, or select an item on the canvas and tell me what to change. Review each proposal before running it.'
  });

  let messages = $state<Msg[]>([greeting()]);
  const isEmpty = $derived(messages.length === 1 && messages[0].text === greeting().text);
  let input = $state('');
  protectDraft(() => !!input.trim(), 'You have an unsent message. Discard it and leave?');
  let busy = $state(false);
  let reviewMode = $state(false),
    capabilities = $state<ChatCapabilities | null>(null),
    activeSessionId = $state('');
  let cancelling = $state(false),
    cancelError = $state('');
  let planAbort: AbortController | null = null;
  let turnAbort: AbortController | null = null;
  let suppressAbortNote = false;
  let allowSpeechEdits = $state(false);
  type QueuedChatMessage = { id: string; text: string; attachments: Attached[] };
  let queuedMessages = $state<QueuedChatMessage[]>([]);

  const mentionItems = $derived.by((): MentionItem[] => {
    const out: MentionItem[] = [];
    const seen = new Set<string>();
    for (const n of graphData?.nodes ?? []) {
      const kind = n.type === 'character' || n.type === 'scene' || n.type === 'asset' ? n.type : null;
      if (!kind || seen.has(n.id)) continue;
      seen.add(n.id);
      out.push({ id: n.id, kind, label: n.label || n.id });
    }
    return out;
  });

  function removeQueued(id: string) {
    queuedMessages = queuedMessages.filter(q => q.id !== id);
  }

  async function stopPlanning() {
    if (!busy || cancelling) return;
    const generation = conversationGeneration;
    const id = activeSessionId;
    cancelling = true;
    cancelError = '';
    planAbort?.abort();
    turnAbort?.abort();
    if (!id) {
      if (generation === conversationGeneration) cancelling = false;
      return;
    }
    try {
      await post(`/director/sessions/${id}/cancel`, {});
    } catch (e) {
      if (generation === conversationGeneration) {
        cancelError = `Could not request cancellation: ${errorMessage(e)}`;
      }
    } finally {
      if (generation === conversationGeneration) {
        cancelling = false;
      }
    }
  }

  async function interruptAndSteer() {
    const message = input.trim();
    if (!message || attaching || historyLoading || sessionRequired || historyError) return;
    if (!busy) {
      await send(message);
      return;
    }
    const sent = reviewMode && specialistSupported ? [] : [...attachments];
    input = '';
    if (sent.length) {
      attachments = [];
      attachError = '';
    }
    queuedMessages = [{ id: randomId(), text: message, attachments: sent }, ...queuedMessages];
    suppressAbortNote = true;
    if (pendingOps.length) void stopRunningOps();
    await stopPlanning();
  }
  let checkpointPrompts = $state<string[]>([]);
  const pendingOps = $derived(messages.filter(m => m.op?.status === 'running'));
  function loadCheckpoints(key: string) {
    try {
      const values = JSON.parse(sessionStorage.getItem(key + '.checkpoints') ?? '[]');
      checkpointPrompts = Array.isArray(values) ? values.filter(v => typeof v === 'string').slice(-20) : [];
    } catch {
      checkpointPrompts = [];
    }
  }
  function toggleCheckpoint(m: Msg) {
    checkpointPrompts = checkpointPrompts.includes(m.text)
      ? checkpointPrompts.filter(t => t !== m.text)
      : [...checkpointPrompts, m.text].slice(-20);
    const key = activeSessionId ? 'videoflow.chat.' + activeSessionId : storageKey;
    if (key)
      try {
        sessionStorage.setItem(key + '.checkpoints', JSON.stringify(checkpointPrompts));
      } catch {
        /* checkpoints remain usable for this visit */
      }
  }
  const specialistSupported = $derived(capabilities?.subagents?.supported === true);
  async function refreshCapabilities() {
    const generation = conversationGeneration;
    try {
      const result = await get<ChatCapabilities | null>('/chat/capabilities');
      if (generation !== conversationGeneration) return;
      capabilities = result;
      if (!result?.subagents?.supported) reviewMode = false;
    } catch {
      if (generation === conversationGeneration) {
        capabilities = null;
        reviewMode = false;
      }
    }
  }
  function subagentEvents(list: unknown[]) {
    return normalizeActivity(
      (list ?? [])
        .filter((a): a is SpecialistResult => !!a && typeof a === 'object')
        .map(a => ({
          kind: 'subagent',
          id: a.id,
          title: a.name ?? a.role ?? 'Specialist',
          status: a.status,
          detail: [a.summary, a.error].filter(Boolean).join('\n'),
          suggestions: a.suggestions
        }))
    );
  }
  function messageActivity(m: Msg) {
    return normalizeActivity([
      ...(m.activity ?? []),
      ...(m.op ? [{ kind: 'tool', id: m.op.id, title: m.op.label, status: m.op.status, detail: m.op.detail }] : [])
    ]);
  }
  function reusePrompt(text: string) {
    if (input.trim() && !window.confirm('Replace your current prompt draft?')) return false;
    input = text;
    focusComposer();
    return true;
  }
  function prepareReviewChanges(m: Msg) {
    const notes = normalizeActivity(m.activity)
      .filter(e => e.kind === 'subagent' && e.status === 'done')
      .map(e => [e.title, e.detail, ...e.suggestions].filter(Boolean).join('\n'))
      .join('\n\n');
    if (notes && reusePrompt('Prepare a proposal using this advisory review. Do not run changes yet.\n\n' + notes))
      reviewMode = false;
  }

  /**
   * Follow the user's language for our canned UI copy (hints, the new-story
   * seed): true when the most recent user turn contains CJK characters. The
   * project is bilingual, so this keeps prompts and hints in step with the
   * person typing. Defaults to Chinese — the seeded content is Chinese-first.
   */
  const userPrefersZh = $derived.by(() => {
    for (let i = messages.length - 1; i >= 0; i--) {
      if (messages[i].role !== 'user') continue;
      return /[一-鿿]/.test(messages[i].text);
    }
    return false;
  });

  // ---------------------------------------------------------------------
  // Session persistence: messages survive navigating away from Studio.
  // Keyed per project; restore on mount (last 30), save on every change.
  // ---------------------------------------------------------------------
  let storageKey = $state<string | null>(null);

  /** Drop the non-serializable / refetched parts (state, callbacks live in
   * the template anyway — cards re-render fine from intent + options). */
  function serializableMsg(m: Msg) {
    const {
      role,
      text,
      intent,
      options,
      warnings,
      chips,
      op,
      autopilotOp,
      autopilotScript,
      run,
      video,
      photos,
      references,
      clips,
      checkpoint,
      checkpointConfirmed,
      opProgress,
      stuck,
      selfChecks,
      thumbs,
      retry,
      activity,
      editProposal,
      dismissed,
      briefSuperseded,
      repairContext,
      storyOperationId,
      storyStage,
      storyReady,
      referenceIds,
      castIds,
      surface
    } = m;
    return {
      role,
      text,
      intent,
      options,
      warnings,
      chips,
      op,
      autopilotOp,
      autopilotScript,
      run,
      video,
      photos,
      references,
      clips,
      checkpoint,
      checkpointConfirmed,
      opProgress,
      stuck,
      selfChecks,
      thumbs,
      retry,
      activity: normalizeActivity(activity),
      editProposal,
      dismissed,
      briefSuperseded,
      repairContext,
      storyOperationId,
      storyStage,
      storyReady,
      referenceIds,
      castIds,
      // The surface's layout and card; the shared state and request status are not kept.
      surface: surface && { ...surface, data: { intent: surface.data?.intent, result: surface.data?.result } }
    };
  }

  let conversationGeneration = 0;
  let historyLoading = $state(true),
    historyError = $state(''),
    sessionRequired = $state(false),
    signInNeeded = $state('');
  let switchedNote = $state('');
  async function initPersistence() {
    const generation = ++conversationGeneration;
    historyLoading = true;
    historyError = '';
    sessionRequired = false;
    signInNeeded = '';
    busy = false;
    storageKey = null;
    activeSessionId = '';
    checkpointPrompts = [];
    cancelling = false;
    cancelError = '';
    void refreshCapabilities();
    void refreshDecisions();
    try {
      const status = await get<DirectorStatus>('/director/status');
      if (generation !== conversationGeneration) return;
      if (status.all_text_local) {
        // A conversation on a signed-out AI fails every message; move to a connected one first.
        const ensured = await post<EnsuredSession>('/director/sessions/ensure', {}).catch(() => null);
        if (generation !== conversationGeneration) return;
        switchedNote = ensured?.switched_from
          ? `${directorEngineName(ensured.switched_from)} is signed out, so this chat now uses ${directorEngineName(ensured.session?.engine ?? '')}.`
          : '';
        const sessions = await get<DirectorSession[]>('/director/sessions');
        if (generation !== conversationGeneration) return;
        const session = sessions.find(item => item.selected);
        if (!session) {
          sessionRequired = true;
          messages = [greeting()];
          return;
        }
        signInNeeded =
          status.engines?.find(item => item.engine === session.engine)?.signed_in === false
            ? directorEngineName(session.engine)
            : '';
        activeSessionId = session.id;
        loadCheckpoints('videoflow.chat.' + session.id);
        const turns = await get<DirectorTurn[]>(`/director/sessions/${session.id}/turns`);
        if (generation !== conversationGeneration) return;
        const restored: Msg[] = [];
        for (const turn of conversationTurns(turns)) {
          if (turn.request_json?.user_message) restored.push({ role: 'user', text: turn.request_json.user_message });
          if (turn.kind === 'composition_planner' && turn.status === 'succeeded')
            restored.push({
              role: 'assistant',
              text: 'I prepared an edit proposal. Apply it to the current edit, then save or undo as needed.'
            });
          else if (turn.result_json?.reply) {
            const decision = restoredTurnDecision(turn.result_json);
            restored.push({
              role: 'assistant',
              text: turn.result_json.reply,
              ...(decision ? { intent: { action: 'unknown', decision } } : {}),
              activity: subagentEvents(turn.result_json.subagents ?? [])
            });
          } else if (turn.error) restored.push({ role: 'assistant', text: turn.error });
        }
        const key = 'videoflow.chat.' + session.id;
        let cached: unknown;
        try {
          cached = JSON.parse(sessionStorage.getItem(key) ?? 'null');
        } catch {
          cached = null;
        }
        messages = conversationView(restored, cached);
        if (!messages.length) messages = [greeting()];
        storageKey = key;
        return;
      }
      const project = await get<Project | null>('/projects/active');
      if (generation !== conversationGeneration) return;
      const key = `videoflow.chat.${project?.id ?? 'default'}`;
      try {
        const saved = JSON.parse(sessionStorage.getItem(key) ?? 'null');
        messages =
          Array.isArray(saved) && saved.length
            ? saved
                .slice(-30)
                .map((m: Msg) =>
                  m.op?.status === 'running'
                    ? { ...m, op: { ...m.op, status: 'failed', detail: 'interrupted — check Activity' } }
                    : m
                )
            : [greeting()];
      } catch {
        messages = [greeting()];
      }
      storageKey = key;
      loadCheckpoints(key);
    } catch (e) {
      if (generation === conversationGeneration) historyError = errorMessage(e);
    } finally {
      if (generation === conversationGeneration) historyLoading = false;
    }
  }

  $effect(() => {
    if (!storageKey) return;
    // JSON.stringify reads every nested prop → deep-tracks the messages.
    const json = JSON.stringify(messages.map(serializableMsg));
    try {
      sessionStorage.setItem(storageKey, json);
    } catch {
      /* quota — drop silently, chat still works in-memory */
    }
  });

  function clearChat() {
    messages = [greeting()];
    if (storageKey) {
      try {
        sessionStorage.removeItem(storageKey);
      } catch {
        /* in-memory clear still works */
      }
    }
  }

  /**
   * Called from the command palette ("New story"): seed the composer with a
   * fresh-story prompt in the user's language and focus it, so a new project
   * is one keystroke from a script. We pre-fill rather than auto-send — the
   * user still types the actual idea.
   */
  export function startNewStory() {
    input = userPrefersZh ? 'Write a new story: ' : 'Write a new story: ';
    inputWrapper?.querySelector('textarea')?.focus();
  }

  let graphData = $state<ApiGraph | null>(null);

  // The project's decision log: what the assistant already knows and will not ask again.
  let decisions = $state<ProjectDecision[]>([]);

  // A2UI (POST /a2ui, $lib/a2ui): the chat streams its reply into a surface, shows each
  // phase, keeps the stage map and decision log in step as the surface's /state, and
  // draws the assistant's own interface and the card. On by default; set localStorage
  // videoflow.chat.a2ui to "off" to use POST /chat only. A request that cannot start
  // falls back to POST /chat by itself.
  let a2uiOn = true;
  try {
    a2uiOn = localStorage.getItem('videoflow.chat.a2ui') !== 'off';
  } catch {}
  let stageSummary = $state('');
  let stageData = $state<StageMap | null>(null);
  /** Open requests that follow a card's background op; aborted when the panel goes. */
  const followers = new Set<AbortController>();
  const MAX_FOLLOWERS = 2;
  /** The last shared state taken, so an unchanged one is not taken again. */
  let lastState: unknown = null;

  /** Takes a surface's shared state as the panel's: the decision list and the stage line. */
  function takeState(surface: Surface) {
    const state = surface.data?.state as { stages?: { summary?: string } | null; decisions?: ProjectDecision[] | null } | undefined;
    if (!state || state === lastState) return;
    lastState = state;
    if (Array.isArray(state.decisions)) decisions = state.decisions;
    stageSummary = state.stages?.summary ?? '';
  }

  /** Plans a chat message over A2UI, showing the reply and phases as they stream in;
   * falls back to POST /chat when the request cannot start. A choice picked in the
   * assistant's interface goes as its A2UI action. Resolves with the /chat reply and
   * the turn's surface. */
  async function planTurn(
    body: Record<string, unknown> & { message: string },
    generation: number,
    action?: { surfaceId: string; sourceComponentId: string }
  ): Promise<ChatReply & { surface?: Surface }> {
    const controller = new AbortController();
    planAbort = controller;
    if (!a2uiOn) {
      try {
        return await post<ChatReply>('/chat', body, { signal: controller.signal });
      } finally {
        if (planAbort === controller) planAbort = null;
      }
    }
    let live: Msg | null = null;
    const drop = () => {
      const i = live ? messages.indexOf(live) : -1;
      if (i >= 0) messages.splice(i, 1);
      live = null;
    };
    const request = action
      ? { ...body, ...actionEvent({ name: REPLY_ACTION, ...action, context: { reply: body.message } }) }
      : body;
    try {
      const { surface, result } = (await runA2UI({
        url: `${API_BASE}/a2ui`,
        body: request,
        signal: controller.signal,
        onUpdate: surface => {
          if (generation !== conversationGeneration) return;
          takeState(surface);
          if (!live) {
            messages.push({ role: 'assistant', text: '' });
            live = messages[messages.length - 1];
          }
          live.text = typeof surface.data?.reply === 'string' ? surface.data.reply : '';
          live.activity = normalizeActivity(stepsActivity(surface.data?.steps));
        }
      })) as { surface: Surface; result: ChatReply };
      drop();
      return { ...result, activity: result.activity ?? stepsActivity(surface.data?.steps), surface };
    } catch (e) {
      drop();
      if (controller.signal.aborted) throw e;
      if (e instanceof A2UIUnavailable) return post<ChatReply>('/chat', body, { signal: controller.signal });
      if (e instanceof A2UIRunError) throw new APIError(e.status, e.message, e.code);
      throw e;
    } finally {
      if (planAbort === controller) planAbort = null;
    }
  }

  /** Reports a card the user ran as an A2UI action from the card's component. With a
   * running op the request follows it and keeps the state in step until it ends; past
   * MAX_FOLLOWERS open requests, the op is reported once it settles instead. */
  function reportToolResult(m: Msg | undefined, content: { op_id?: string; status?: string; error?: string }, settled = true) {
    const surface = m?.surface;
    if (!a2uiOn || !m || !surface?.components[CARD_ID] || surface.id.startsWith('local-') || m.toolReported) return;
    if (!settled && followers.size >= MAX_FOLLOWERS) return;
    m.toolReported = true;
    const controller = new AbortController();
    followers.add(controller);
    void runA2UI({
      url: `${API_BASE}/a2ui`,
      body: actionEvent({ name: CARD_RESULT_ACTION, surfaceId: surface.id, sourceComponentId: CARD_ID, context: content }),
      surfaces: { [surface.id]: surface },
      signal: controller.signal,
      onUpdate: next => {
        takeState(next);
        m.surface = next;
      }
    })
      .catch(() => {
        // The card's own progress row shows how the op ended; the state catches up on the next turn.
      })
      .finally(() => followers.delete(controller));
  }

  /** A choice picked in the assistant's interface: sent as the user's next message. */
  function surfaceAction(m: Msg, name: string, sourceComponentId: string, context: Record<string, unknown>) {
    if (name !== REPLY_ACTION || typeof context.reply !== 'string' || !context.reply.trim()) return;
    const surfaceId = m.surface?.id ?? '';
    void send(context.reply, undefined, surfaceId && !surfaceId.startsWith('local-') ? { surfaceId, sourceComponentId } : undefined);
  }
  const decisionNames = $derived((graphData?.nodes ?? []).map(n => ({ id: n.id, name: n.label })));
  async function refreshDecisions() {
    try {
      decisions = (await get<{ decisions: ProjectDecision[] }>('/decisions')).decisions ?? [];
    } catch {
      // The list is a convenience; the assistant still reads the log on every message.
    }
  }
  async function forgetDecision(key: string) {
    try {
      await del(`/decisions/${encodeURIComponent(key)}`);
    } catch {
      // Shown as still kept after the refresh below; nothing else to undo.
    }
    await refreshDecisions();
  }
  /** Dismissing a proposal also tells the assistant not to offer it again. */
  function dismissProposal(m: Msg) {
    m.dismissed = true;
    const key = rejectionKey(m.intent);
    if (!key) return;
    const value = (m.intent?.idea || m.text || m.intent?.action || 'dismissed').slice(0, 200);
    void put(`/decisions/${encodeURIComponent(key)}`, { value })
      .then(refreshDecisions)
      .catch(() => {});
  }
  let styleData = $state<StyleGuide | null>(null);
  let progressData = $state<ProjectProgress | null>(null);

  /**
   * One pass over /graph (scenes, shots, storyboards and render jobs are all
   * nodes) shared by the suggestion strip and the post-run follow-ups.
   */
  function analyzeGraph(graph: ApiGraph | null) {
    const nodes = graph?.nodes ?? [];
    const edges = graph?.edges ?? [];
    const byId = new Map(nodes.map(n => [n.id, n]));

    const characters = nodes.filter(n => n.type === 'character');
    const scenes = nodes.filter(n => n.type === 'scene');
    const shots = nodes.filter(n => n.type === 'shot');
    const outputs = nodes.filter(n => n.type === 'output');

    const scenesWithShots = new Set(shots.map(sh => sh.data?.scene_id).filter(Boolean));

    // Storyboard assets are linked to their scene by a metadata edge.
    // A scene whose clips use its connected pictures needs none and counts as having one.
    const scenesWithStoryboard = new Set([
      ...edges.filter(e => byId.get(e.target)?.data?.asset_type === 'storyboard').map(e => e.source),
      ...(progressData?.scenes ?? []).filter(p => p.reference_mode).map(p => p.scene_id)
    ]);

    const renderedScenes = completeSceneRenders(nodes.filter(n => n.type === 'render_job').map(n => n.data ?? {}));

    /** The next pipeline action for a single scene, if it isn't done yet. */
    function sceneNextChip(sceneId: string, label: string): Chip | null {
      if (!scenesWithShots.has(sceneId))
        return { label: `Plan shots for ${label}`, focusId: sceneId, send: `Plan shots for ${label}` };
      if (!scenesWithStoryboard.has(sceneId))
        return { label: `Prepare keyframes for ${label}`, focusId: sceneId, send: `Prepare keyframes for ${label}` };
      if (hasPendingSceneReferences(graph, sceneId))
        return {
          label: `Replace excluded images for ${label}`,
          href: `/?view=story&scene_id=${encodeURIComponent(sceneId)}`,
          focusId: sceneId
        };
      if (!renderedScenes.has(sceneId))
        return { label: `Render “${label}”`, focusId: sceneId, send: `Render scene “${label}”` };
      return null;
    }

    return {
      byId,
      characters,
      scenes,
      outputs,
      scenesWithShots,
      scenesWithStoryboard,
      renderedScenes,
      sceneNextChip
    };
  }

  /**
   * Suggest the next steps from the analyzed graph plus /style. When a canvas
   * node is selected, chips target that node instead.
   */
  function computeChips(graph: ApiGraph | null, style: StyleGuide | null, sel: SelectedNode | null, stages: StageMap | null = stageData): Chip[] {
    const { byId, characters, scenes, outputs, scenesWithShots, scenesWithStoryboard, renderedScenes, sceneNextChip } =
      analyzeGraph(graph);

    // One chip per progress entry, worded like Studio's next-step button.
    const progressChip = (p: SceneProgress | null | undefined): Chip | null => {
      if (!p?.next) return null;
      const step = p.next;
      if (p.video?.state === 'waiting_on_service')
        return { label: `Check again · ${p.title}`, send: `Check again on “${p.title}”` };
      if (step.action === 'open_videos') return { label: `${step.label} · ${p.title}`, href: '/render' };
      if (step.action === 'open_editor') return { label: `${step.label} · ${p.title}`, href: editSceneHref(p.scene_id) };
      if (step.action === 'ask_assistant')
        return { label: `Why is “${p.title}” stuck?`, send: `Why is “${p.title}” stuck, and what should I do next?` };
      return { label: `${step.label} · ${p.title}`, focusId: p.scene_id, send: `${step.label} for “${p.title}”` };
    };
    const projectNext = progressChip(progressData?.next ? progressData.next : null);
    const sceneProgress = (id: string) => progressData?.scenes?.find(p => p.scene_id === id);

    // Selection-aware chips replace the globals while a node is selected; the project's next step stays available.
    if (sel) {
      const out: Chip[] = [];
      const withNext = (chips: Chip[]) =>
        projectNext && !chips.some(c => c.label === projectNext.label)
          ? [...chips, projectNext].slice(0, 3)
          : chips.slice(0, 3);
      if (sel.kind === 'scene') {
        const next = progressChip(sceneProgress(sel.id)) ?? sceneNextChip(sel.id, sel.label);
        if (next) out.push(next);
        out.push({ label: `Refine this scene…`, fill: `Refine this scene: ` });
      } else if (sel.kind === 'shot') {
        out.push({ label: 'Refine this shot…', fill: 'Refine this shot: ' });
        const sceneId = byId.get(sel.id)?.data?.scene_id;
        const scene = sceneId ? byId.get(sceneId) : null;
        if (scene) {
          const next = progressChip(sceneProgress(scene.id)) ?? sceneNextChip(scene.id, scene.label);
          if (next) out.push(next);
        }
      } else if (sel.kind === 'output') {
        out.push({ label: 'Add captions to this video', href: `${editOutputHref(sel.id)}&panel=text` });
      } else if (sel.kind === 'character') {
        out.push({
          label: `Write a story featuring ${sel.label}`,
          send: `Write a story featuring ${sel.label}`
        });
      }
      if (sel.kind === 'asset')
        return withNext([
          { label: 'Open in Library', href: `/library?tab=media&asset_id=${encodeURIComponent(sel.id)}` }
        ]);
      if (sel.kind === 'render_job') return withNext([{ label: 'View render progress', href: '/render' }]);
      if (out.length) return withNext(out);
      // Unhandled kinds (asset, render_job) fall through to global chips.
    }

    const out: Chip[] = [];
    const pushUnique = (chip: Chip | null | undefined) => {
      if (chip && !out.some(c => c.label === chip.label)) out.push(chip);
    };
    if (!characters.length) pushUnique({ label: 'Add characters first', href: '/library?tab=characters' });
    if (!scenes.length) {
      pushUnique({ label: 'Write a story', send: 'Help me write a short story with one scene' });
    } else {
      if (stages && !stages.complete) {
        pushUnique(stageNextChip(stages));
        const findingsCount = reviewFindingsCount(stages);
        if (findingsCount > 0) {
          pushUnique({
            label: `Review ${findingsCount} clip notes`,
            send: 'Show me the flagged clips and help me decide what to keep, fix, or export.'
          });
        }
      }
      if (!style?.style_prompt) {
        pushUnique({ label: 'Ingest style from story', send: 'ingest style from story' });
      }
      // The shared progress check decides the next step so chips match Studio and the assistant.
      const next = progressData?.next;
      if (projectNext) pushUnique(projectNext);
      const noShots = next ? null : scenes.find(s => !renderedScenes.has(s.id) && !scenesWithShots.has(s.id));
      if (noShots) pushUnique({ label: `Plan shots for ${noShots.label}`, send: `Plan shots for ${noShots.label}` });
      const noStoryboard = next
        ? null
        : scenes.find(s => !renderedScenes.has(s.id) && scenesWithShots.has(s.id) && !scenesWithStoryboard.has(s.id));
      if (noStoryboard)
        pushUnique({
          label: `Prepare keyframes for ${noStoryboard.label}`,
          send: `Prepare keyframes for ${noStoryboard.label}`
        });
      const notRendered = next ? null : scenes.find(s => scenesWithStoryboard.has(s.id) && !renderedScenes.has(s.id));
      if (notRendered) pushUnique({ label: `Render “${notRendered.label}”`, send: `Render scene “${notRendered.label}”` });

      // Captions are added in the editor; link the latest video there.
      const latest = outputs[outputs.length - 1];
      if (latest && !latest.data?.captioned_path) {
        pushUnique({ label: 'Add captions to the latest video', href: `${editOutputHref(latest.id)}&panel=text` });
      }
      if (scenes.every(s => renderedScenes.has(s.id))) {
        pushUnique({ label: 'Start another story', fill: 'Write a new story: ' });
        pushUnique({ label: 'Suggest props', send: 'Suggest props' });
      }
    }
    return out.slice(0, 4);
  }

  const guidedSteps = $derived(workflowNext(graphData));
  let chips = $derived(computeChips(graphData, styleData, selected, stageData));

  async function refreshChips() {
    try {
      const [graph, style, progress, stages] = await Promise.all([
        get<ApiGraph>('/graph'),
        get<StyleGuide>('/style').catch(() => null),
        get<ProjectProgress>('/production/progress').catch(() => null),
        get<StageMap>('/stages').catch(() => null)
      ]);
      graphData = graph;
      progressData = progress;
      stageData = stages;
      if (stages?.summary) stageSummary = stages.summary;
      await refreshStoryApprovals();
      styleData = style;
    } catch {
      graphData = null;
      styleData = null;
    }
  }

  let inputWrapper = $state<HTMLDivElement | null>(null);

  function applyChip(c: Chip) {
    if (c.focusId) (onguide ?? onfocus)?.(c.focusId);
    if (c.fill) {
      input = c.fill;
      inputWrapper?.querySelector('textarea')?.focus();
    } else if (c.send) {
      input = c.send;
      focusComposer();
    }
  }

  onMount(() => {
    const chipsPromise = refreshChips();
    void initPersistence()
      .then(reconcileAutopilotOps)
      .then(() => chipsPromise)
      .then(restoreGuidedOperation);
    const update = () => {
      const refreshed = refreshChips();
      void initPersistence()
        .then(reconcileAutopilotOps)
        .then(() => refreshed)
        .then(restoreGuidedOperation);
    };
    const stop = subscribeJobs(
      () => {
        void refreshChips();
      },
      () => {
        void refreshChips();
      }
    );
    const ask = (event: Event) => {
      const text = (event as CustomEvent<{ text?: string }>).detail?.text;
      if (text) reusePrompt(text);
    };
    window.addEventListener('videoflow-session-changed', update);
    window.addEventListener('focus', refreshChips);
    window.addEventListener('videoflow-ask-assistant', ask);
    return () => {
      stop();
      for (const follower of followers) follower.abort();
      window.removeEventListener('videoflow-session-changed', update);
      window.removeEventListener('focus', refreshChips);
      window.removeEventListener('videoflow-ask-assistant', ask);
    };
  });

  const captionsChip: Chip = { label: 'Add captions in Edit video', href: `${editHref}&panel=text` };

  // ---------------------------------------------------------------------
  // Background-op progress: when an ActionCard launches a background op we
  // append a Task progress row that flips to done/failed on the op result.
  //
  // Navigation policy: we NEVER goto() on the user's behalf mid-conversation
  // (sending a chip's message must not yank them off the page).
  // Instead completed ops get prominent href chips — "Open in editor",
  // "View in Assets", "Track in Render" — which navigate normally when the
  // user clicks them (the one sanctioned navigation).
  // ---------------------------------------------------------------------

  /** Result handed to ActionCard so it can settle the progress row. */
  interface OpHandle {
    /** The op is running; its id is known. */
    started?: (opId: string) => unknown;
    done: (op: Op) => unknown;
    fail: (op: { id?: string; error?: string | null }) => unknown;
  }

  /** Map generated asset ids to image thumbnails (cap 4, click → Library). */
  async function assetThumbs(ids: string[]): Promise<{ src: string; alt: string }[]> {
    if (!ids.length) return [];
    try {
      const assets = await get<Asset[]>('/assets');
      const byId = new Map(assets.map(a => [a.id, a]));
      return ids
        .map(id => byId.get(id))
        .map(a => a && { src: mediaUrl(a.file_path), alt: a.name || 'generated asset' })
        .filter((t): t is { src: string; alt: string } => !!t?.src)
        .slice(0, 4);
    } catch {
      return [];
    }
  }

  /** Attach result thumbnails + onward-navigation chips to the op row. */
  async function attachOpResults(m: Msg | undefined, ctx: RunContext, result: Op | null | undefined, restored = false) {
    if (!m) return;
    const rj = result?.result_json ?? {};
    if (ctx.action === 'audit_storyboard') {
      const labels: Record<string, string> = {
        matched: 'Storyboard matches the scene.',
        needs_repair: 'Storyboard needs repair.',
        repaired: 'Replacement checked and linked to the scene.',
        needs_attention: 'Replacement still needs work. The previous scene link was kept.'
      };
      m.text = [labels[rj.status ?? ''], rj.evidence].filter(Boolean).join(' ');
      if (rj.asset_id) {
        m.thumbs = await assetThumbs([rj.asset_id]);
        m.chips = [{ label: 'View image', href: '/library?tab=media&asset_id=' + encodeURIComponent(rj.asset_id) }];
      }
      return;
    }
    if (ctx.action === 'generate_script') {
      m.storyOperationId = result?.id ?? m.storyOperationId;
      m.storyStage = rj.status;
      m.castIds = rj.cast_character_ids ?? [];
      m.referenceIds = rj.story_asset_ids ?? [];
      m.text =
        rj.status === 'awaiting_character_review'
          ? 'Your saved story can continue to storyboarding. Images do not need approval.'
          : ['awaiting_reference_review', 'ready_to_render'].includes(rj.status ?? '')
            ? 'Your story and images are ready. You can adjust them or render a scene.'
            : 'Story planning completed. Review the saved work before continuing.';
      m.chips = [
        {
          label: 'Open story progress',
          href: `/?view=story&new_story=1&op_id=${encodeURIComponent(m.storyOperationId ?? '')}`
        }
      ];
      const scene = rj.scene_ids?.[0];
      if (scene)
        m.chips.push({ label: 'Show story on canvas', focusId: scene, fill: 'What is the next step for this story?' });
      await refreshStoryApprovals();
      if (!restored) {
        if (mode === 'auto') {
          if (rj.status === 'awaiting_character_review' && m.storyReady) {
            m.text = 'Characters are ready. Generating opening scene photo(s) for you to review…';
            void continueStory(m);
          } else if (['awaiting_reference_review', 'ready_to_render'].includes(rj.status ?? '')) {
            m.text = 'Your story and opening photo(s) are ready. Review or tweak images, backgrounds, or transitions before rendering video.';
          }
        } else if (mode === 'full') {
          if (rj.status === 'awaiting_character_review' && m.storyReady) {
            m.text = 'Characters are ready. Continuing to the scene pictures…';
            void continueStory(m);
          } else if (['awaiting_reference_review', 'ready_to_render'].includes(rj.status ?? '') && rj.script_id) {
            m.text = 'Your story and pictures are ready. Full auto is now making the video.';
            void startAutopilot(rj.script_id);
          }
        }
      }
      return;
    }
    if (ctx.action === 'insert_scenes') {
      const titles = rj.scene_titles ?? [];
      const sceneIds = rj.scene_ids ?? [];
      const newChars = rj.character_ids ?? [];
      const count = sceneIds.length || titles.length || 1;
      const list = titles.length ? `: ${titles.join(', ')}` : '';
      m.text = `Added ${count} ${count === 1 ? 'scene' : 'scenes'}${list} with shots.`;
      const chips: Chip[] = [];
      if (sceneIds[0]) {
        chips.push({
          label: 'Open added scene',
          href: `/?view=story&scene_id=${encodeURIComponent(sceneIds[0])}`,
          focusId: sceneIds[0]
        });
      }
      if (newChars.length) {
        chips.push({ label: 'Make pictures for all characters', send: 'Make pictures for all missing characters' });
      }
      m.chips = chips;
      return;
    }
    if (ctx.action === 'generate_character_references') {
      const made = rj.made ?? [],
        failed = rj.failed ?? [];
      m.text = [
        made.length ? `Made pictures for ${made.map(c => c.name).join(', ')}. They are ready to use.` : '',
        failed.length
          ? `Couldn't make ${failed.map(c => `${c.name} (${c.error})`).join(', ')}. Ask me again to redo only those.`
          : ''
      ]
        .filter(Boolean)
        .join(' ');
      m.chips = [{ label: 'View characters', href: '/library?tab=characters' }];
      return;
    }
    if (ctx.action === 'generate_character_reference') {
      m.text = 'Character reference generated and ready to use.';
      m.chips = [
        {
          label: 'View character image',
          href: `/characters/${encodeURIComponent(ctx.characterId ?? '')}#np-character-references`,
          focusId: ctx.characterId
        }
      ];
      return;
    }
    if (ctx.action === 'storyboard' || ctx.action === 'generate_assets' || ctx.action === 'generate_image' || ctx.action === 'tweak_asset') {
      const ids = rj.asset_ids ?? (rj.asset_id ? [rj.asset_id] : ctx.assetId ? [ctx.assetId] : []);
      const thumbs = await assetThumbs(ids);
      if (thumbs.length) m.thumbs = thumbs;
      if (ctx.action === 'tweak_asset') m.text = 'Image updated in place.';
      m.chips = [{ label: 'View in Assets', href: '/library?tab=media' }];
    }
  }

  let checkingStoryRefs = $state(false);
  let recheckingStoryboards = $state(false);
  async function recheckStoryboards(m: Msg) {
    if (!m.intent || recheckingStoryboards) return;
    recheckingStoryboards = true;
    try {
      await refreshChips();
      const { scenesWithStoryboard, scenes } = analyzeGraph(graphData);
      const targetScenes = m.intent.scene_ids?.length
        ? scenes.filter(n => m.intent!.scene_ids!.includes(n.id))
        : m.intent.script_id
          ? scenes.filter(n => n.data?.script_id === m.intent!.script_id)
          : [];
      const missing = targetScenes
        .filter(n => !scenesWithStoryboard.has(n.id))
        .map(n => n.label || n.id);
      m.intent = {
        ...m.intent,
        needs_storyboards: missing.length > 0,
        missing_storyboard_scenes: missing
      };
    } finally {
      recheckingStoryboards = false;
    }
  }
  async function refreshStoryApprovals() {
    const pending = messages.filter(m => m.storyStage === 'awaiting_character_review');
    if (!pending.length) return;
    checkingStoryRefs = true;
    try {
      const generation = conversationGeneration;
      const [characters, assets, ops] = await Promise.all([
        get<Character[]>('/characters'),
        get<Asset[]>('/assets'),
        Promise.all(
          pending.map(m =>
            m.storyOperationId ? get<Op>(`/ops/${encodeURIComponent(m.storyOperationId)}`) : Promise.resolve(null)
          )
        )
      ]);
      if (generation !== conversationGeneration) return;
      const charById = new Map(characters.map(c => [c.id, c]));
      const assetById = new Map(assets.map(a => [a.id, a]));
      pending.forEach((m, i) => {
        const op = ops[i],
          state = op?.result_json;
        m.storyCheckError = undefined;
        if (state?.status === 'awaiting_character_review') {
          m.referenceIds = state.story_asset_ids ?? [];
          m.castIds = state.cast_character_ids ?? [];
        }
        if (op?.status === 'succeeded' && (state?.status === 'awaiting_reference_review' || state?.status === 'ready_to_render')) {
          m.storyStage = state.status;
          m.storyMissingRefs = [];
          m.text = 'Your story and images are ready. You can adjust them or render a scene.';
          return;
        }
        const missing: { label: string; href: string }[] = [];
        for (const cid of m.castIds ?? []) {
          const ch = charById.get(cid);
          if (!ch || !ch.reference_asset_ids_json?.length) {
            missing.push({
              label: ch ? `${ch.name} (needs reference image)` : 'Missing character',
              href: `/characters/${encodeURIComponent(cid)}#np-character-references`
            });
          } else {
            for (const rid of ch.reference_asset_ids_json) {
              const a = assetById.get(rid);
              if (!a || a.metadata_json?.consistency_review === 'rejected') {
                missing.push({
                  label: `${ch.name} reference${a ? ` · ${a.name}` : ''} (excluded/missing)`,
                  href: `/characters/${encodeURIComponent(cid)}#np-character-references`
                });
                break;
              }
            }
          }
        }
        for (const aid of m.referenceIds ?? []) {
          const a = assetById.get(aid);
          if (!a || a.metadata_json?.consistency_review === 'rejected') {
            missing.push({
              label: `${a?.name || 'Scene asset'} (excluded/missing)`,
              href: '/library?tab=media'
            });
          }
        }
        m.storyMissingRefs = missing;
        m.storyReady =
          op?.status !== 'running' && storyReferencesApproved(m.castIds ?? [], m.referenceIds ?? [], characters, assets);
      });
    } catch (e) {
      for (const m of pending) {
        m.storyCheckError = errorMessage(e);
        m.storyReady = false;
      }
    } finally {
      checkingStoryRefs = false;
    }
  }
  async function restoreGuidedOperation() {
    const generation = conversationGeneration;
    try {
      const [project, stages, graph] = await Promise.all([
        get<Project>('/projects/active'),
        stageData ? Promise.resolve(stageData) : get<StageMap>('/stages').catch(() => null),
        graphData ? Promise.resolve(graphData) : get<ApiGraph>('/graph').catch(() => null)
      ]);
      if (generation !== conversationGeneration) return;
      if (stages?.complete || ['review', 'edit', 'export'].includes(stages?.current ?? '')) return;
      const ops = await get<Op[] | null>(`/ops?project_id=${encodeURIComponent(project.id)}&kind=video_generation&limit=1`);
      if (generation !== conversationGeneration) return;
      const op = ops?.[0];
      if (
        op?.status !== 'succeeded' ||
        !['awaiting_character_review', 'awaiting_reference_review', 'ready_to_render'].includes(op.result_json?.status ?? '') ||
        messages.some(m => m.storyOperationId === op.id)
      )
        return;
      const { renderedScenes } = analyzeGraph(graph);
      const scriptId = op.result_json?.script_id;
      const scriptSceneIds = scriptId
        ? (graph?.nodes ?? []).filter(n => n.type === 'scene' && n.data?.script_id === scriptId).map(n => n.id)
        : (op.result_json?.scene_ids ?? []);
      if (scriptSceneIds.length > 0 && scriptSceneIds.every(id => renderedScenes.has(id))) return;
      const m: Msg = { role: 'assistant', text: '' };
      messages.push(m);
      await attachOpResults(messages[messages.length - 1], { action: 'generate_script' }, op, true);
    } catch {
      /* Regular chat stays usable if progress cannot be restored. */
    }
  }
  let continuingStory = $state(false);
  async function continueStory(m: Msg) {
    if (!m.storyOperationId || continuingStory || !m.storyReady) return;
    continuingStory = true;
    const generation = conversationGeneration;
    m.op = { id: m.storyOperationId, label: 'Storyboard images', status: 'running' };
    const settle = () => {
      continuingStory = false;
    };
    try {
      await runBackgroundOp(
        `/videos/generate/${m.storyOperationId}/continue`,
        {},
        {
          label: 'Storyboard images',
          onDone: async op => {
            settle();
            if (generation !== conversationGeneration) return;
            if (m.op) m.op.status = 'done';
            await attachOpResults(m, { action: 'generate_script' }, op);
            await onmutate?.();
            await refreshChips();
          },
          onFail: op => {
            settle();
            if (generation !== conversationGeneration) return;
            if (m.op) {
              m.op.status = 'failed';
              m.op.detail = op.error ?? 'Storyboarding needs attention.';
            }
            m.text = op.error ?? 'Storyboarding needs attention. Review the existing work before retrying.';
          }
        }
      );
    } catch (e) {
      settle();
      if (generation === conversationGeneration) {
        if (m.op) m.op.status = 'failed';
        m.text = errorMessage(e);
      }
    }
  }

  /** ActionCard launched a background op: append the in-chat progress row. */
  function handleOpStart(label: string, ctx: RunContext, card?: Msg): OpHandle {
    const id = randomId();
    const generation = conversationGeneration;
    messages.push({ role: 'assistant', text: '', op: { id, label, status: 'running' } });
    const find = () => (generation === conversationGeneration ? messages.find(m => m.op?.id === id) : undefined);
    return {
      started: opId => {
        if (generation !== conversationGeneration) return;
        const m = find();
        if (m?.op) m.op.serverOpId = opId;
        reportToolResult(card, { op_id: opId }, false);
      },
      done: async op => {
        if (generation !== conversationGeneration) return;
        reportToolResult(card, { op_id: op.id });
        const m = find();
        if (m) m.cancellingOp = false;
        if (m?.op) m.op.status = 'done';
        await attachOpResults(m, ctx, op);
      },
      fail: op => {
        if (generation !== conversationGeneration) return;
        reportToolResult(card, op.id ? { op_id: op.id } : { status: 'failed', error: op.error ?? 'failed' });
        const m = find();
        if (!m) return;
        m.cancellingOp = false;
        if (!m.op) return;
        m.op.status = 'failed';
        m.op.detail = op.error ?? 'failed';
        m.text = op.error ?? 'This action could not finish. Try its action button again; existing work is kept.';
      }
    };
  }

  /**
   * Compose the assistant follow-up posted after a card runs successfully.
   * Deterministic: derived from the *refreshed* graph, so the chips reflect
   * the state the action just produced. Returns null when there is nothing
   * useful to propose (e.g. unknown actions).
   */
  function buildFollowUp(ctx: RunContext): Msg | null {
    if (!ctx.action || ctx.action === 'unknown') return null;
    const g = analyzeGraph(graphData);

    /** Wrap-up message when a scene's pipeline has nothing left to do. */
    function sceneComplete(title: string): Msg {
      return {
        role: 'assistant',
        text: `“${title}” is fully rendered.`,
        chips: [captionsChip, { label: 'Start another story', fill: 'Write a new story: ' }]
      };
    }

    switch (ctx.action) {
      case 'generate_script': {
        const chips = g.scenes
          .map(s => g.sceneNextChip(s.id, s.label))
          .filter((c): c is Chip => !!c)
          .slice(0, 2);
        return {
          role: 'assistant',
          text: 'Script created. Next: expand a scene.',
          chips
        };
      }
      case 'generate_scenes':
      case 'generate_shots':
      case 'storyboard':
      case 'generate_assets':
      case 'refine_scene':
      case 'refine_shot': {
        if (!ctx.sceneId) return null;
        const title = g.byId.get(ctx.sceneId)?.label ?? 'this scene';
        const next = g.sceneNextChip(ctx.sceneId, title);
        if (!next) return sceneComplete(title);
        return {
          role: 'assistant',
          text: `Done. Next for “${title}”:`,
          chips: [next, { label: `Change “${title}”…`, fill: `Change scene “${title}”: ` }]
        };
      }
      case 'render_scene':
        return {
          role: 'assistant',
          text: 'Video plan submitted. Native sound follows the saved audio mode; saved character voices use the separate speech workflow. Once clips finish, assemble them, add music and time captions from the actual audio.',
          chips: [
            { label: 'Track in Videos', href: '/render' },
            { label: 'Assemble & add music', href: ctx.sceneId ? editSceneHref(ctx.sceneId) : editHref }
          ]
        };
      case 'render_shot':
      case 'retry_render':
      case 'repair_clip_speech':
        return {
          role: 'assistant',
          text: 'Render submitted. When it succeeds, add captions in Edit video:',
          chips: [{ label: 'Track in Render — 查看渲染', href: '/render' }, captionsChip]
        };
      case 'plan_assets':
        return {
          role: 'assistant',
          text: 'Asset suggestions are on the card above. When you are ready:',
          chips: computeChips(graphData, styleData, null).slice(0, 2)
        };
      case 'style_ingest':
        return {
          role: 'assistant',
          text: 'Style ingested from the story. Next:',
          chips: computeChips(graphData, styleData, null).slice(0, 2)
        };
      case 'delete_scene':
        return {
          role: 'assistant',
          text: 'Scene deleted. Next:',
          chips: computeChips(graphData, styleData, null).slice(0, 2)
        };
      case 'create_character':
        return {
          role: 'assistant',
          text: 'Character added. Want me to generate reference pictures next?',
          chips: [
            { label: 'Make pictures for all characters', send: 'Make pictures for all missing characters' },
            { label: 'View characters', href: '/library?tab=characters' }
          ]
        };
      case 'delete_character':
      case 'manage_scene_cast':
      case 'manage_asset_link':
      case 'create_shot':
      case 'delete_shot':
      case 'reorder_shots':
      case 'reorder_scenes':
      case 'update_asset':
      case 'delete_asset':
      case 'delete_episode':
      case 'delete_output': {
        const chips = computeChips(graphData, styleData, null).slice(0, 2);
        return chips.length ? { role: 'assistant', text: 'Updated. Next:', chips } : null;
      }
      default:
        return null;
    }
  }

  /** Card ran successfully: refresh, then keep the conversation moving. */
  async function handleRan(_result: unknown, ctx?: RunContext, card?: Msg) {
    reportToolResult(card, { status: 'succeeded' });
    await onmutate?.();
    await refreshChips();
    // Approving is the last gate before the final video: carry on with the edit,
    // captions and music (Full auto by itself, otherwise as a one-click offer).
    const done = _result as { approved?: boolean; script_ids?: string[]; count?: number; skipped?: number } | undefined;
    if (done?.approved) {
      const stories = done.script_ids ?? [];
      const several = stories.length > 1;
      if (!stories.length && !done.count) return; // nothing was approved: the card already says why
      if (!stories.length)
        messages.push({
          role: 'assistant',
          text: 'The clips are approved, but they belong to no story, so I can\'t tell which video to finish. Tell me which story to finish, or export it from Edit video.'
        });
      else if (mode === 'full') for (const id of stories) void startAutopilot(id);
      else
        for (const [n, id] of stories.entries())
          messages.push({
            role: 'assistant',
            text:
              (several ? `Story ${n + 1} of ${stories.length}: ` : '') +
              (done.skipped
                ? 'The finished clips are approved. I can make the missing ones, then join everything, add the captions and music, and export the final video.'
                : 'All clips are approved. I can now join them, add the captions and music, and export the final video.'),
            intent: { action: 'finish_video', script_id: id }
          });
      return;
    }
    if (!ctx) return;
    if (['generate_script', 'insert_scenes', 'tweak_asset', 'generate_character_reference', 'generate_character_references'].includes(ctx.action)) return;
    const follow = buildFollowUp(ctx);
    if (follow) messages.push(follow);
  }

  function intentSummary(intent: ChatIntent, options: ChatOptions | undefined): string {
    const lines: string[] = [`Proposed action: ${String(intent.action).replaceAll('_', ' ')}`];
    if (intent.scene_id) {
      const s = options?.scenes?.find(x => x.id === intent.scene_id);
      lines.push(`Scene: ${s?.title ?? 'Selected scene'}`);
    }
    if (intent.after_scene_id) {
      const after =
        intent.after_scene_id === 'start'
          ? 'Start of episode'
          : (options?.scenes?.find(x => x.id === intent.after_scene_id)?.title ?? intent.after_scene_id);
      lines.push(`Insert after: ${after}`);
    }
    if (intent.character_id) {
      const c = options?.characters?.find(x => x.id === intent.character_id);
      lines.push(`Character: ${c?.name ?? 'Selected character'}`);
    }
    if (intent.asset_id) {
      const a = options?.assets?.find(x => x.id === intent.asset_id);
      lines.push(`Asset: ${intent.asset_name ?? a?.name ?? intent.asset_id}`);
    }
    if (intent.script_id && intent.episode_title) {
      lines.push(`Episode: ${intent.episode_title}`);
    }
    if (intent.operation) lines.push(`Operation: ${intent.operation}`);
    if (intent.shot_id) lines.push('Shot: selected shot');
    if (intent.shot_ids?.length) lines.push(`Shots: ${intent.shot_ids.length}`);
    if (intent.scene_ids?.length) lines.push(`Scenes: ${intent.scene_ids.length}`);
    if (intent.output_id) {
      const o = options?.outputs?.find(x => x.id === intent.output_id);
      const file = o?.video?.split('/').pop();
      lines.push(`Output: ${file ?? 'Selected output'}`);
    }
    if (intent.style) lines.push(`style: ${intent.style}`);
    if (intent.language) lines.push(`language: ${intent.language}`);
    if (intent.idea) lines.push(`idea: ${intent.idea}`);
    if (intent.scene_count != null) lines.push(`scenes: ${intent.scene_count}`);
    if (intent.confidence != null) lines.push(`confidence: ${intent.confidence}`);
    return lines.join('\n\n');
  }

  /** Return keyboard focus to the composer (scoped: card textareas live
   * outside `inputWrapper`, so this can't grab one of them). */
  async function focusComposer() {
    await tick();
    inputWrapper?.querySelector('textarea')?.focus();
  }

  let repairingContext = $state(false);
  async function repairContext(message: Msg) {
    if (!activeSessionId || repairingContext) return;
    repairingContext = true;
    const generation = conversationGeneration;
    try {
      await post(`/director/sessions/${activeSessionId}/repair-context`, {});
      if (generation !== conversationGeneration) return;
      message.repairContext = false;
      message.text = 'Unavailable references removed. Your message is ready to retry.';
      reusePrompt(message.retry ?? '');
      void refreshCapabilities();
    } catch (e) {
      if (generation === conversationGeneration) message.text = `Could not repair context. ${errorMessage(e)}`;
    } finally {
      repairingContext = false;
    }
  }
  function activeCreativeBrief() {
    for (let i = messages.length - 1; i >= 0; i--) {
      const m = messages[i];
      if (m.intent?.action !== 'generate_script' || m.dismissed) continue;
      if (
        messages.slice(i + 1).some(next => next.op?.label === 'Story & reference images' && next.op.status !== 'failed')
      )
        return undefined;
      return m.intent.creation_brief ?? (m.intent.idea ? { idea: m.intent.idea } : undefined);
    }
  }
  /** A quick reply to the assistant's question: sent as the user's message, and the
   * server keeps the choice in the project's decision log. */
  function sendAnswer(chip: { send: string; answer: DecisionAnswer }) {
    void send(chip.send, chip.answer);
  }
  async function send(
    text?: string,
    answer?: DecisionAnswer,
    action?: { surfaceId: string; sourceComponentId: string },
    overrideAttachments?: Attached[]
  ) {
    const message = (text ?? input).trim();
    if (!message || attaching || historyLoading || sessionRequired || historyError) return;
    if (busy) {
      if (!answer && !action) {
        const queuedSent = reviewMode && specialistSupported ? [] : [...(overrideAttachments ?? attachments)];
        if (text === undefined) {
          input = '';
          if (queuedSent.length) {
            attachments = [];
            attachError = '';
          }
        }
        queuedMessages = [...queuedMessages, { id: randomId(), text: message, attachments: queuedSent }];
      }
      return;
    }
    const sent = !editing && reviewMode && specialistSupported ? [] : (overrideAttachments ?? attachments);
    const referenceLink = message.match(/https:\/\/[^\s<>]+/i)?.[0];
    if (referenceLink && !sent.length && (message === referenceLink || /\b(style|reference|look)\b/i.test(message))) {
      referenceURL = referenceLink;
      referenceOpen = true;
      return;
    }
    const generation = conversationGeneration;
    if (text === undefined) input = '';
    if (isEmpty) messages = [];
    // Conversation memory: the last 6 turns (text only — no cards/state).
    const history = messages.slice(-6).map(m => ({ role: m.role, text: m.text }));
    messages.push({ role: 'user', text: message, ...(sent.length ? { attachments: sent } : {}) });
    if (sent.length && !overrideAttachments) {
      attachments = [];
      attachError = '';
    }
    busy = true;
    const reqAbort = new AbortController();
    turnAbort = reqAbort;
    window.dispatchEvent(new CustomEvent('videoflow-turn-state', { detail: { running: true } }));
    cancelling = false;
    cancelError = '';
    const useSpecialists = !editing && reviewMode && specialistSupported;
    const reviewIndex = messages.length;
    if (useSpecialists)
      messages.push({
        role: 'assistant',
        text: 'Specialist review requested. No story changes will run.',
        activity: normalizeActivity(
          (capabilities?.subagents.roles ?? []).map(role => ({
            kind: 'subagent',
            title: role.name,
            status: 'pending'
          }))
        )
      });
    try {
      if (editing) {
        const base = JSON.stringify(editing.draft);
        const result = await post<{ manifest: CompositionManifest; warnings?: string[] }>(
          '/director/composition-plan',
          {
            instruction: message,
            manifest: JSON.parse(base),
            selected_clip_id: editing.selected,
            ...(allowSpeechEdits ? { allow_speech_edits: true } : {}),
            ...(sent.length ? { attachments: sent.map(a => a.id) } : {})
          },
          { signal: reqAbort.signal }
        );
        if (generation !== conversationGeneration) return;
        messages.push({
          role: 'assistant',
          text: 'I prepared an edit proposal. Apply it to the current edit, then save or undo as needed.',
          editProposal: {
            base,
            manifest: result.manifest,
            changes: editChanges(JSON.parse(base), result.manifest),
            ...(result.warnings?.length ? { warnings: result.warnings } : {})
          }
        });
        return;
      }
      const request = {
        message,
        ...(useSpecialists ? {} : { history, creation_brief: activeCreativeBrief() }),
        selected: selected ? { id: selected.id, kind: selected.kind } : null,
        ...(autoMode && !useSpecialists ? { auto: true, ...(mode === 'full' ? { full: true } : {}) } : {}),
        ...(sent.length ? { attachments: sent.map(a => a.id) } : {}),
        ...(answer && !useSpecialists ? { answer } : {})
      };
      const r = useSpecialists
        ? await post<ChatReply & ChatReview & { surface?: Surface }>('/chat/review', request, { signal: reqAbort.signal })
        : ((await planTurn(request, generation, action)) as ChatReply & ChatReview & { surface?: Surface });
      if (generation !== conversationGeneration) return;
      if (useSpecialists) {
        messages[reviewIndex] = { role: 'assistant', text: r.reply, activity: subagentEvents(r.subagents ?? []) };
        void refreshCapabilities();
        return;
      }
      const intent = { ...r.intent };
      if (intent.action === 'generate_script') {
        for (const m of messages)
          if (m.intent?.action === 'generate_script' && !m.dismissed) {
            m.dismissed = true;
            m.briefSuperseded = true;
          }
      }
      // A reply that asks waits for the answer: its button never starts by itself.
      const asking = isAsking(intent.decision);
      if (intent.action === 'finish_video' && intent.script_id && mode === 'full' && !asking && !intent.steps?.length) {
        messages.push({ role: 'assistant', text: intent.reply, dismissed: true, autoExecuted: true, intent, surface: r.surface });
        void startAutopilot(intent.script_id);
        return;
      }
      // Already done by the assistant (free, nothing deleted): show what it said and refresh the canvas.
      if (intent.action === 'clear_failed_videos' && !intent.steps?.length) {
        messages.push({ role: 'assistant', text: intent.reply, dismissed: true, autoExecuted: true, intent, surface: r.surface });
        void onmutate?.();
        void refreshChips();
        return;
      }
      if (intent.action === 'render_scenes' && intent.scene_ids?.length && mode === 'full' && !asking && !intent.steps?.length) {
        messages.push({ role: 'assistant', text: intent.reply, dismissed: true, autoExecuted: true, intent, surface: r.surface });
        void startScenes(intent.scene_ids);
        return;
      }
      if (intent.action === 'generate_storyboards' && intent.script_id && mode !== 'manual' && !asking && !intent.steps?.length) {
        messages.push({ role: 'assistant', text: intent.reply, dismissed: true, autoExecuted: true, intent, surface: r.surface });
        void startKeyframes(intent.script_id);
        return;
      }
      messages.push({
        role: 'assistant',
        text: intent.reply,
        intent,
        autoRun: autoMode && !asking,
        options: r.options,
        warnings: r.warnings ?? [],
        state: r.state,
        activity: normalizeActivity(r.activity),
        surface: r.surface ?? localSurface(`local-${randomId()}`, intent)
      });
    } catch (e) {
      if (generation !== conversationGeneration) return;
      if (useSpecialists) {
        messages.splice(reviewIndex, 1);
        void refreshCapabilities();
      }
      const isAborted = e instanceof DOMException && e.name === 'AbortError';
      if (!(isAborted && suppressAbortNote)) {
        messages.push({
          role: 'assistant',
          text: isAborted ? 'Request stopped.' : `Could not send your message. ${errorMessage(e)}`,
          retry: message,
          retryAction: isAborted ? null : errorAction(e),
          repairContext: e instanceof APIError && e.code === 'chat_context_invalid'
        });
      }
    } finally {
      if (turnAbort === reqAbort) turnAbort = null;
      suppressAbortNote = false;
      window.dispatchEvent(new CustomEvent('videoflow-turn-state', { detail: { running: false } }));
      if (generation === conversationGeneration) {
        busy = false;
        cancelling = false;
        refreshChips();
        void refreshDecisions();
        if (queuedMessages.length > 0) {
          const { next, rest } = nextQueuedMessage(queuedMessages);
          queuedMessages = rest;
          if (next) {
            queueMicrotask(() => void send(next.text, undefined, undefined, next.attachments));
          }
        } else {
          focusComposer();
        }
      }
    }
  }
</script>

{#snippet activeActionBody(m: Msg)}
            {#if !editing && m.intent?.action === 'finish_video' && m.intent.script_id && !m.intent.steps?.length && !m.dismissed}
              <div class="mt-2 space-y-2">
                {#if m.intent.needs_storyboards}
                  <div class="flex flex-wrap items-center gap-2 text-xs text-amber-700 dark:text-amber-300">
                    <span>
                      Review &amp; tweak scene photos first before spending video credits{m.intent.missing_storyboard_scenes?.length ? `: ${m.intent.missing_storyboard_scenes.join(', ')}` : '.'}
                    </span>
                    <Button
                      size="sm"
                      variant="outline"
                      class="h-6 rounded-full px-2.5 text-[11px]"
                      disabled={recheckingStoryboards}
                      onclick={() => void recheckStoryboards(m)}
                    >{recheckingStoryboards ? 'Checking…' : 'Recheck'}</Button>
                  </div>
                {/if}
                <div class="flex flex-wrap items-center gap-2"><Button
                  size="sm"
                  variant={m.intent.needs_storyboards ? 'outline' : 'default'}
                  class="rounded-full px-4"
                  disabled={!!m.intent.needs_storyboards}
                  onclick={()=>{void startAutopilot(m.intent?.script_id ?? '', () => (m.dismissed = true))}}><Sparkles class="size-3.5" />Finish the video for me</Button><Button
                  size="sm"
                  variant={m.intent.needs_storyboards ? 'default' : 'outline'}
                  class="rounded-full px-3"
                  onclick={()=>{void startKeyframes(m.intent?.script_id ?? '', () => (m.dismissed = true))}}>Make scene photos first</Button><FinishCost
                    scriptId={m.intent.script_id} /><span
                    class="text-xs text-muted-foreground">Makes every missing scene video, joins them with captions and exports. Uses video credits (making scene photos first uses picture credits only).</span></div>
              </div>
            {:else if !editing && m.intent?.action === 'generate_storyboards' && m.intent.script_id && !m.intent.steps?.length && !m.dismissed}
              <div class="mt-2 flex flex-wrap items-center gap-2"><Button
                size="sm"
                class="rounded-full px-4"
                onclick={()=>{void startKeyframes(m.intent?.script_id ?? '', () => (m.dismissed = true))}}><Sparkles class="size-3.5" />Make all scene photos</Button><span
                  class="text-xs text-muted-foreground">Generates the opening photo for each scene so you can review framing before paying for video. Picture credits only.</span></div>
            {:else if !editing && m.intent?.action === 'render_scenes' && m.intent.scene_ids?.length && !m.intent.steps?.length && !m.dismissed}
              <ScenesCard
                scenes={m.intent.scenes ?? []}
                needsStoryboards={!!m.intent.needs_storyboards}
                missingStoryboards={m.intent.missing_storyboard_scenes ?? []}
                onMakePhotos={()=>{void startVideos({scene_ids:m.intent?.scene_ids,keyframes_only:true,character_pictures:true}, () => (m.dismissed = true))}}
                onRecheck={() => void recheckStoryboards(m)}
                rechecking={recheckingStoryboards}
                onstart={()=>{void startScenes(m.intent?.scene_ids ?? [], () => (m.dismissed = true))}} />
            {:else if !editing && (m.intent?.action === 'check_video' || m.intent?.action === 'stop_waiting') && m.intent.job_id && !m.intent.steps?.length && !m.dismissed}
              <StuckVideo
                jobId={m.intent.job_id}
                service={m.intent.service}
                reason={m.intent.waiting_reason}
                autoCheck={m.intent.action==='check_video'&&!!m.autoRun&&autoMode}
                askStop={m.intent.action==='stop_waiting'}
                onsettled={check => {
                  m.autoRun = false;
                  void onmutate?.();
                  void refreshChips();
                  offerMakeAgain(check, m.intent?.scene_title ?? '');
                }} />
            {:else if !editing && m.intent?.action === 'switch_video_service' && m.intent.video_switch && !m.intent.steps?.length && !m.dismissed}
              <VideoSwitchCard
                choice={m.intent.video_switch}
                onswitched={text => {
                  m.dismissed = true;
                  messages.push({ role: 'assistant', text });
                  void onmutate?.();
                  void refreshChips();
                }} />
            {:else if !editing && m.intent && !m.dismissed && ((m.intent.steps?.length ?? 0) > 0 || EXTENDED_PLAN_ACTIONS.has(m.intent.action))}
              <PlanCard
                intent={m.intent}
                options={m.options}
                {mode}
                autoRun={!!m.autoRun && autoMode && shouldAutoRunPlan(m.intent.steps?.length ? m.intent.steps : [{ action: m.intent.action }], mode, false)}
                onautostart={() => (m.autoRun = false)}
                onbusy={v => (m.cardBusy = v)}
                onfocus={onguide ?? onfocus}
                onop={(label, ctx) => handleOpStart(label, ctx, m)}
                onran={(result, ctx) => handleRan(result, ctx, m)}
                onautopilot={run =>
                  void startVideos(
                    {
                      script_id: run.script_id,
                      scene_ids: run.scene_ids,
                      videos_only: run.videos_only,
                      keyframes_only: run.keyframes_only,
                      resync_export: run.resync_export
                    },
                    () => (m.dismissed = true)
                  )}
              />
              <IconTip icon={X} label="Dismiss proposal" tip={m.cardBusy ? 'Wait for running action before dismissing' : 'Dismiss proposal'} disabled={!!m.cardBusy} class="self-start text-muted-foreground" onclick={()=>dismissProposal(m)} />
            {:else if !editing && m.intent && m.intent.action !== 'unknown' && !m.dismissed}
              <ActionCard
                auto={!!m.autoRun&&autoMode}
                full={mode==='full'}
                onautostart={()=>m.autoRun=false}
                onbusy={v => (m.cardBusy = v)}
                intent={m.intent}
 onbriefchange={brief=>{if(m.intent)m.intent={...m.intent,creation_brief:brief,idea:brief.idea}}}
 onreference={referenceSaved}
                options={m.options!}
                onfocus={onguide??onfocus}
                onran={(result, ctx) => handleRan(result, ctx, m)}
                onop={(label, ctx) => handleOpStart(label, ctx, m)}
                onsuggest={(text) => { input=text; focusComposer(); }}
              />
              <IconTip icon={X} label="Dismiss proposal" tip={m.cardBusy ? 'Wait for running action before dismissing' : 'Dismiss proposal'} disabled={!!m.cardBusy} class="self-start text-muted-foreground" onclick={()=>dismissProposal(m)} />
            {:else if m.dismissed && (!m.autoExecuted || m.briefSuperseded)}<p
              class="text-xs text-muted-foreground">{m.briefSuperseded?'Earlier creative brief · updated below':'Proposal dismissed from this view.'}</p>{/if}
{/snippet}

{#snippet actionCard(m: Msg, isLatest = true)}
  {#if !editing && m.intent && m.intent.action !== 'unknown' && !m.dismissed && hideExtras && !isLatest}
    <details class="mt-1 rounded-md border border-border/70 bg-muted/20 px-2.5 py-1 text-xs">
      <summary class="cursor-pointer select-none text-muted-foreground hover:text-foreground">
        Show earlier proposal ({m.intent.action.replace(/_/g, ' ')})
      </summary>
      <div class="pt-2">{@render activeActionBody(m)}</div>
    </details>
  {:else}
    {@render activeActionBody(m)}
  {/if}
{/snippet}

{#snippet chipRow(list: Chip[])}
  {#each list as c (c.label)}
    {#if c.href}
      <!-- Navigation chip: solid, with the leaving-arrow affordance. -->
      <Button
        variant="secondary"
        size="sm"
        href={c.href}
        class="min-h-8 h-auto whitespace-nowrap text-left shrink-0 rounded-full px-2.5 py-1 text-xs font-normal"
      >
        {c.label}
        <ArrowUpRight class="size-3" />
      </Button>
      {#if c.focusId}<IconTip
        icon={Crosshair}
        label={'Show on canvas: '+c.label}
        tip="Show on canvas"
        onclick={()=>(onguide??onfocus)?.(c.focusId!)} />{/if}
    {:else if c.fill}
      <!-- Pre-fill chip: outline + dashed + pen, so it reads as "edit then send"
           rather than "run now" (the solid send chips below). -->
      <Button
        variant="outline"
        size="sm"
        class="min-h-8 h-auto whitespace-nowrap text-left shrink-0 rounded-full border-dashed px-2.5 py-1 text-xs font-normal text-muted-foreground"
        disabled={busy}
        onclick={() => applyChip(c)}
      >
        <PenLine class="size-3" />
        {c.label}
      </Button>
    {:else}
      <!-- Send chip: solid, runs immediately on click. -->
      <Button
        variant="secondary"
        size="sm"
        class="min-h-8 h-auto whitespace-nowrap text-left shrink-0 rounded-full px-2.5 py-1 text-xs font-normal"
        disabled={busy}
        onclick={() => applyChip(c)}
      >
        {c.label}
      </Button>
    {/if}
  {/each}
{/snippet}



<div class="h-full flex flex-col">
  {#if switchedNote || signInNeeded}
    <div class="flex flex-wrap items-center gap-2 border-b border-border/60 px-3 py-1.5 text-[11px]">
      {#if switchedNote}<p class="text-muted-foreground">{switchedNote}</p>{/if}
      {#if signInNeeded}<a
        href="/settings#ai"
        class="inline-flex items-center rounded-md bg-amber-500/15 px-2 py-0.5 font-medium text-amber-800 dark:text-amber-300">{signInNeeded} isn't connected · Connect</a>{/if}
    </div>
  {/if}
  <MessageScroller.Provider autoScroll>
  <ScrollFollow key={`${activeSessionId}:${messages.length}:${busy}:${pendingOps.length}`} />
  <MessageScroller.Root class="flex-1 min-h-0">
    <MessageScroller.Viewport role="log" aria-label="Story conversation" class="motion-reduce:scroll-auto">
    <MessageScroller.Content class="{wide ? 'mx-auto w-full max-w-3xl ' : ''}gap-4 px-4 pt-4 pb-3">
      {#if historyLoading}<div
        role="status"
        class="flex items-center gap-2 text-sm text-muted-foreground"><LoaderCircle
          aria-hidden="true"
          class="size-4 animate-spin motion-reduce:animate-none" /><span aria-hidden="true">Loading…</span><span class="sr-only">Loading conversation…</span></div>
      {:else if historyError}<div role="alert" class="space-y-3 py-4"><h3
        class="font-semibold">Could not load conversation</h3><p
        class="text-sm text-muted-foreground">Your saved history has not been replaced. {historyError}</p><Button
        variant="outline" onclick={initPersistence}><RotateCcw class="size-4" />Retry conversation</Button></div>
      {:else if sessionRequired}<div class="space-y-3 py-4"><MessageSquare
        class="size-7 text-muted-foreground" /><h3 class="font-semibold">Connect your story assistant</h3><p
        class="text-sm text-muted-foreground">Choose a session above, or set up Codex, Claude Code or Gemini (AGY) to start planning.</p><Button
        variant="outline" href="/settings#ai">Open AI setup</Button></div>
      {:else if isEmpty}
        <div class="flex flex-col gap-4 py-3">
          <h3 class="text-lg font-semibold">{editing?'Shape your edit':selected?`Let’s work on ${selected.label}`:'Start with an idea'}</h3>
          <p class="text-sm leading-relaxed text-muted-foreground">{editing
              ? 'Select a clip, describe a change, then apply the proposal.'
              : selected
                ? 'Describe a change. You’ll review it before it runs.'
                : 'What story would you like to tell?'}</p>
          <div class="flex flex-wrap gap-2" aria-label="Conversation starters">
            {#each editing
                ? [
                    { title: 'Tighten the opening', prompt: 'Shorten the opening while keeping the story clear.' },
                    { title: 'Balance the music', prompt: 'Set the background music to a quiet level below dialogue.' }
                  ]
                : selected
                  ? [
                      ...(selected.kind === 'scene'
                        ? [
                            {
                              title: 'Check storyboard',
                              prompt: 'Audit this scene’s storyboard against its visual style and references.'
                            }
                          ]
                        : []),
                      {
                        title: 'Suggest improvements',
                        prompt: `Review ${selected.label} and suggest improvements. Do not run changes yet.`
                      }
                    ]
                  : [
                      { title: 'Build a story', prompt: 'Help me plan a story about ' },
                      { title: 'Plan the storyboard', prompt: 'Help me plan storyboard shots for ' },
                      { title: 'Develop a character', prompt: 'Help me develop a character who ' }
                    ] as starter}
              <button
                type="button"
                class="min-h-10 rounded-lg border border-border px-3 py-2 text-sm hover:bg-accent focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring"
                onclick={()=>reusePrompt(starter.prompt)}>{starter.title}</button>
            {/each}
          </div>
        </div>
      {:else}
      {#each messages as m, i (i)}
        <MessageScroller.Item messageId={'turn-'+i}>
        <Message.Root align={m.role==='user'?'end':'start'} class="group/turn">
          <Message.Content>
            <Message.Header class="text-xs font-medium text-muted-foreground">{m.role === 'user' ? 'You' : 'Story assistant'}</Message.Header>

            {#if m.text}
              <Bubble.Root
                align={m.role==='user'?'end':'start'}
                variant={m.role==='user'?'muted':'ghost'}>{#if m.role==='assistant'}<Bubble.Content class="break-words leading-relaxed"><Response
                content={m.text}
                class="text-sm [&_p]:my-2 [&_ul]:my-2 [&_ol]:my-2" /></Bubble.Content>{:else}<Bubble.Content
                  class="whitespace-pre-wrap break-words leading-relaxed">{#if m.attachments?.length}<span
                  class="mb-2 flex flex-wrap gap-2">{#each m.attachments as a (a.id)}{#if a.kind==='image'}<img
                class="size-20 rounded-md object-cover"
                src={thumbUrl(a.file_path,160)??mediaUrl(a.file_path)??''}
                alt={a.name}/>{:else}<video
                class="size-20 rounded-md object-cover"
                src={mediaUrl(a.file_path)??''}
                muted
                preload="metadata"
                aria-label={a.name}></video>{/if}{/each}</span>{/if}{m.text}</Bubble.Content>{/if}</Bubble.Root>

            {/if}
            {#if m.role==='assistant'&&assumptionLine(m.intent?.decision)}<p
              class="text-xs text-muted-foreground">{assumptionLine(m.intent?.decision)}</p>{/if}
            {#if m.role==='assistant'&&isAsking(m.intent?.decision)}<div
              class="mt-1 space-y-2"><p class="text-sm font-medium">{normalizeDecision(m.intent?.decision).question}</p>{#if i===messages.length-1&&answerChips(m.intent?.decision).length}<div
                class="flex flex-wrap items-center gap-1.5"
                aria-label="Quick replies">{#each answerChips(m.intent?.decision) as c (c.label)}<Button
                variant="secondary"
                size="sm"
                class="min-h-9 h-auto whitespace-normal text-left shrink-0 rounded-full px-3 text-xs font-normal"
                disabled={busy}
                onclick={() => sendAnswer(c)}>{c.label}</Button>{/each}</div>{/if}</div>{/if}
            {#if m.intent?.action==='unknown' && m.state?.next_steps?.length && !isAsking(m.intent?.decision)}<ol
              class="list-decimal space-y-1 pl-5 text-sm">{#each m.state.next_steps as step}<li>{step}</li>{/each}</ol>{/if}
            {#if m.repairContext}<Button
              variant="outline"
              size="sm"
              class="mt-2"
              disabled={busy||repairingContext}
              onclick={()=>repairContext(m)}>{#if repairingContext}<LoaderCircle class="size-3.5 animate-spin motion-reduce:animate-none" />{:else}<Wrench class="size-3.5" />{/if}{repairingContext?'Repairing…':'Repair chat context'}</Button>{/if}
            {#if m.storyStage==='awaiting_character_review'}<div class="space-y-2">
              {#if m.storyCheckError}
                <p role="alert" class="text-xs text-destructive">Could not check references: {m.storyCheckError}</p>
              {:else}
                <p class="text-xs text-muted-foreground">{m.storyReady?'References ready. Continue to scene images.':'Fix missing or excluded references before continuing:'}</p>
                {#if !m.storyReady && m.storyMissingRefs?.length}
                  <div class="flex flex-wrap gap-1.5">
                    {#each m.storyMissingRefs as ref (ref.href + ref.label)}
                      <a href={ref.href} class="inline-flex items-center rounded-md border border-border px-2 py-0.5 text-xs hover:bg-accent">{ref.label}</a>
                    {/each}
                  </div>
                {/if}
              {/if}
              <div class="flex flex-wrap items-center gap-2">
                <Button
                  size="sm"
                  disabled={!m.storyReady||continuingStory||busy||checkingStoryRefs}
                  onclick={()=>continueStory(m)}>{#if continuingStory}<LoaderCircle class="size-3.5 animate-spin motion-reduce:animate-none" />{:else}<ArrowRight class="size-3.5" />{/if}{continuingStory?'Creating storyboard images…':'Continue storyboarding'}</Button>
                <Button
                  size="sm"
                  variant="outline"
                  disabled={checkingStoryRefs||continuingStory}
                  onclick={()=>refreshStoryApprovals()}>{checkingStoryRefs?'Checking…':'Recheck references'}</Button>
              </div>
            </div>{/if}
            {#if m.retry&&!m.repairContext}<div class="mt-2 flex flex-wrap items-center gap-2">
              <Button
                variant="outline"
                size="sm"
                disabled={busy}
                onclick={()=>reusePrompt(m.retry??'')}><RotateCcw class="size-3.5" />Edit &amp; retry</Button>
              {#if m.retryAction}
                <a href={m.retryAction.href} class="text-xs underline underline-offset-4">{m.retryAction.label}</a>
              {/if}
            </div>{/if}
            <ActivityView events={messageActivity(m)} />
            {#if m.op?.status === 'running' && !m.autopilotOp && m.op?.serverOpId}
              <div class="mt-2 flex items-center justify-between gap-2 rounded-lg border border-border bg-muted/30 px-2.5 py-1.5 text-xs">
                <span class="truncate text-muted-foreground">{m.op.label}</span>
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  class="h-7 rounded-full px-2.5 text-xs"
                  disabled={!!m.cancellingOp}
                  onclick={async () => {
                    const sid = m.op?.serverOpId;
                    if (!sid || m.cancellingOp) return;
                    m.cancellingOp = true;
                    try {
                      await cancelOp(sid, { cancelRenderJobs: true });
                    } catch (e) {
                      m.cancellingOp = false;
                      m.warnings = [...(m.warnings ?? []), `Could not stop: ${errorMessage(e)}`];
                    }
                  }}
                >
                  <Square class="size-3 fill-current" />
                  {m.cancellingOp ? 'Stopping…' : 'Stop'}
                </Button>
              </div>
            {/if}
            {#if m.op?.status === 'running' && m.autopilotOp}
              <div class="mt-2 rounded-lg border border-border bg-muted/30 p-2.5 text-xs space-y-2">
                <div class="flex flex-wrap items-center justify-between gap-2">
                  <div class="flex items-center gap-2 min-w-0">
                    <LoaderCircle class="size-3.5 shrink-0 animate-spin text-primary motion-reduce:animate-none" />
                    <span class="font-medium">
                      {#if m.opProgress?.step && m.opProgress?.total_steps}
                        Step {m.opProgress.step} of {m.opProgress.total_steps} ·
                      {/if}
                      {m.op.label}
                    </span>
                  </div>
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    class="h-7 rounded-full px-2.5 text-xs"
                    disabled={!!m.cancellingOp}
                    onclick={() => void stopAutopilotOp(m)}
                  >
                    <Square class="size-3 fill-current" />
                    {m.cancellingOp ? 'Stopping…' : 'Interrupt'}
                  </Button>
                </div>
                {#if m.opProgress?.history?.length}
                  <details class="text-[11px] text-muted-foreground">
                    <summary class="cursor-pointer select-none hover:text-foreground">
                      Progress log ({m.opProgress.history.length} step{m.opProgress.history.length === 1 ? '' : 's'})
                    </summary>
                    <ul class="mt-1 space-y-0.5 pl-3 list-disc">
                      {#each m.opProgress.history as entry, hi (hi)}
                        <li>{entry.stage}</li>
                      {/each}
                    </ul>
                  </details>
                {/if}
              </div>
            {/if}
            {#if normalizeActivity(m.activity).some(e=>e.kind==='subagent'&&e.status==='done')}<Button
              variant="outline"
              size="sm"
              class="self-start"
              disabled={busy}
              onclick={()=>prepareReviewChanges(m)}><ListChecks class="size-3.5" />Prepare changes from review</Button>{/if}
            {#if m.thumbs?.length}
              <div class="mt-2 flex flex-wrap gap-1.5">
                {#each m.thumbs as t (t.src)}
                  <a href="/library?tab=media" title="{t.alt} — view in Media">
                    <img
                      src={t.src}
                      alt={t.alt}
                      loading="lazy"
                      class="size-16 rounded-md border border-border object-cover transition-opacity hover:opacity-80"
                    />
                  </a>
                {/each}
              </div>
            {/if}
            {#if m.chips?.length}
              <div class="mt-2 flex flex-wrap items-center gap-1.5">
                {@render chipRow(m.chips)}
              </div>
            {/if}
            {#if m.warnings?.length}
              <div class="mt-2 space-y-1">
                {#each m.warnings as w (w)}
                  <p class="flex items-start gap-1.5 text-amber-500 text-xs">
                    <TriangleAlert class="size-3.5 shrink-0 mt-0.5" />
                    <span>{w}</span>
                  </p>
                {/each}
              </div>
            {/if}
            {#if m.editProposal}
              <ChatEditProposal
                bind:proposal={m.editProposal}
                {editing}
                onretry={() => reusePrompt('Prepare an updated edit proposal matching my current timeline.')}
              />
            {/if}
            {#if m.references?.length}
              <div class="mt-2 space-y-1.5">
                <p class="text-[11px] font-medium uppercase tracking-wide text-muted-foreground">Reference images</p>
                <div class="grid grid-cols-2 gap-2 sm:grid-cols-4">
                  {#each m.references as refItem (refItem.asset_id)}
                    <a
                      href={refItem.character_id ? `/characters` : `/library?tab=media`}
                      class="overflow-hidden rounded-md border border-border bg-muted/20 hover:border-foreground/50"
                    >
                      {#if refItem.file_path && mediaUrl(refItem.file_path)}
                        <img
                          src={thumbUrl(refItem.file_path, 280) ?? mediaUrl(refItem.file_path) ?? ''}
                          alt={refItem.name}
                          loading="lazy"
                          class="aspect-square w-full object-cover"
                        />
                      {/if}
                      <div class="px-2 py-1">
                        <p class="truncate text-xs font-medium">{refItem.name}</p>
                        <p class="truncate text-[10px] capitalize text-muted-foreground">{refItem.kind}</p>
                      </div>
                    </a>
                  {/each}
                </div>
              </div>
            {/if}
            {#if m.photos?.length}
              <div class="mt-2 grid grid-cols-2 gap-2 sm:grid-cols-3">
                {#each m.photos as p (p.scene_id)}
                  <a
                    href={`/?view=story&scene_id=${encodeURIComponent(p.scene_id)}`}
                    class="overflow-hidden rounded-md border border-border bg-muted/20 hover:border-foreground/50"
                  >
                    {#if p.file_path && mediaUrl(p.file_path)}
                      <img src={thumbUrl(p.file_path, 360) ?? mediaUrl(p.file_path) ?? ''} alt={p.title} loading="lazy" class="aspect-video w-full object-cover" />
                    {/if}
                    <p class="truncate px-2 py-1 text-xs">{p.title}</p>
                  </a>
                {/each}
              </div>
            {/if}
            {#if m.checkpoint && !m.checkpointConfirmed}
              <div class="mt-2 flex flex-wrap items-center gap-2 rounded-lg border border-primary/30 bg-primary/5 p-2.5">
                <Button
                  type="button"
                  size="sm"
                  class="rounded-full px-3.5"
                  onclick={() => confirmCheckpointRun(m)}
                >
                  <Check class="size-3.5" />
                  {m.checkpoint === 'clips_ready' ? 'Confirm & export final video' : 'Confirm & render videos'}
                </Button>
                <span class="text-xs text-muted-foreground">
                  {m.checkpoint === 'clips_ready'
                    ? 'Inspect scene clips above or in All videos before exporting.'
                    : 'Inspect cast & location reference images above, then confirm to render video.'}
                </span>
              </div>
            {/if}
            {#if m.video}
              <!-- svelte-ignore a11y_media_has_caption -->
              <video class="mt-2 max-h-96 w-full rounded-md bg-black" src={mediaUrl(m.video)??''} controls playsinline></video>
              <Button size="sm" variant="outline" class="self-start rounded-full px-4" href={mediaUrl(m.video)??''} download aria-label="Download video"><Download class="size-3.5" />Download</Button>
            {/if}
            {#if m.stuck}
              <StuckVideo jobId={m.stuck.job_id} service={m.stuck.service} onsettled={check=>offerResume(m,check)} />
            {/if}
            {#if m.selfChecks?.length}
              <div class="mt-1 grid gap-2">{#each m.selfChecks as f (f.kind + f.id)}<div><p
                class="text-xs font-medium">{f.label}{#if f.problem}<span class="font-normal text-muted-foreground"> · {f.problem}</span>{/if}</p><SelfCheck
                kind={f.kind} id={f.id} load onchange={()=>void onmutate?.()} /></div>{/each}</div>
            {/if}
            {#if m.surface}<A2UINode
              surface={m.surface}
              id="body"
              disabled={busy}
              onaction={(name, source, context) => surfaceAction(m, name, source, context)}>{#snippet custom()}{@render actionCard(m, i === messages.length - 1)}{/snippet}</A2UINode>
            {:else}{@render actionCard(m, i === messages.length - 1)}{/if}
            {#if m.role==='user'}<Message.Footer
              class="opacity-0 transition-opacity group-hover/turn:opacity-100 focus-within:opacity-100 [@media(hover:none)]:opacity-100"><IconTip
              icon={Pencil}
              label="Edit & resend"
              tip="Put this message back in the box to edit and send again"
              disabled={busy}
              onclick={()=>reusePrompt(m.text)} /><IconTip
              icon={checkpointPrompts.includes(m.text)?BookmarkCheck:Bookmark}
              label={checkpointPrompts.includes(m.text)?'Unsave':'Save prompt'}
              tip={checkpointPrompts.includes(m.text)?'Unsave this prompt':'Keep this prompt handy to reuse later'}
              disabled={busy}
              aria-pressed={checkpointPrompts.includes(m.text)}
              onclick={()=>toggleCheckpoint(m)} /></Message.Footer>{/if}
          </Message.Content>
        </Message.Root>
        {#if m.role==='user'&&checkpointPrompts.includes(m.text)}<Marker.Root
          variant="separator"><Marker.Content class="flex flex-wrap items-center gap-2">Saved prompt<Button
          variant="outline"
          size="sm"
          aria-label="Use prompt"
          onclick={()=>reusePrompt(m.text)}><CornerDownLeft class="size-3.5" />Use</Button></Marker.Content></Marker.Root>{/if}
        </MessageScroller.Item>
      {/each}
      {/if}
      {#if !hideExtras&&!editing&&guidedSteps.length&&!busy}<section
        aria-label="Suggested next steps"
        class="space-y-2 border-t pt-3"><h4 class="text-sm font-medium">Next step</h4><div
          class="flex flex-wrap gap-2">{@render chipRow(guidedSteps)}</div><p
          class="text-xs text-muted-foreground">Suggestions focus the canvas and prepare your request. Review the proposal before running it.</p></section>{/if}
      {#if pendingOps.length}<ActivityView
        events={[{kind:'queue',title:'Work in progress',status:'running',items:pendingOps.map(m=>({title:m.op!.label,status:'running'}))}]} />{/if}
      {#if busy&&!(reviewMode&&specialistSupported)}
        <MessageScroller.Item messageId="working"><Message.Root><Message.Content><div
          role="status"
          class="flex items-center gap-2 text-sm text-muted-foreground"><LoaderCircle
            aria-hidden="true"
            class="size-4 animate-spin motion-reduce:animate-none" /><span aria-hidden="true">Working…</span><span class="sr-only">Working on your story…</span></div></Message.Content></Message.Root></MessageScroller.Item>
      {/if}
    </MessageScroller.Content>
    </MessageScroller.Viewport>
    <MessageScroller.Button aria-label="Jump to latest message" class="motion-reduce:transition-none" />
  </MessageScroller.Root>
  </MessageScroller.Provider>

  <ChatComposer
    bind:input
    bind:inputWrapper
    bind:dragging
    bind:reviewMode
    bind:attachments
    bind:referenceURL
    bind:referenceOpen
    {mode}
    {checkpoints}
    {attaching}
    {attachError}
    editing={!!editing}
    {selected}
    {isEmpty}
    {busy}
    pendingCount={pendingOps.length}
    {stoppingOps}
    {historyLoading}
    {sessionRequired}
    {historyError}
    {activeSessionId}
    {cancelling}
    {cancelError}
    {stageSummary}
    {stageData}
    {decisions}
    {decisionNames}
    {guidedSteps}
    {chips}
    {specialistSupported}
    {hideExtras}
    {wide}
    {chipRow}
    {onclear}
    onclearChat={clearChat}
    onforgetDecision={forgetDecision}
    onaskOptions={() =>
      void send('Summarize where this project stands right now, list any problems or flagged clips, and give me clear options to decide what to do next.')}
    onquickSend={text => void send(text)}
    onattachFiles={attachFiles}
    oncomposerPaste={onComposerPaste}
    oncomposerDrop={onComposerDrop}
    onsetMode={setMode}
    oncheckpointsChange={setCheckpoints}
    onstopRunning={stopRunningOps}
    bind:allowSpeechEdits
    {queuedMessages}
    {mentionItems}
    onattachExistingAsset={attachExistingAsset}
    onremoveQueued={removeQueued}
    oninterruptSend={interruptAndSteer}
    onsend={send}
    onstopPlanning={stopPlanning}
  />
</div>
<Dialog.Root bind:open={referenceOpen}><Dialog.Content
  class="max-h-[90dvh] overflow-y-auto sm:max-w-xl"><Dialog.Header><Dialog.Title>Style reference</Dialog.Title><Dialog.Description>Start with an image, video or public link. Edit the extracted direction before using it.</Dialog.Description></Dialog.Header><StyleReference
    initialURL={referenceURL}
    onsaved={referenceSaved}/></Dialog.Content></Dialog.Root>
