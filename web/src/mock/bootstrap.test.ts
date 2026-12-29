import { afterEach, expect, it, vi } from 'vitest';
import { prefs } from '../app/prefs';
import { bootstrap } from './bootstrap';

const faultDefaults = { send: 'none', delayMs: 0, liveDisconnected: false, roomFull: null, micDenied: false, shareFailure: false, voiceReconnecting: false };
afterEach(() => { vi.useRealTimers(); vi.unstubAllGlobals(); localStorage.clear(); });

it('scopes prefs before app load and observes a reset independently of revoked or disconnected live state', async () => {
  vi.useFakeTimers();
  let state = { instanceId: 'boot-test', generation: 1, revision: 1, scenario: 'entry', visitor: null, voiceConnections: {}, accessLink: '/#k=mock-access-link', rooms: [], peers: {}, faults: faultDefaults, scenarios: ['entry', 'quiet'] };
  const bodies: unknown[] = [];
  vi.stubGlobal('fetch', async (_url: string, init?: RequestInit) => {
    if (init?.body) bodies.push(JSON.parse(init.body as string));
    return Response.json(state);
  });
  let url = 'http://localhost/?scenario=entry';
  const reload = vi.fn();
  const navigation = { href: () => url, replaceURL: (next: string) => { url = next; }, reload };
  await bootstrap(navigation);
  expect(bodies[0]).toEqual({ scenario: 'entry' });
  expect(new URL(url).hash).toBe('#k=mock-access-link');
  prefs.saveSettings({ ...prefs.settings(), theme: 'light', language: 'en' });
  // Both failure states leave the independent control channel available.
  state = { ...state, generation: 2, revision: 2, scenario: 'quiet', faults: { ...faultDefaults, liveDisconnected: true } };
  await vi.advanceTimersByTimeAsync(300);
  expect(reload).toHaveBeenCalledOnce();
  expect(new URL(url).searchParams.get('scenario')).toBe('quiet');
  expect(new URL(url).hash).toBe('');
  await bootstrap(navigation);
  expect(bodies.at(-1)).toEqual({ scenario: 'quiet' });
  expect(prefs.settings()).toMatchObject({ theme: 'dark', language: 'system' });
});

it('opens the room-link scenario with its room link, and keeps a link the page already has', async () => {
  const state = { instanceId: 'room-test', generation: 1, revision: 1, scenario: 'room-link', visitor: null, voiceConnections: {}, accessLink: '/#k=mock-access-link', rooms: [], peers: {}, faults: faultDefaults, scenarios: ['room-link'],
    privateRooms: [{ roomId: 'book', creatorId: 'sam', secret: 'mock-room-link', link: 'http://localhost/#room=mock-room-link', access: ['sam'] }] };
  vi.stubGlobal('fetch', async () => Response.json(state));
  let url = 'http://localhost/?scenario=room-link';
  const navigation = { href: () => url, replaceURL: (next: string) => { url = next; }, reload: vi.fn() };
  await bootstrap(navigation);
  expect(new URL(url).hash).toBe('#room=mock-room-link');
  dispatchEvent(new Event('pagehide'));
  url = 'http://localhost/?scenario=entry#room=other';
  await bootstrap(navigation);
  expect(new URL(url).hash).toBe('#room=other');
  dispatchEvent(new Event('pagehide'));
});
