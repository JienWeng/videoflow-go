export function mediaKind(asset: { file_path?: string | null; type?: string | null }): 'video' | 'audio' | 'image' | 'other' {
  const path = asset.file_path ?? '';
  if (/\.(mp4|webm|mov|m4v|avi)$/i.test(path) || asset.type === 'video') return 'video';
  if (/\.(mp3|m4a|aac|wav|ogg|flac|opus)$/i.test(path) || asset.type === 'audio') return 'audio';
  if (/\.(png|jpe?g|webp|gif|avif|svg)$/i.test(path) || asset.type === 'image') return 'image';
  return 'other';
}

export function typeLabel(value: string | null | undefined): string {
  if (value === 'location' || value === 'background') return 'Background / Location';
  const text = (value || 'other').replaceAll('_', ' ');
  return text.charAt(0).toUpperCase() + text.slice(1);
}

export function characterMatches(
  character: { name?: string; description?: string; appearance?: string; personality?: string },
  query: string
): boolean {
  return [character.name, character.description, character.appearance, character.personality]
    .join(' ')
    .toLocaleLowerCase()
    .includes(query.trim().toLocaleLowerCase());
}

/** Saved library readiness; file existence is checked by the backend before use. */
export function assetReadiness(asset: {
  file_path?: string | null;
  metadata_json?: { consistency_review?: string } | null;
}): 'excluded' | 'has-file' | 'missing' {
  if (asset.metadata_json?.consistency_review === 'rejected') return 'excluded';
  return asset.file_path ? 'has-file' : 'missing';
}

export function latestAssetVersions<
  T extends {
    id: string;
    created_at?: string;
    metadata_json?: { variant_group_id?: string } | null;
  }
>(assets: T[]): T[] {
  const groups = new Map<string, T>();
  for (const asset of assets) {
    const key = asset.metadata_json?.variant_group_id || asset.id;
    const old = groups.get(key);
    if (!old || (asset.created_at ?? '').localeCompare(old.created_at ?? '') > 0) groups.set(key, asset);
  }
  return [...groups.values()];
}
