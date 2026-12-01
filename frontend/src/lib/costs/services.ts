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

export function serviceName(provider: string | null | undefined): string {
  return (provider && names[provider]) || 'The video service';
}
