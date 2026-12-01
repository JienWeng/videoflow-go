/** Shapes of the chat endpoints (POST /chat, /chat/review, GET /chat/capabilities). */
import type { CreativeBrief } from '../brief/brief';
import type { ChatDecision } from './decision';
export type { ChatDecision, DecisionAnswer } from './decision';

/** A scene, character or output the action card can target. */
export interface ChatOption {
  id: string;
  title?: string;
  name?: string;
  video?: string | null;
  summary?: string;
  duration?: number;
  description?: string;
  appearance?: string;
  personality?: string;
  script_id?: string;
  episode_number?: number;
  episode_title?: string;
  scene_order?: number;
}

export interface ChatAssetOption {
  id: string;
  name: string;
  type: string;
  description?: string;
  file_path: string;
  is_image?: boolean;
}

export interface ChatEpisodeOption {
  script_id: string;
  number: number;
  title: string;
  scene_count: number;
}

export interface ChatOptions {
  scenes: ChatOption[];
  characters: ChatOption[];
  outputs: ChatOption[];
  assets?: ChatAssetOption[];
  episodes?: ChatEpisodeOption[];
}

/** A video service the assistant offers to switch to (switch_video_service). */
export interface VideoSwitchChoice {
  mode: 'manual' | 'cheapest';
  model: string;
  provider: string;
  label: string;
  per_second: number;
}

/**
 * The assistant's proposed action (agents.ChatIntentResponse plus the fields
 * internal/api/chat.go adds). Cards built in the browser carry only some of them.
 */
export interface ChatIntent {
  action: string;
  reply?: string;
  editor_panel?: string;
  character_changes?: Record<string, string>;
  creation_brief?: CreativeBrief | Record<string, unknown>;
  asset_type?: string;
  asset_id?: string;
  asset_name?: string;
  asset_url?: string;
  asset_changes?: Record<string, string>;
  operation?: string;
  director_proposal?: string;
  scene_id?: string | null;
  after_scene_id?: string | null;
  character_id?: string | null;
  cast_ids?: string[];
  shot_id?: string | null;
  shot_ids?: string[];
  shots?: { id: string; shot_order: number; prompt: string }[];
  shot_details?: { duration?: number; camera?: string; movement?: string };
  output_id?: string | null;
  language?: string | null;
  idea?: string | null;
  style?: string;
  scene_count?: number | null;
  confidence?: number;
  script_id?: string;
  episode_number?: number;
  episode_title?: string;
  scene_ids?: string[];
  scenes?: { id: string; title: string; duration?: number }[];
  job_id?: string;
  scene_title?: string;
  service?: string;
  waiting_reason?: string;
  video_switch?: VideoSwitchChoice;
  /** set_sound_mode: "together" or "voice_first". */
  sound_mode?: 'together' | 'voice_first';
  /** generate_character_references: who is drawn and how many picture calls it takes. */
  character_ids?: string[];
  characters?: { id: string; name: string }[];
  image_calls?: number;
  /** repair_clip_speech: the clip whose speech the check flagged, and what it heard. */
  clip_label?: string;
  issue?: string;
  /** Ask or decide (internal/api/chat_decision.go); read it through decision.mjs. */
  decision?: ChatDecision;
  /** Decision-log entries the assistant kept from this reply (its remember list). */
  remembered?: { key: string; value: string; source: string }[];
  /** storyboard: whether an existing scene opening image is present and editable via img2img. */
  edit_current?: boolean;
  has_storyboard?: boolean;
  current_storyboard_url?: string;
  /** finish_video / render_scenes: scene photos still needed before spending video credits. */
  needs_storyboards?: boolean;
  missing_storyboard_scenes?: string[];
}

/** One entry of the project's decision log (GET /decisions, internal/db/decisions.go). */
export interface ProjectDecision {
  key: string;
  value: string;
  source: 'user' | 'assistant';
  created_at: string;
}

/** Backend project-state snapshot attached to the chat reply. */
export interface ChatProjectState {
  characters: number;
  has_style: boolean;
  scripts: number;
  scenes: {
    id: string;
    title: string;
    expanded: boolean;
    has_shots: boolean;
    has_storyboard: boolean;
    rendered: boolean;
  }[];
  next_steps: string[];
}

/** POST /chat */
export interface ChatReply {
  intent: ChatIntent & { reply: string };
  options: ChatOptions;
  state: ChatProjectState;
  warnings?: string[];
  activity?: unknown;
  session_id?: string;
  context_revision?: string;
  /** POST /a2ui only: the turn's A2UI surface id; the card reports its result on it. */
  a2ui_surface?: string;
}

/** One specialist's answer in POST /chat/review (specialistResult). */
export interface SpecialistResult {
  id: string;
  role: string;
  name: string;
  status: string;
  summary: string;
  suggestions: string[];
  error?: string;
}

/** POST /chat/review */
export interface ChatReview {
  reply: string;
  subagents?: SpecialistResult[];
}

/** GET /chat/capabilities */
export interface ChatCapabilities {
  subagents: {
    supported: boolean;
    engine?: string;
    mode?: string;
    roles?: { id: string; name: string }[];
    reason?: string;
  };
}

/** What StuckVideo reports once a waiting video request is settled. */
export interface StuckCheck {
  job_id: string;
  scene_id?: string;
  service: string;
  outcome: 'found' | 'failed' | 'unknown';
  message: string;
}

/** Passed up with a card's result so the chat can propose the next step. */
export interface RunContext {
  action: string;
  characterId?: string;
  sceneId?: string;
  shotId?: string;
  assetId?: string;
  scriptId?: string;
  outputId?: string;
}

/** Voice first: the dialogue track of one clip of a scene. */
export interface VoiceTrack {
  unit_index: number;
  shot_ids: string[];
  asset_id?: string;
  url?: string;
  seconds: number;
  clip_seconds: number;
  ready: boolean;
  cached?: boolean;
  too_long?: boolean;
  lines: { line_id: string; text: string; speaker: string; character_id?: string; start: number; duration: number }[];
}
