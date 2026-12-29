import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { Preferences, PreferenceValues } from '../api/client';
import { preferencePrefix } from '../runtime/preferences';
import { prefs, type Settings } from './prefs';
import { loadShortcuts, rebind, shortcuts } from './shortcuts';

const api = vi.hoisted(() => ({ preferences: vi.fn(), setPreferences: vi.fn() }));
vi.mock('../api/client', async (original) => ({ ...await original<typeof import('../api/client')>(), api }));

const { personValues, preferencesChanged, receivePreferences, resyncPreferences, startPreferenceSync, stopPreferenceSync } = await import('./preferenceSync');

let settings: Settings;
const applied: Partial<Settings>[] = [];
const host = {
  settings: () => settings,
  apply: (patch: Partial<Settings>) => { applied.push(patch); settings = { ...settings, ...patch }; },
};

/** The highest revision the account has reached in a test; each save takes the next one. */
let serverRevision = 0;
function remote(revision: number, values: Partial<PreferenceValues> = {}): Preferences {
  serverRevision = Math.max(serverRevision, revision);
  return { revision, preferences: { ...personValues(prefs.settings()), theme: 'light', language: 'en', ...values } };
}

function deferred<T>(): { promise: Promise<T>; resolve(value: T): void } {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((done) => { resolve = done; });
  return { promise, resolve };
}

/** Changes the theme here and lets the debounced save start, holding its answer. */
async function saveInFlight(): Promise<(revision: number) => void> {
  const save = deferred<Preferences>();
  api.setPreferences.mockReturnValueOnce(save.promise);
  vi.useFakeTimers();
  settings = { ...settings, theme: 'dark' };
  preferencesChanged();
  await vi.advanceTimersByTimeAsync(400);
  expect(api.setPreferences).toHaveBeenCalledTimes(1);
  return (revision) => save.resolve({ revision, preferences: personValues(settings) });
}

beforeEach(() => {
  localStorage.clear();
  loadShortcuts();
  settings = prefs.settings();
  applied.length = 0;
  serverRevision = 0;
  api.preferences.mockReset();
  api.setPreferences.mockReset();
  api.setPreferences.mockImplementation(async (values: PreferenceValues) => ({ revision: ++serverRevision, preferences: values }));
});
afterEach(() => {
  stopPreferenceSync();
  vi.useRealTimers();
});

describe('first sync', () => {
  it('makes this device the source when the account has saved nothing', async () => {
    api.preferences.mockResolvedValue({ revision: 0 });
    settings = { ...settings, theme: 'system', sounds: false };
    await startPreferenceSync('alice', host);
    expect(api.setPreferences).toHaveBeenCalledTimes(1);
    expect(api.setPreferences.mock.calls[0]![0]).toMatchObject({ theme: 'system', sounds: false });
    expect(applied).toEqual([]);
  });

  it('replaces this device’s values with the account’s on a device that never synced', async () => {
    api.preferences.mockResolvedValue(remote(4, { shortcuts: { ...personValues(settings).shortcuts, mute: { code: 'KeyQ', label: 'Q' } } }));
    await startPreferenceSync('alice', host);
    expect(api.setPreferences).not.toHaveBeenCalled();
    expect(settings.theme).toBe('light');
    expect(settings.language).toBe('en');
    expect(shortcuts.mute).toEqual({ code: 'KeyQ', label: 'Q' });
    expect(applied[0]).not.toHaveProperty('micId');
  });

  it('never saves before this device has caught up with the account', async () => {
    api.preferences.mockRejectedValueOnce(new Error('offline'));
    await startPreferenceSync('alice', host);
    vi.useFakeTimers();
    settings = { ...settings, theme: 'dark' };
    preferencesChanged();
    api.preferences.mockResolvedValue(remote(3));
    await vi.runAllTimersAsync();
    expect(api.setPreferences).not.toHaveBeenCalled();
    expect(settings.theme).toBe('light');
  });
});

