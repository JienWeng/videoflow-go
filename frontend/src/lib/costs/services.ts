import { DIRECTOR_ENGINE_NAMES } from '../director/session-state.ts';

// The names the owner knows each video service by, keyed by the app's service id.
// The second row names services the app no longer uses; old videos and costs still do.
const names: Record<string, string> = {
  fal: 'fal.ai',
  byteplus: 'BytePlus',
  openrouter: 'OpenRouter',
  argolink: 'ArgoLink',
  loopling: 'Loopling',
  replicate: 'Replicate',
  kie: 'Kie.ai',
  wavespeed: 'WaveSpeed',
  runway: 'Runway'
};

/** Full provider display map shared by the Cost Report and Video Services views. */
export const ALL_SERVICES: Record<string, string> = {
  ...names,
  ...DIRECTOR_ENGINE_NAMES,
  openai: 'OpenAI',
  gemini: 'Google Gemini',
  fish: 'Fish Audio',
  elevenlabs: 'ElevenLabs'
};

export function serviceName(provider: string | null | undefined): string {
  return (provider && names[provider]) || 'The video service';
}

export function costServiceName(provider: string | null | undefined): string {
  if (!provider) return 'Unknown';
  return ALL_SERVICES[provider] ?? provider;
}
