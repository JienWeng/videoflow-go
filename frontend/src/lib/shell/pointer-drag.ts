/** Capture pointer drag events on an element and clean up all listeners on completion or cancel. */
export function startPointerDrag(
  event: PointerEvent,
  handlers: { onMove: (e: PointerEvent) => void; onEnd?: () => void }
): void {
  const target = event.currentTarget as HTMLElement;
  try {
    target.setPointerCapture(event.pointerId);
  } catch {
    /* Pointer capture is unavailable in synthetic/fallback environments. */
  }
  const move = (next: PointerEvent) => handlers.onMove(next);
  const end = () => {
    target.removeEventListener('pointermove', move);
    target.removeEventListener('pointerup', end);
    target.removeEventListener('pointercancel', end);
    target.removeEventListener('lostpointercapture', end);
    handlers.onEnd?.();
  };
  target.addEventListener('pointermove', move);
  target.addEventListener('pointerup', end);
  target.addEventListener('pointercancel', end);
  target.addEventListener('lostpointercapture', end);
}