describe('later syncs', () => {
  it('uploads offline changes when no other device saved since', async () => {
    api.preferences.mockResolvedValue(remote(1));
    await startPreferenceSync('alice', host);
    api.setPreferences.mockRejectedValueOnce(new Error('offline'));
    vi.useFakeTimers();
    settings = { ...settings, theme: 'dark' };
    preferencesChanged();
    await vi.runAllTimersAsync();
    vi.useRealTimers();
    api.setPreferences.mockClear();
    api.preferences.mockResolvedValue(remote(1));
    await startPreferenceSync('alice', host);
    expect(api.setPreferences).toHaveBeenCalledTimes(1);
    expect(api.setPreferences.mock.calls[0]![0]).toMatchObject({ theme: 'dark' });
  });

  it('lets a newer save from another device win over offline changes', async () => {
    api.preferences.mockResolvedValue(remote(1));
    await startPreferenceSync('alice', host);
    api.setPreferences.mockRejectedValueOnce(new Error('offline'));
    vi.useFakeTimers();
    settings = { ...settings, theme: 'dark' };
    preferencesChanged();
    await vi.runAllTimersAsync();
    vi.useRealTimers();
    api.setPreferences.mockClear();
    api.preferences.mockResolvedValue(remote(2, { theme: 'system' }));
    await startPreferenceSync('alice', host);
    expect(api.setPreferences).not.toHaveBeenCalled();
    expect(settings.theme).toBe('system');
  });

  it('saves a change made after a failed sync once the account turns out unchanged', async () => {
    api.preferences.mockResolvedValue(remote(1));
    await startPreferenceSync('alice', host);
    stopPreferenceSync();
    api.preferences.mockRejectedValueOnce(new Error('offline'));
    await startPreferenceSync('alice', host);
    vi.useFakeTimers();
    settings = { ...settings, theme: 'dark' };
    preferencesChanged();
    await vi.runAllTimersAsync();
    expect(api.preferences).toHaveBeenCalledTimes(3);
    expect(api.setPreferences).toHaveBeenCalledTimes(1);
    expect(api.setPreferences.mock.calls[0]![0]).toMatchObject({ theme: 'dark' });
  });

  it('catches up on a save it missed while the live connection was down', async () => {
    api.preferences.mockResolvedValue(remote(1));
    await startPreferenceSync('alice', host);
    api.preferences.mockResolvedValue(remote(2, { theme: 'system' }));
    await resyncPreferences();
    expect(settings.theme).toBe('system');
    expect(api.setPreferences).not.toHaveBeenCalled();
  });

  it('saves several quick changes once', async () => {
    api.preferences.mockResolvedValue(remote(1));
    await startPreferenceSync('alice', host);
    vi.useFakeTimers();
    preferencesChanged();
    preferencesChanged();
    rebind('deafen', { code: 'KeyZ', key: 'z' });
    await vi.runAllTimersAsync();
    expect(api.setPreferences).toHaveBeenCalledTimes(1);
    expect(api.setPreferences.mock.calls[0]![0].shortcuts.deafen).toEqual({ code: 'KeyZ', label: 'Z' });
  });
});

describe('live changes', () => {
  it('applies only revisions newer than this device has, and never saves them back', async () => {
    api.preferences.mockResolvedValue(remote(3));
    await startPreferenceSync('alice', host);
    applied.length = 0;
    receivePreferences(remote(2, { theme: 'system' }));
    expect(applied).toEqual([]);
    vi.useFakeTimers();
    receivePreferences(remote(5, { theme: 'system', fewerEffects: true }));
    await vi.runAllTimersAsync();
    expect(settings.theme).toBe('system');
    expect(settings.fewerEffects).toBe(true);
    expect(api.setPreferences).not.toHaveBeenCalled();
  });

  it('keeps a local change that is about to be saved', async () => {
    api.preferences.mockResolvedValue(remote(1));
    await startPreferenceSync('alice', host);
    applied.length = 0;
    vi.useFakeTimers();
    preferencesChanged();
    receivePreferences(remote(2, { theme: 'system' }));
    expect(applied).toEqual([]);
    await vi.runAllTimersAsync();
    expect(api.setPreferences).toHaveBeenCalledTimes(1);
  });

  it.each([
    { landedLast: 'the other device’s save', other: 3, own: 2, theme: 'system' },
    { landedLast: 'this device’s save', other: 2, own: 3, theme: 'dark' },
  ])('keeps the values of $landedLast when both saved at once', async ({ other, own, theme }) => {
    api.preferences.mockResolvedValue(remote(1));
    await startPreferenceSync('alice', host);
    const land = await saveInFlight();
    receivePreferences(remote(other, { theme: 'system' }));
    expect(settings.theme).toBe('dark');
    land(own);
    await vi.runAllTimersAsync();
    expect(settings.theme).toBe(theme);
  });

  it('does not mistake values fetched while its own save is in flight for newer ones', async () => {
    api.preferences.mockResolvedValue(remote(1));
    await startPreferenceSync('alice', host);
    const land = await saveInFlight();
    api.preferences.mockResolvedValue(remote(2, { theme: 'system' }));
    await resyncPreferences();
    expect(settings.theme).toBe('dark');
    land(3);
    await vi.runAllTimersAsync();
    expect(settings.theme).toBe('dark');
    expect(api.setPreferences).toHaveBeenCalledTimes(1);
  });

  it('applies a save even after another tab of this browser recorded it', async () => {
    api.preferences.mockResolvedValue(remote(1));
    await startPreferenceSync('alice', host);
    localStorage.setItem(`${preferencePrefix}prefsRevision.alice`, '2');
    receivePreferences(remote(2, { theme: 'system' }));
    expect(settings.theme).toBe('system');
  });

  it('leaves another tab’s unsaved change for that tab to save', async () => {
    api.preferences.mockResolvedValue(remote(1));
    await startPreferenceSync('alice', host);
    localStorage.setItem(`${preferencePrefix}prefsDirty.alice`, '1');
    await resyncPreferences();
    expect(api.setPreferences).not.toHaveBeenCalled();
  });

  it('stops listening when the account signs out', async () => {
    api.preferences.mockResolvedValue(remote(1));
    await startPreferenceSync('alice', host);
    applied.length = 0;
    stopPreferenceSync();
    receivePreferences(remote(9, { theme: 'system' }));
    preferencesChanged();
    expect(applied).toEqual([]);
    expect(api.setPreferences).not.toHaveBeenCalled();
  });
});
