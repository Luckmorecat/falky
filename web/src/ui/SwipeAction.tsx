import { type MouseEvent, type PointerEvent, type ReactNode, useCallback, useEffect, useId, useLayoutEffect, useMemo, useRef, useSyncExternalStore } from 'react';
import { effectsReduced } from '../fx/ticker';
import './SwipeAction.css';

const KNOB = 52;
const PAD = 5;
/** How far the knob has to travel before letting go acts; a quick throw acts sooner. */
const COMMIT_AT = 0.8;
/** A destructive slide has to reach the end: no flick, no shortcut. */
const DANGER_AT = 0.94;
const SLOP = 6;
const VELOCITY_WINDOW = 90; // ms of pointer history behind the release velocity
const PROJECT = 0.18; // s: how far a throw would carry the knob on its own

// ———————————————————————————————————————— physics: pure, tested

export type Spring = { k: number; c: number };
/** Apple-style spring parameters, unit mass: perceived duration in seconds and bounce 0…1. */
export function spring(duration: number, bounce: number): Spring {
  const w = (2 * Math.PI) / duration;
  return { k: w * w, c: (4 * Math.PI * (1 - bounce)) / duration };
}

/** Advances a spring by dt seconds in small fixed steps, so a dropped frame cannot blow it up. */
export function step(x: number, v: number, target: number, s: Spring, dt: number): [number, number] {
  const h = 1 / 480;
  for (let t = 0; t < dt; t += h) {
    const d = Math.min(h, dt - t);
    v += (-s.k * (x - target) - s.c * v) * d;
    x += v * d;
  }
  return [x, v];
}

/** iOS rubber band: past an edge the knob moves less and less, never stopping dead. */
export function rubber(x: number, max: number, dim = KNOB): number {
  const band = (o: number) => (1 - 1 / ((o * 0.55) / dim + 1)) * dim;
  if (x < 0) return -band(-x);
  if (x > max) return max + band(x - max);
  return x;
}

/** Whether letting go at x (px) while moving at v (px/s) acts. */
export function shouldCommit(x: number, v: number, run: number, tone: 'accent' | 'danger'): boolean {
  if (run <= 0) return false;
  const p = x / run;
  if (tone === 'danger') return p >= DANGER_AT;
  if (p >= COMMIT_AT) return true;
  return p >= 0.3 && v > 350 && p + (v * PROJECT) / run >= 1;
}

/** Release velocity over the kept pointer samples, in px/s. */
export function velocity(samples: readonly { t: number; x: number }[]): number {
  if (samples.length < 2) return 0;
  const a = samples[0]!, b = samples[samples.length - 1]!;
  return b.t > a.t ? ((b.x - a.x) / (b.t - a.t)) * 1000 : 0;
}

// ———————————————————————————————————————— the lens

/** A glass bead: pixels are pulled toward the centre, more strongly near the rim. Drawn once, reused by every knob. */
let lensMap: string | null = null;
function lens(): string {
  if (lensMap !== null || typeof document === 'undefined') return lensMap ?? '';
  const c = document.createElement('canvas'); c.width = c.height = KNOB;
  let g: CanvasRenderingContext2D | null = null;
  try { g = c.getContext('2d'); } catch { /* no canvas: a plain glass knob */ }
  if (!g) return (lensMap = '');
  const img = g.createImageData(KNOB, KNOB), r0 = KNOB / 2, scale = 36;
  for (let y = 0; y < KNOB; y++) for (let x = 0; x < KNOB; x++) {
    const dx = x + 0.5 - r0, dy = y + 0.5 - r0, r = Math.hypot(dx, dy) / r0, i = (y * KNOB + x) * 4;
    const k = r < 1 ? 0.18 + 0.55 * r ** 2.2 : 0;
    img.data[i] = 128 + (-dx * k / scale) * 255; img.data[i + 1] = 128 + (-dy * k / scale) * 255; img.data[i + 2] = 128; img.data[i + 3] = 255;
  }
  g.putImageData(img, 0, 0);
  return (lensMap = c.toDataURL());
}

