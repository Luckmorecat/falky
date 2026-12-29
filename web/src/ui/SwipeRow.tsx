import { type PointerEvent, type ReactNode, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useSyncExternalStore } from 'react';
import { effectsReduced } from '../fx/ticker';
import { rubber, spring, step, velocity } from './SwipeAction';

// ———————————————————————————————————————— gesture: pure, tested

/** Width of one action button behind a row, the gap between them and the inset at the row's end. */
export const ACTION = 108;
export const ACTION_GAP = 6;
export const ACTION_INSET = 12;
/** How far the finger moves before the row decides between sliding and leaving it to the page's scroll. */
export const SLOP = 8;
const FLICK = 380; // px/s: a throw that opens or closes on its own

export const actionsWidth = (count: number) => (count > 0 ? count * ACTION + (count - 1) * ACTION_GAP + ACTION_INSET : 0);

/** Which way a gesture goes once it has moved far enough to tell; vertical wins a tie, so scrolling never sticks. */
export function decideAxis(dx: number, dy: number, slop = SLOP): 'x' | 'y' | null {
  if (Math.hypot(dx, dy) < slop) return null;
  return Math.abs(dx) > Math.abs(dy) * 1.2 ? 'x' : 'y';
}

/** The row's offset: 0 closed, -width open, banded past either end. */
export const rowOffset = (x: number, width: number) => rubber(x + width, width, 44) - width;

/** Whether letting go at offset x (px, ≤ 0 is towards open) while moving at v (px/s) leaves the row open. */
export function settleOpen(x: number, v: number, width: number): boolean {
  if (width <= 0) return false;
  if (v <= -FLICK) return true;
  if (v >= FLICK) return false;
  return x < -width * 0.45;
}

// ———————————————————————————————————————— the row

const touchQuery = '(pointer: coarse)';
/** Touch screens slide rows open; a mouse or trackpad keeps the buttons on the row. */
export function useTouchRows(): boolean {
  const list = useMemo(() => (typeof matchMedia === 'function' ? matchMedia(touchQuery) : null), []);
  const subscribe = useCallback((listener: () => void) => {
    list?.addEventListener('change', listener);
    return () => list?.removeEventListener('change', listener);
  }, [list]);
  return useSyncExternalStore(subscribe, () => list?.matches ?? true, () => true);
}

export type RowAction = { id: string; label: string; tone: 'neutral' | 'danger'; icon?: ReactNode; onAction(): void };

const SNAP = spring(0.4, 0.14);
const frame = (fn: FrameRequestCallback) => (typeof requestAnimationFrame === 'function' ? requestAnimationFrame(fn) : window.setTimeout(() => fn(performance.now()), 16));
const unframe = (id: number) => (typeof cancelAnimationFrame === 'function' ? cancelAnimationFrame(id) : clearTimeout(id));
const stamp = (ev: { timeStamp: number }) => ev.timeStamp || performance.now();

type Gesture = { id: number; x0: number; y0: number; from: number; axis: 'x' | 'y' | null; samples: { t: number; x: number }[] };

/**
 * A row that slides left under the finger to show solid buttons at its end, as in a mail app.
 * The buttons are a shortcut for touch: they are hidden from screen readers and the keyboard,
 * which use the row's own buttons. Only one row is open at a time; the owner keeps which.
 */
