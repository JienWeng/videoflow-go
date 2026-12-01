/** Send only fields edited here; another view may have saved other fields. */
export function changedFields(
  draft: Record<string, unknown>,
  baseline: Record<string, unknown> | undefined,
  fields: readonly string[] = Object.keys(draft)
): Record<string, unknown> {
  return Object.fromEntries(fields.filter(key => draft[key] !== baseline?.[key]).map(key => [key, draft[key]]));
}

export function mergeDraft<T extends Record<string, unknown>>(
  saved: T,
  draft: Record<string, unknown> | undefined,
  baseline: Record<string, unknown> | undefined,
  fields: readonly string[]
): T {
  return draft ? { ...saved, ...changedFields(draft, baseline, fields) } : saved;
}