const Arrow = () => <svg viewBox="0 0 24 24" width="22" height="22" fill="none" stroke="currentColor" strokeWidth="2.4" strokeLinecap="round" strokeLinejoin="round"><path d="M5 12h13M13 6l6 6-6 6" /></svg>;
const Check = () => <svg viewBox="0 0 24 24" width="22" height="22" fill="none" stroke="currentColor" strokeWidth="2.6" strokeLinecap="round" strokeLinejoin="round"><path d="M5 12.5l4.5 4.5L19 7.5" /></svg>;

type Props = {
  label: string;
  /** Runs inside the pointer or key event, so browser prompts that need a fresh gesture (passkeys) still open. */
  onAction(): void;
  tone?: 'accent' | 'danger';
  /** A plain tap also acts. Leave off for actions that cannot be undone. */
  tap?: boolean;
  disabled?: boolean;
  icon?: ReactNode;
  className?: string;
};

type Phase = 'idle' | 'drag' | 'commit';
type Engine = {
  run: number; width: number;
  x: number; v: number; target: number; spring: Spring;
  lift: number; liftV: number; liftTo: number;
  phase: Phase; armed: boolean; sawBusy: boolean;
  raf: number; last: number; home: number; lastPointer: number;
  gesture: { id: number; x0: number; y0: number; from: number; moved: boolean; samples: { t: number; x: number }[] } | null;
};

const HOME = spring(0.42, 0.16); // a let-go that did not reach: quick, a touch of bounce
const THROWN = spring(0.36, 0.14); // carried to the end by the finger's own speed
const PRESSED = spring(0.4, 0); // a tap or a key: no force was applied, so no bounce
const NUDGE = spring(0.5, 0.42); // a tap where a slide is needed: a hop that says "slide me"
const LIFT = spring(0.26, 0.3);
const frame = (fn: FrameRequestCallback) => (typeof requestAnimationFrame === 'function' ? requestAnimationFrame(fn) : window.setTimeout(() => fn(performance.now()), 16));
const unframe = (id: number) => (typeof cancelAnimationFrame === 'function' ? cancelAnimationFrame(id) : clearTimeout(id));
const now = (ev: { timeStamp: number }) => ev.timeStamp || performance.now();

/**
 * A pill whose glass knob slides to the end to act. It follows the finger one to one, rubber-bands at both ends
 * and hands off to a spring that keeps the throw's speed. Keyboard and screen-reader activation act at once.
 */
/** Touch screens get the slide; a mouse or trackpad gets a plain button that acts on click. */
const touchQuery = '(pointer: coarse)';
function useTouch(): boolean {
  const list = useMemo(() => (typeof matchMedia === 'function' ? matchMedia(touchQuery) : null), []);
  const subscribe = useCallback((listener: () => void) => {
    list?.addEventListener('change', listener);
    return () => list?.removeEventListener('change', listener);
  }, [list]);
  return useSyncExternalStore(subscribe, () => list?.matches ?? true, () => true);
}

export function SwipeAction(props: Props & { buttonLabel?: string }) {
  const touch = useTouch();
  if (touch) return <SwipeTrack {...props} />;
  const { label, buttonLabel, onAction, tone = 'accent', disabled, className = '' } = props;
  return (
    <button type="button" className={`swipe-button ${tone}${className ? ` ${className}` : ''}`} disabled={disabled} onClick={() => onAction()}>
      <span className="swipe-button-label">{buttonLabel ?? label}</span>
      <span className="swipe-button-go" aria-hidden="true"><Arrow /></span>
    </button>
  );
}