export function SwipeRow({ open, onOpenChange, actions, disabled, children, className = '' }: {
  open: boolean;
  onOpenChange(open: boolean): void;
  actions: RowAction[];
  disabled?: boolean;
  children: ReactNode;
  className?: string;
}) {
  const touch = useTouchRows();
  const root = useRef<HTMLDivElement>(null);
  const front = useRef<HTMLDivElement>(null);
  const back = useRef<HTMLDivElement>(null);
  const width = actionsWidth(actions.length);
  const s = useRef({ x: 0, v: 0, target: 0, raf: 0, last: 0, gesture: null as Gesture | null });
  const change = useRef(onOpenChange);
  change.current = onOpenChange;

  const paint = () => {
    const { x } = s.current;
    if (front.current) front.current.style.transform = x ? `translate3d(${x.toFixed(2)}px,0,0)` : '';
    if (back.current) {
      const shown = Math.max(0, -x);
      back.current.style.width = `${Math.max(width, shown).toFixed(2)}px`;
      back.current.style.transform = `translate3d(${Math.max(0, width - shown).toFixed(2)}px,0,0)`;
      back.current.style.visibility = shown > 0.5 ? 'visible' : 'hidden';
    }
    root.current?.toggleAttribute('data-open', x < -0.5);
  };
  const loop = (t: number) => {
    const r = s.current;
    r.raf = 0;
    const dt = Math.min(0.05, r.last ? (t - r.last) / 1000 : 1 / 60);
    r.last = t;
    [r.x, r.v] = step(r.x, r.v, r.target, SNAP, dt);
    const settled = Math.abs(r.x - r.target) < 0.3 && Math.abs(r.v) < 5;
    if (settled) { r.x = r.target; r.v = 0; }
    paint();
    if (!settled) r.raf = frame(loop);
  };
  const go = (target: number, v = 0) => {
    const r = s.current;
    r.target = target; r.v = v;
    if (effectsReduced()) { r.x = target; r.v = 0; paint(); return; }
    if (!r.raf) { r.last = 0; r.raf = frame(loop); }
  };

  // The owner decides; the row follows (another row opened, a tap elsewhere, a scroll).
  useLayoutEffect(() => {
    if (!touch) return;
    if (!s.current.gesture?.axis) go(open ? -width : 0, s.current.v);
  }, [open, width, touch]); // eslint-disable-line react-hooks/exhaustive-deps -- go reads refs only
  useEffect(() => () => { unframe(s.current.raf); s.current.raf = 0; }, []);

  // While open, a touch anywhere else or a scroll closes it.
  useEffect(() => {
    if (!open || !touch) return;
    const away = (ev: Event) => { if (!(ev.target instanceof Node) || !root.current?.contains(ev.target)) change.current(false); };
    const scrolled = () => { if (!s.current.gesture) change.current(false); };
    document.addEventListener('pointerdown', away, true);
    window.addEventListener('scroll', scrolled, true);
    return () => { document.removeEventListener('pointerdown', away, true); window.removeEventListener('scroll', scrolled, true); };
  }, [open, touch]);

  if (!touch || !actions.length) return <>{children}</>;

  const down = (ev: PointerEvent<HTMLDivElement>) => {
    const r = s.current;
    if (disabled || (ev.pointerType === 'mouse' && ev.button !== 0)) return;
    if ((ev.target as Element).closest?.('button, a, input')) return;
    r.gesture = { id: ev.pointerId, x0: ev.clientX, y0: ev.clientY, from: r.x, axis: null, samples: [{ t: stamp(ev), x: ev.clientX }] };
  };
  const move = (ev: PointerEvent<HTMLDivElement>) => {
    const r = s.current, g = r.gesture;
    if (!g || g.id !== ev.pointerId) return;
    const dx = ev.clientX - g.x0, dy = ev.clientY - g.y0;
    if (!g.axis) {
      g.axis = decideAxis(dx, dy);
      if (!g.axis) return;
      if (g.axis === 'y') { r.gesture = null; return; } // the page scrolls; touch-action leaves it to the browser
      try { ev.currentTarget.setPointerCapture(ev.pointerId); } catch { /* the gesture still works inside */ }
      g.x0 += Math.sign(dx) * SLOP; // no jump by the slop
      unframe(r.raf); r.raf = 0;
      root.current?.setAttribute('data-drag', '');
    }
    g.samples.push({ t: stamp(ev), x: ev.clientX });
    while (g.samples.length > 2 && stamp(ev) - g.samples[0]!.t > 90) g.samples.shift();
    r.x = rowOffset(g.from + ev.clientX - g.x0, width);
    r.v = velocity(g.samples);
    paint();
  };
  const up = (ev: PointerEvent<HTMLDivElement>) => {
    const r = s.current, g = r.gesture;
    if (!g || g.id !== ev.pointerId) return;
    r.gesture = null;
    root.current?.removeAttribute('data-drag');
    if (g.axis === 'x') {
      g.samples.push({ t: stamp(ev), x: ev.clientX });
      const v = velocity(g.samples);
      const next = settleOpen(r.x, v, width);
      // Past an edge the row moves slower than the finger, and so does the spring it hands off to.
      go(next ? -width : 0, r.x > 0 || r.x < -width ? v * 0.3 : v);
      if (next !== open) change.current(next);
      return;
    }
    // A plain tap: an open row closes, a closed one shows its buttons.
    change.current(!open);
  };
  const cancel = (ev: PointerEvent<HTMLDivElement>) => {
    const r = s.current, g = r.gesture;
    if (!g || g.id !== ev.pointerId) return;
    r.gesture = null;
    root.current?.removeAttribute('data-drag');
    if (g.axis === 'x') go(open ? -width : 0, r.v * 0.5);
  };

  return (
    <div ref={root} className={`row-swipe${className ? ` ${className}` : ''}`}>
      <div ref={back} className="row-swipe-actions" aria-hidden="true" style={{ width, visibility: 'hidden' }}>
        {actions.map(action => (
          <button key={action.id} type="button" tabIndex={-1} className={`row-swipe-action ${action.tone}`} disabled={disabled}
            onClick={() => { change.current(false); action.onAction(); }}>
            {action.icon}<span>{action.label}</span>
          </button>
        ))}
      </div>
      <div ref={front} className="row-swipe-front" onPointerDown={down} onPointerMove={move} onPointerUp={up} onPointerCancel={cancel} onLostPointerCapture={cancel}>
        {children}
      </div>
    </div>
  );
}
