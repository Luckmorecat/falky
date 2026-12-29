export const MAX_VOLUME = 2;

/** Volumes run in twentieths, and 100% holds the handle a little: it is where everyone starts. */
export function settleVolume(v: number): number {
  return Math.abs(v - 1) < 0.06 ? 1 : Math.round(v * 20) / 20;
}
