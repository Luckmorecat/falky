import { act, createElement, type ReactNode } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import type { AccountSession } from '../api/client';
import { setState } from '../app/store';
import { setLanguage } from '../strings';
import { Settings } from './Settings';

vi.mock('@falky/browser', () => ({
  canChooseSpeaker: false, notificationsAvailable: false, supportedShareCodecs: () => [],
  enumerateDevices: async () => ({ inputs: [], outputs: [], cameras: [] }), watchDevices: () => () => {}, refreshDevices: async () => {},
  startMicTest: vi.fn(), playSound: vi.fn(), startCamera: vi.fn(),
}));
vi.mock('../app/controller', () => ({ enableNotifications: vi.fn(), rename: vi.fn(), setVisitorColour: vi.fn(), updateSettings: vi.fn(), voice: {} }));
vi.mock('./SettingsParts', () => ({
  SettingsGroup: ({ children }: { children: ReactNode }) => createElement('section', {}, children),
  AvatarStage: () => null, CameraPreview: () => null, KeyBinding: () => null, MotionStage: () => null, PlaySample: () => null, ThemePicker: () => null,
}));
vi.mock('./AccountFlow', () => ({ useAccountUI: () => ({ locked: false, entryOpen: false, deviceOpen: false }) }));
vi.mock('./AccountPanel', () => ({ AccountPanel: () => createElement('p', {}, 'account panel') }));
vi.mock('./AdminPanel', () => ({ AdminPanel: ({ active }: { active: boolean }) => createElement('p', {}, active ? 'admin panel active' : 'admin panel') }));

const visitor = { id: 'self', name: 'Alex', nameTaken: false, colour: { visitorId: 'self', palette: 'sky' as const, revision: 1 } };
const session = (kind: 'account' | 'guest', admin: boolean): AccountSession => ({ visitor, kind, expiresAt: '2027-01-01T00:00:00Z', admin });
let host: HTMLDivElement;
let root: Root;
const adminTab = () => host.querySelector<HTMLButtonElement>('#set-tab-admin');

beforeEach(async () => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true); setLanguage('en');
  vi.stubGlobal('matchMedia', (query: string) => ({ matches: false, media: query, addEventListener() {}, removeEventListener() {} }));
  HTMLDialogElement.prototype.showModal = function() { this.open = true; };
  HTMLDialogElement.prototype.close = function() { this.open = false; };
  Element.prototype.scrollIntoView = () => {};
  setState({ visitor, accountSession: session('account', true) });
  host = document.createElement('div'); document.body.append(host); root = createRoot(host);
  await act(async () => root.render(createElement(Settings, { open: true, onClose() {} })));
});
afterEach(async () => { await act(async () => root.unmount()); host.remove(); vi.unstubAllGlobals(); setState({ accountSession: null, visitor: null }); });

it('shows the Admin tab only while the session reports an admin account', async () => {
  expect(adminTab()?.textContent).toBe('Admin');
  await act(async () => adminTab()!.click());
  expect(host.textContent).toContain('admin panel active');
  await act(async () => setState({ accountSession: session('account', false) }));
  expect(adminTab()).toBeNull();
  expect(host.textContent).not.toContain('admin panel');
  expect(host.querySelector('[role="tab"][aria-selected="true"]')?.id).toBe('set-tab-general');
});

it('never shows the Admin tab to a guest', async () => {
  await act(async () => setState({ accountSession: session('guest', true) }));
  expect(adminTab()).toBeNull();
  await act(async () => setState({ accountSession: null }));
  expect(adminTab()).toBeNull();
});
