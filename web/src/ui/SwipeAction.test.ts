import { act, createElement } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { SwipeAction, rubber, shouldCommit, spring, step, velocity } from './SwipeAction';

describe('swipe physics', () => {
  it('rubber-bands past both ends and leaves the middle alone', () => {
    expect(rubber(120, 300)).toBe(120);
    expect(rubber(400, 300)).toBeGreaterThan(300);
    expect(rubber(400, 300)).toBeLessThan(300 + 52);
    expect(rubber(-100, 300)).toBeLessThan(0);
    expect(rubber(-100, 300)).toBeGreaterThan(-52);
    expect(rubber(-200, 300)).toBeLessThan(rubber(-100, 300));
  });

  it('settles a spring on its target and carries the starting speed', () => {
    let [x, v] = [0, 0];
    for (let i = 0; i < 120; i++) [x, v] = step(x, v, 300, spring(0.4, 0), 1 / 60);
    expect(x).toBeCloseTo(300, 0);
    const [thrown] = step(0, 2000, 0, spring(0.42, 0.16), 0.05);
    expect(thrown).toBeGreaterThan(40);
    const [x2] = step(300, 0, 300, spring(0.4, 0.2), 0.5);
    expect(x2).toBe(300);
  });

  it('acts on distance, or on a throw that would carry to the end', () => {
    expect(shouldCommit(250, 0, 300, 'accent')).toBe(true);
    expect(shouldCommit(150, 0, 300, 'accent')).toBe(false);
    expect(shouldCommit(150, 1200, 300, 'accent')).toBe(true);
    expect(shouldCommit(40, 3000, 300, 'accent')).toBe(false);
    expect(shouldCommit(150, -1200, 300, 'accent')).toBe(false);
  });

  it('needs a full slide to remove', () => {
    expect(shouldCommit(250, 3000, 300, 'danger')).toBe(false);
    expect(shouldCommit(290, 0, 300, 'danger')).toBe(true);
  });

  it('measures release velocity in px per second', () => {
    expect(velocity([{ t: 0, x: 0 }, { t: 50, x: 50 }])).toBe(1000);
    expect(velocity([{ t: 0, x: 0 }])).toBe(0);
  });
});

describe('SwipeAction', () => {
  let container: HTMLDivElement;
  let root: Root;

  beforeEach(() => {
    vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
    vi.stubGlobal('requestAnimationFrame', () => 0);
    vi.stubGlobal('cancelAnimationFrame', () => undefined);
    vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue(null);
    Object.defineProperty(HTMLElement.prototype, 'clientWidth', { configurable: true, get() { return (this as HTMLElement).classList.contains('swipe') ? 362 : 0; } });
    container = document.createElement('div');
    document.body.append(container);
    root = createRoot(container);
  });
  afterEach(async () => {
    await act(async () => root.unmount());
    container.remove();
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
    delete (HTMLElement.prototype as { clientWidth?: number }).clientWidth;
  });

  async function render(props: Partial<Parameters<typeof SwipeAction>[0]> = {}) {
    const onAction = vi.fn();
    await act(async () => root.render(createElement(SwipeAction, { label: 'Sign in', onAction, ...props })));
    return { onAction, button: container.querySelector('button')! };
  }
  // jsdom has no PointerEvent; React reads these fields off any event with the right type.
  function pointer(el: Element, type: string, clientX: number, timeStamp: number, clientY = 0) {
    const ev = new MouseEvent(type, { bubbles: true, cancelable: true, clientX, clientY, button: 0 });
    Object.assign(ev, { pointerId: 1, pointerType: 'touch' });
    Object.defineProperty(ev, 'timeStamp', { value: timeStamp });
    el.dispatchEvent(ev);
  }
  function slide(el: Element, to: number, ms: number) {
    pointer(el, 'pointerdown', 30, 1000);
    const steps = 10;
    for (let i = 1; i <= steps; i++) pointer(el, 'pointermove', 30 + (to * i) / steps, 1000 + (ms * i) / steps);
    pointer(el, 'pointerup', 30 + to, 1000 + ms + 1);
  }

  it('is a labelled button that keyboard and screen readers activate at once', async () => {
    const { onAction, button } = await render({ tone: 'danger' });
    expect(button.getAttribute('aria-label')).toBe('Sign in');
    button.click(); // detail 0: no pointer behind it
    expect(onAction).toHaveBeenCalledTimes(1);
    expect(button.dataset.phase).toBe('commit');
  });

  it('acts inside pointerup when slid to the end', async () => {
    const { onAction, button } = await render();
    slide(button, 330, 400);
    expect(onAction).toHaveBeenCalledTimes(1);
  });

  it('springs home without acting when let go early', async () => {
    const { onAction, button } = await render();
    slide(button, 90, 600);
    expect(onAction).not.toHaveBeenCalled();
    expect(button.dataset.phase).toBe('idle');
  });

  it('acts on a quick throw, except when removing', async () => {
    const accent = await render();
    slide(accent.button, 160, 90);
    expect(accent.onAction).toHaveBeenCalledTimes(1);
    const danger = await render({ tone: 'danger' });
    slide(danger.button, 160, 90);
    expect(danger.onAction).not.toHaveBeenCalled();
  });

  it('acts on a tap only when allowed', async () => {
    const locked = await render();
    pointer(locked.button, 'pointerdown', 30, 1000); pointer(locked.button, 'pointerup', 31, 1080);
    locked.button.dispatchEvent(new MouseEvent('click', { bubbles: true, detail: 1 }));
    expect(locked.onAction).not.toHaveBeenCalled();
    const open = await render({ tap: true });
    pointer(open.button, 'pointerdown', 30, 1000); pointer(open.button, 'pointerup', 31, 1080);
    open.button.dispatchEvent(new MouseEvent('click', { bubbles: true, detail: 1 }));
    expect(open.onAction).toHaveBeenCalledTimes(1);
  });

  it('leaves a vertical drag to the page', async () => {
    const { onAction, button } = await render();
    pointer(button, 'pointerdown', 30, 1000, 0);
    pointer(button, 'pointermove', 36, 1020, 40);
    expect(button.dataset.phase).toBe('idle');
    pointer(button, 'pointerup', 36, 1040, 80);
    expect(onAction).not.toHaveBeenCalled();
  });

  it('shows it is busy while the owner works, then slides home', async () => {
    const { onAction, button } = await render({ tap: true });
    button.click();
    expect(onAction).toHaveBeenCalled();
    await act(async () => root.render(createElement(SwipeAction, { label: 'Sign in', onAction, tap: true, disabled: true })));
    expect(button.hasAttribute('data-busy')).toBe(true);
    await act(async () => root.render(createElement(SwipeAction, { label: 'Sign in', onAction, tap: true, disabled: false })));
    expect(button.hasAttribute('data-busy')).toBe(false);
    expect(button.dataset.phase).toBe('idle');
  });
});