function SwipeTrack({ label, onAction, tone = 'accent', tap = false, disabled, icon, className = '' }: Props) {
  const root = useRef<HTMLButtonElement>(null);
  const parts = useRef<Partial<Record<'knob' | 'bg' | 'spec' | 'trail' | 'label', HTMLElement>>>({});
  const filterId = `swipe-lens-${useId().replace(/[^a-zA-Z0-9-]/g, '')}`;
  const act = useRef(onAction);
  act.current = onAction;
  const toneRef = useRef(tone);
  toneRef.current = tone;
  const e = useRef<Engine>({
    run: 0, width: 0, x: 0, v: 0, target: 0, spring: HOME, lift: 0, liftV: 0, liftTo: 0,
    phase: 'idle', armed: false, sawBusy: false, raf: 0, last: 0, home: 0, lastPointer: -1e9, gesture: null,
  });

  /** Writes one frame straight onto the parts: transforms and opacity only, no React render. */
  const paint = () => {
    const s = e.current, { knob, bg, spec, trail, label: text } = parts.current;
    if (!knob) return;
    const reduced = effectsReduced();
    const x = s.phase === 'drag' ? s.x : rubber(s.x, s.run, 18); // a spring's overshoot is banded too
    const p = s.run ? Math.max(0, Math.min(1, x / s.run)) : 0;
    // Stretch along the motion, squeeze against an edge, swell a little while held.
    const stretch = reduced ? 0 : Math.min(0.11, Math.abs(s.v) / 4200);
    const over = x < 0 ? -x : x > s.run ? x - s.run : 0;
    const squeeze = reduced ? 0 : Math.min(0.14, over / 60);
    const lift = reduced ? 0 : s.lift * 0.07;
    const sx = (1 + stretch - squeeze) * (1 + lift), sy = (1 - stretch * 0.6 + squeeze * 0.6) * (1 + lift);
    // Squeezed, the knob keeps its leading edge on the wall it is pressed against.
    const tx = over ? x + Math.sign(x) * KNOB * squeeze / 2 : x;
    knob.style.transform = `translate3d(${tx.toFixed(2)}px,0,0) scale(${sx.toFixed(4)},${sy.toFixed(4)})`;
    if (bg) bg.style.transform = `translate3d(${(-tx).toFixed(2)}px,0,0)`;
    // The highlight swings round as the knob rolls, and leans back against fast motion.
    if (spec) spec.style.transform = `rotate(${(p * 70 - 35 - Math.max(-14, Math.min(14, s.v / 120))).toFixed(2)}deg)`;
    if (trail) trail.style.transform = `translate3d(${(Math.max(0, tx) + PAD + KNOB - s.width).toFixed(2)}px,0,0)`;
    if (text) { text.style.opacity = Math.max(0, 1 - p * 1.9).toFixed(3); text.style.transform = `translate3d(${(p * 22).toFixed(2)}px,0,0)`; }
    const armed = s.phase === 'commit' || (s.run > 0 && x / s.run >= (toneRef.current === 'danger' ? DANGER_AT : COMMIT_AT));
    if (armed !== s.armed) {
      s.armed = armed;
      root.current?.toggleAttribute('data-armed', armed);
      if (armed && s.phase === 'drag') navigator.vibrate?.(8);
    }
  };

  const setPhase = (phase: Phase) => {
    e.current.phase = phase;
    if (root.current) root.current.dataset.phase = phase;
  };

  const loop = (t: number) => {
    const s = e.current;
    s.raf = 0;
    const dt = Math.min(0.05, s.last ? (t - s.last) / 1000 : 1 / 60);
    s.last = t;
    if (s.phase === 'drag') s.v *= Math.exp(-dt * 10); // the stretch relaxes when the finger rests
    else [s.x, s.v] = step(s.x, s.v, s.target, s.spring, dt);
    [s.lift, s.liftV] = step(s.lift, s.liftV, s.liftTo, LIFT, dt);
    const settled = s.phase !== 'drag' && Math.abs(s.x - s.target) < 0.25 && Math.abs(s.v) < 4 && Math.abs(s.lift - s.liftTo) < 0.002 && Math.abs(s.liftV) < 0.02;
    if (settled) { s.x = s.target; s.v = 0; s.lift = s.liftTo; s.liftV = 0; }
    paint();
    if (!settled) s.raf = frame(loop);
  };
  const kick = () => {
    const s = e.current;
    if (effectsReduced()) { // no springs: arrive at once, still works
      if (s.phase !== 'drag') { s.x = s.target; s.v = 0; }
      s.lift = s.liftTo; s.liftV = 0;
      paint();
      return;
    }
    if (!s.raf) { s.last = 0; s.raf = frame(loop); }
  };

  const goHome = (v: number) => {
    const s = e.current;
    clearTimeout(s.home);
    s.sawBusy = false;
    root.current?.removeAttribute('data-busy');
    setPhase('idle');
    s.target = 0; s.v = v; s.spring = HOME; s.liftTo = 0;
    kick();
  };

  const commit = (v: number, thrown: boolean) => {
    const s = e.current;
    setPhase('commit');
    s.target = s.run; s.v = v; s.spring = thrown ? THROWN : PRESSED; s.liftTo = 0;
    if (thrown) navigator.vibrate?.(12);
    kick();
    // Act now, inside the event: passkey prompts need the gesture that is happening right now.
    act.current();
    // If the screen neither moves on nor gets busy, the knob slides home by itself.
    clearTimeout(s.home);
    s.home = window.setTimeout(() => { if (!e.current.sawBusy && e.current.phase === 'commit') goHome(0); }, 1100);
  };

  useLayoutEffect(() => {
    const el = root.current;
    if (!el) return;
    const q = (sel: string) => el.querySelector<HTMLElement>(sel) ?? undefined;
    parts.current = { knob: q('.swipe-knob'), bg: q('.swipe-lens-bg'), spec: q('.swipe-spec > span'), trail: q('.swipe-trail'), label: q('.swipe-label') };
    el.dataset.phase = e.current.phase;
    const s = e.current;
    const size = () => {
      s.width = el.clientWidth;
      s.run = Math.max(0, el.clientWidth - KNOB - PAD * 2);
      if (parts.current.bg) { parts.current.bg.style.width = `${s.width}px`; parts.current.bg.style.height = `${el.clientHeight}px`; }
      if (s.phase === 'commit') { s.target = s.run; s.x = s.run; }
      paint();
    };
    size();
    const observer = typeof ResizeObserver === 'undefined' ? null : new ResizeObserver(size);
    observer?.observe(el);
    return () => { observer?.disconnect(); unframe(s.raf); s.raf = 0; clearTimeout(s.home); };
  }, []); // eslint-disable-line react-hooks/exhaustive-deps -- paint reads refs only

  // After acting, the owner usually locks the control while it works: show that, and slide home when it unlocks.
  useEffect(() => {
    const s = e.current;
    if (s.phase !== 'commit') return;
    if (disabled) { s.sawBusy = true; root.current?.setAttribute('data-busy', ''); }
    else if (s.sawBusy) goHome(0);
  }, [disabled]); // eslint-disable-line react-hooks/exhaustive-deps

  const trim = (g: NonNullable<Engine['gesture']>, t: number) => {
    while (g.samples.length > 2 && t - g.samples[0]!.t > VELOCITY_WINDOW) g.samples.shift();
  };
  const down = (ev: PointerEvent<HTMLButtonElement>) => {
    const s = e.current;
    if (disabled || s.phase === 'commit' || (ev.pointerType === 'mouse' && ev.button !== 0)) return;
    s.lastPointer = performance.now();
    // Catch the knob wherever it is, even mid-spring: the drag continues from there.
    s.gesture = { id: ev.pointerId, x0: ev.clientX, y0: ev.clientY, from: s.x, moved: false, samples: [{ t: now(ev), x: ev.clientX }] };
    try { ev.currentTarget.setPointerCapture(ev.pointerId); } catch { /* some engines refuse; the gesture still works inside */ }
    s.target = s.x; s.v = 0; // caught: a spring in flight stops under the finger
    s.liftTo = 1;
    kick();
  };
  const move = (ev: PointerEvent<HTMLButtonElement>) => {
    const s = e.current, g = s.gesture;
    if (!g || g.id !== ev.pointerId || !s.run) return;
    const dx = ev.clientX - g.x0, dy = ev.clientY - g.y0;
    if (!g.moved) {
      if (Math.abs(dx) < SLOP || Math.abs(dx) < Math.abs(dy)) return;
      g.moved = true;
      g.x0 += Math.sign(dx) * SLOP; // the knob does not jump by the slop, nor lose a fast first move
      setPhase('drag');
    }
    g.samples.push({ t: now(ev), x: ev.clientX });
    trim(g, now(ev));
    s.x = rubber(g.from + ev.clientX - g.x0, s.run, 22); // the knob stays nearly inside the pill
    s.v = velocity(g.samples);
    paint();
    if (!s.raf && !effectsReduced()) { s.last = 0; s.raf = frame(loop); } // lift and stretch keep relaxing between moves
  };
  const up = (ev: PointerEvent<HTMLButtonElement>) => {
    const s = e.current, g = s.gesture;
    if (!g || g.id !== ev.pointerId) return;
    s.gesture = null;
    s.lastPointer = performance.now();
    if (g.moved) {
      g.samples.push({ t: now(ev), x: ev.clientX });
      trim(g, now(ev));
      const v = velocity(g.samples);
      // Past an edge the knob moves slower than the finger, and so does the spring it hands off to.
      const carry = s.x < 0 || s.x > s.run ? v * 0.3 : v;
      if (shouldCommit(s.x, v, s.run, toneRef.current)) commit(Math.max(0, carry), true);
      else goHome(carry);
    } else if (tap) commit(0, false);
    else { setPhase('idle'); s.liftTo = 0; s.target = 0; s.spring = NUDGE; s.v = 640; kick(); }
  };
  const cancel = (ev: PointerEvent<HTMLButtonElement>) => {
    const s = e.current, g = s.gesture;
    if (!g || g.id !== ev.pointerId) return;
    s.gesture = null;
    goHome(g.moved ? s.v * 0.5 : 0);
  };
  // A click with no pointer behind it is the keyboard or a screen reader: act at once.
  const click = (ev: MouseEvent<HTMLButtonElement>) => {
    const s = e.current;
    if (disabled || s.phase === 'commit') return;
    if (ev.detail > 0 && performance.now() - s.lastPointer < 800) return; // the pointer handlers already decided
    commit(0, false);
  };

  const map = effectsReduced() ? '' : lens();
  return (
    <button ref={root} type="button" className={`swipe ${tone}${className ? ` ${className}` : ''}`}
      aria-label={label} disabled={disabled}
      onPointerDown={down} onPointerMove={move} onPointerUp={up} onPointerCancel={cancel} onLostPointerCapture={cancel}
      onClick={click} onContextMenu={ev => ev.preventDefault()}>
      {map && <svg className="swipe-defs" aria-hidden="true" width="0" height="0">
        <filter id={filterId} x="0" y="0" width={KNOB} height={KNOB} filterUnits="userSpaceOnUse" colorInterpolationFilters="sRGB">
          <feImage href={map} x="0" y="0" width={KNOB} height={KNOB} preserveAspectRatio="none" result="map" />
          <feDisplacementMap in="SourceGraphic" in2="map" scale="36" xChannelSelector="R" yChannelSelector="G" />
        </filter>
      </svg>}
      <span className="swipe-track" aria-hidden="true"><span className="swipe-trail" /></span>
      <span className="swipe-label" aria-hidden="true"><span>{label}</span></span>
      <span className="swipe-knob" aria-hidden="true">
        <span className="swipe-halo" />
        <span className="swipe-lens" style={map ? { filter: `url(#${filterId}) brightness(1.12) saturate(1.3)` } : undefined}><span className="swipe-lens-bg" /></span>
        <span className="swipe-spec"><span /></span>
        <span className="swipe-icon"><span className="swipe-go">{icon ?? <Arrow />}</span><span className="swipe-ok"><Check /></span></span>
        <span className="swipe-ring" />
      </span>
    </button>
  );
}
