import { act, createElement } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { setShareVolume } from '../app/controller';
import { prefs } from '../app/prefs';
import { setLanguage } from '../strings';
import { ShareVolume } from './ShareVolume';

vi.mock('../app/prefs', () => ({ prefs: { shareVolume: vi.fn(() => 1), shareVolumeBeforeMute: vi.fn(() => 1) } }));
vi.mock('../app/controller', () => ({ setShareVolume: vi.fn() }));
vi.mock('../app/interfaceSounds', () => ({ sayTick: vi.fn() }));

let container: HTMLDivElement;
let root: Root;

beforeEach(() => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  setLanguage('en');
  container = document.createElement('div');
  document.body.append(container);
  root = createRoot(container);
});

afterEach(async () => {
  await act(async () => root.unmount());
  container.remove();
  vi.clearAllMocks();
  vi.unstubAllGlobals();
  setLanguage('uk');
});

const mount = () => act(async () => root.render(createElement(ShareVolume, { id: 'sam.connection', name: 'Sam' })));
const slider = () => container.querySelector<HTMLInputElement>('input[type=range]')!;
const button = () => container.querySelector<HTMLButtonElement>('button')!;

async function slide(value: string, by: 'pointerdown' | 'keydown' = 'keydown') {
  const input = slider();
  await act(async () => {
    input.dispatchEvent(new Event(by, { bubbles: true }));
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(input, value);
    input.dispatchEvent(new Event('input', { bubbles: true }));
  });
}

it('starts from the saved share volume and changes only that share', async () => {
  vi.mocked(prefs.shareVolume).mockReturnValue(0.6);
  await mount();
  expect(prefs.shareVolume).toHaveBeenCalledWith('sam.connection');
  expect(slider().getAttribute('aria-label')).toBe("Sam's screen volume");
  expect(slider().getAttribute('aria-valuetext')).toBe('60%');
  await slide('1.4');
  expect(setShareVolume).toHaveBeenLastCalledWith('sam.connection', 1.4);
  expect(slider().getAttribute('aria-valuetext')).toBe('140%');
});

it('holds a drag at 100% but lets the keyboard step past it', async () => {
  vi.mocked(prefs.shareVolume).mockReturnValue(0.6);
  await mount();
  await slide('1.05', 'pointerdown');
  expect(setShareVolume).toHaveBeenLastCalledWith('sam.connection', 1);
  await slide('1.05', 'keydown');
  expect(setShareVolume).toHaveBeenLastCalledWith('sam.connection', 1.05);
});

it('mutes the share and brings back the volume it had', async () => {
  vi.mocked(prefs.shareVolumeBeforeMute).mockReturnValue(1.3);
  await mount();
  expect(button().getAttribute('aria-label')).toBe("Mute Sam's screen");
  await act(async () => button().click());
  expect(setShareVolume).toHaveBeenLastCalledWith('sam.connection', 0);
  expect(button().getAttribute('aria-label')).toBe("Unmute Sam's screen");
  expect(button().getAttribute('aria-pressed')).toBe('true');
  await act(async () => button().click());
  expect(setShareVolume).toHaveBeenLastCalledWith('sam.connection', 1.3);
});

it('offers only the mute where the browser ignores element volume', async () => {
  vi.stubGlobal('navigator', { userAgent: 'Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X)' });
  await mount();
  expect(container.querySelector('input[type=range]')).toBeNull();
  await act(async () => button().click());
  expect(setShareVolume).toHaveBeenLastCalledWith('sam.connection', 0);
});
