/**
 * How much of the screen the on-screen keyboard covers, as `--kb` on the root.
 *
 * Android Chrome shrinks the page for the keyboard (`interactive-widget=resizes-content`),
 * so there it stays 0. iOS Safari leaves the page full height and slides it up under
 * the keyboard instead; there the covered part is the layout height less the visible one,
 * and the page is put back where it was so the chat can stand on the keyboard itself.
 */
export function watchKeyboard(): void {
  const vv = window.visualViewport;
  if (!vv) return;
  const root = document.documentElement;
  let last = -1;
  const update = () => {
    // Pinch-zoom shrinks the visual viewport too; that is not a keyboard.
    const covered = vv.scale > 1.01 ? 0 : Math.max(0, Math.round(window.innerHeight - vv.height));
    // Below this it is the URL bar settling, not a keyboard.
    const kb = covered > 80 ? covered : 0;
    if (kb && (vv.offsetTop || window.scrollY)) window.scrollTo(0, 0);
    if (kb === last) return;
    last = kb;
    root.style.setProperty('--kb', `${kb}px`);
    root.classList.toggle('kb-open', kb > 0);
  };
  vv.addEventListener('resize', update);
  vv.addEventListener('scroll', update);
  update();
}
