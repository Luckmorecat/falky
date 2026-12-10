/** Copies a link; false when the browser refuses, so the person copies it by hand. */
export function copyLink(url: string): Promise<boolean> {
  return (navigator.clipboard?.writeText(url) ?? Promise.reject(new Error('clipboard unavailable'))).then(() => true, () => false);
}
