import { act, createElement } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { actionsWidth, decideAxis, rowOffset, settleOpen, SwipeRow, type RowAction } from './SwipeRow';

describe('row swipe gesture', () => {
  it('waits for a few pixels, then picks an axis; vertical wins a near tie', () => {
    expect(decideAxis(4, 3)).toBeNull();
    expect(decideAxis(-12, 2)).toBe('x');
    expect(decideAxis(2, 14)).toBe('y');
    expect(decideAxis(10, 9)).toBe('y');
  });

  it('follows the finger between closed and open and bands past both ends', () => {
    const w = actionsWidth(2);
    expect(w).toBe(2 * 108 + 6 + 12);
    expect(rowOffset(-80, w)).toBeCloseTo(-80);
    expect(rowOffset(40, w)).toBeGreaterThan(0);
    expect(rowOffset(40, w)).toBeLessThan(40);
    expect(rowOffset(-w - 100, w)).toBeLessThan(-w);
    expect(rowOffset(-w - 100, w)).toBeGreaterThan(-w - 100);
  });

  it('settles open past about half, or on a throw either way', () => {
    const w = 234;
    expect(settleOpen(-120, 0, w)).toBe(true);
    expect(settleOpen(-60, 0, w)).toBe(false);
    expect(settleOpen(-30, -900, w)).toBe(true);
    expect(settleOpen(-200, 900, w)).toBe(false);
    expect(settleOpen(-100, 0, 0)).toBe(false);
  });
});

describe('SwipeRow', () => {
  let container: HTMLDivElement;
  let root: Root;
  beforeEach(() => {
    vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
    vi.stubGlobal('requestAnimationFrame', () => 0);
    vi.stubGlobal('cancelAnimationFrame', () => undefined);
    container = document.createElement('div');
    document.body.append(container);
    root = createRoot(container);
  });
  afterEach(async () => {
    await act(async () => root.unmount());
    container.remove();
    vi.unstubAllGlobals();
  });

  async function render(open = false, actions?: RowAction[]) {
    const onOpenChange = vi.fn();
    const onRename = vi.fn(), onRemove = vi.fn();
    const list: RowAction[] = actions ?? [
      { id: 'rename', label: 'Rename', tone: 'neutral', onAction: onRename },
      { id: 'remove', label: 'Remove', tone: 'danger', onAction: onRemove },
    ];
    await act(async () => root.unmount());
    root = createRoot(container);
    await act(async () => root.render(createElement(SwipeRow, { open, onOpenChange, actions: list, children: createElement('div', { className: 'content' }, 'Laptop') })));
    return { onOpenChange, onRename, onRemove, front: container.querySelector('.row-swipe-front')!, back: container.querySelector<HTMLElement>('.row-swipe-actions') };
  }
  function pointer(el: Element, type: string, clientX: number, clientY: number, timeStamp: number) {
    const ev = new MouseEvent(type, { bubbles: true, cancelable: true, clientX, clientY, button: 0 });
    Object.assign(ev, { pointerId: 1, pointerType: 'touch' });
    Object.defineProperty(ev, 'timeStamp', { value: timeStamp });
    el.dispatchEvent(ev);
  }
  function drag(el: Element, dx: number, dy: number, ms: number) {
    pointer(el, 'pointerdown', 300, 100, 1000);
    for (let i = 1; i <= 10; i++) pointer(el, 'pointermove', 300 + (dx * i) / 10, 100 + (dy * i) / 10, 1000 + (ms * i) / 10);
    pointer(el, 'pointerup', 300 + dx, 100 + dy, 1000 + ms + 1);
  }

  it('opens on a slow drag past half and stays shut on a short one', async () => {
    const a = await render();
    drag(a.front, -130, 4, 500);
    expect(a.onOpenChange).toHaveBeenLastCalledWith(true);
    const b = await render();
    drag(b.front, -40, 0, 500);
    expect(b.onOpenChange).not.toHaveBeenCalled();
  });

  it('opens on a quick flick and closes on a flick back', async () => {
    const a = await render();
    drag(a.front, -50, 0, 60);
    expect(a.onOpenChange).toHaveBeenLastCalledWith(true);
    const b = await render(true);
    drag(b.front, 50, 0, 60);
    expect(b.onOpenChange).toHaveBeenLastCalledWith(false);
  });

  it('leaves a vertical drag to the page', async () => {
    const { front, onOpenChange } = await render();
    drag(front, -10, 60, 300);
    expect(onOpenChange).not.toHaveBeenCalled();
  });

  it('shows its buttons on a tap, and a button closes the row and acts', async () => {
    const closed = await render();
    pointer(closed.front, 'pointerdown', 300, 100, 1000); pointer(closed.front, 'pointerup', 301, 100, 1080);
    expect(closed.onOpenChange).toHaveBeenLastCalledWith(true);
    const { back, onOpenChange, onRemove } = await render(true);
    expect(back?.getAttribute('aria-hidden')).toBe('true');
    const remove = [...container.querySelectorAll<HTMLButtonElement>('.row-swipe-action')].find(b => b.textContent === 'Remove')!;
    expect(remove.tabIndex).toBe(-1);
    remove.click();
    expect(onRemove).toHaveBeenCalledTimes(1);
    expect(onOpenChange).toHaveBeenLastCalledWith(false);
  });

  it('closes when the page is touched elsewhere', async () => {
    const { onOpenChange } = await render(true);
    pointer(document.body, 'pointerdown', 10, 10, 2000);
    expect(onOpenChange).toHaveBeenLastCalledWith(false);
  });

  it('is only the content for a mouse or trackpad', async () => {
    vi.stubGlobal('matchMedia', (q: string) => ({ matches: false, media: q, addEventListener() {}, removeEventListener() {} }));
    await render();
    expect(container.querySelector('.row-swipe')).toBeNull();
    expect(container.querySelector('.content')?.textContent).toBe('Laptop');
  });
});
