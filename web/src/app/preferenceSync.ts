import { api, type Preferences, type PreferenceValues } from '../api/client';
import { preferencePrefix } from '../runtime/preferences';
import type { Settings } from './prefs';
import { applyShortcuts, BINDABLE, shortcuts, subscribeShortcuts, type Bindable } from './shortcuts';

/** Settings that follow an account to every device. Microphone, speakers, camera and screen sharing stay on each device. */
export const PERSON_SETTINGS = ['theme', 'language', 'orbLight', 'liveBackground', 'fewerEffects', 'sounds', 'uiSounds', 'knockAlerts', 'pushToTalk', 'awayMute', 'awayMinutes'] as const satisfies readonly (keyof Settings & keyof PreferenceValues)[];
type PersonSetting = typeof PERSON_SETTINGS[number];

export const isPersonSetting = (key: string): key is PersonSetting => (PERSON_SETTINGS as readonly string[]).includes(key);

/** The synced part of this device's settings, with its moved shortcut keys. */
export function personValues(settings: Settings): PreferenceValues {
  const values = Object.fromEntries(PERSON_SETTINGS.map((key) => [key, settings[key]])) as Pick<PreferenceValues, PersonSetting>;
  const keys = Object.fromEntries(BINDABLE.map((name) => [name, { code: shortcuts[name].code, label: shortcuts[name].label }])) as PreferenceValues['shortcuts'];
  return { ...values, shortcuts: keys };
}

export interface PreferenceHost {
  settings(): Settings;
  /** Applies values another device saved, without saving them back. */
  apply(patch: Partial<Settings>): void;
}

/** Syncing for one signed-in account; replaced whole when the account changes. */
interface Run {
  id: string;
  host: PreferenceHost;
  /** This tab has compared itself with the account's saved values at least once. */
  ready: boolean;
  /**
   * The revision this tab's settings reflect, and whether it has changes not yet
   * saved. Kept per tab: tabs share storage but not settings, so another tab
   * having applied a revision does not mean this one has.
   */
  revision: number | null;
  dirty: boolean;
  syncing: boolean;
  /** Another sync was asked for while one was running. */
  again: boolean;
  timer: ReturnType<typeof setTimeout> | null;
  inFlight: number;
  /** The newest save that arrived while this tab was busy saving or syncing. */
  missed: Preferences | null;
  unsubscribe(): void;
}

const UPLOAD_DELAY = 400;
let run: Run | null = null;
let applying = false;

const key = (name: string, id: string) => `${preferencePrefix}${name}.${id}`;
function read(name: string, id: string): string | null {
  try { return localStorage.getItem(key(name, id)); } catch { return null; }
}
function write(name: string, id: string, value: string | null): void {
  try {
    if (value === null) localStorage.removeItem(key(name, id));
    else localStorage.setItem(key(name, id), value);
  } catch { /* Forgotten on reload: the next sync starts over by the first-sync rule. */ }
}
/** The highest revision any tab on this device has applied or saved, or null before its first sync. */
function storedRevision(id: string): number | null {
  const stored = read('prefsRevision', id);
  const value = Number(stored);
  return stored === null || !Number.isFinite(value) ? null : value;
}
function remember(r: Run, revision: number): void {
  if (revision <= (r.revision ?? -1)) return;
  r.revision = revision;
  if (revision > (storedRevision(r.id) ?? -1)) write('prefsRevision', r.id, String(revision));
}
function setDirty(r: Run, dirty: boolean): void {
  r.dirty = dirty;
  write('prefsDirty', r.id, dirty ? '1' : null);
}

function apply(r: Run, remote: Preferences): void {
  if (!remote.preferences) return;
  const { shortcuts: keys, ...values } = remote.preferences;
  setDirty(r, false);
  applying = true;
  try {
    r.host.apply(values);
    applyShortcuts(keys as Record<Bindable, { code: string; label: string }>);
  } finally { applying = false; }
  remember(r, remote.revision);
}

function stash(r: Run, remote: Preferences): void {
  if (!r.missed || remote.revision > r.missed.revision) r.missed = remote;
}

/** Applies a save that arrived while this tab was busy, once nothing of its own is pending, if it is still the newest. */
function settle(r: Run): void {
  if (run !== r || r.timer || r.inFlight || r.syncing || !r.missed) return;
  const missed = r.missed;
  r.missed = null;
  if (missed.revision > (r.revision ?? 0)) apply(r, missed);
}

async function upload(r: Run): Promise<void> {
  r.inFlight++;
  try {
    const saved = await api.setPreferences(personValues(r.host.settings()));
    if (run !== r) return;
    remember(r, saved.revision);
    if (r.inFlight === 1 && !r.timer) setDirty(r, false);
  } catch {
    // Kept dirty: the next sync uploads it unless another device saved first.
  } finally {
    r.inFlight--;
    settle(r);
  }
}

/**
 * Compares this device with the account's saved values. The first-sync rule:
 * when the account has saved nothing yet, this device's values become the
 * account's; otherwise the account's values replace this device's on its first
 * sync. Afterwards a newer revision from another device wins, and changes made
 * here while this device could not sync are uploaded only when no other device
 * saved in the meantime.
 */
async function sync(r: Run): Promise<void> {
  if (r.syncing) { r.again = true; return; }
  if (r.timer) clearTimeout(r.timer);
  r.timer = null;
  r.syncing = true;
  let remote: Preferences | null = null;
  try { remote = await api.preferences(); } catch { /* Tried again on the next reconnect or change here. */ }
  r.syncing = false;
  if (run !== r) return;
  if (remote) {
    r.ready = true;
    // A save still in flight carries this tab's changes; whichever revision is newer wins once it lands.
    if (r.inFlight) stash(r, remote);
    else if (remote.revision === 0 || !remote.preferences) await upload(r);
    else if (r.revision === null || remote.revision > r.revision) apply(r, remote);
    else if (r.dirty) await upload(r);
  }
  if (run !== r) return;
  if (r.again) {
    r.again = false;
    return sync(r);
  }
  settle(r);
}

/** A person-level setting changed here: save it for the account's other devices. */
export function preferencesChanged(): void {
  const r = run;
  if (!r || applying) return;
  setDirty(r, true);
  // A running sync reads the dirty mark when the account's values arrive.
  if (r.syncing) return;
  if (r.timer) clearTimeout(r.timer);
  r.timer = setTimeout(() => {
    r.timer = null;
    // Saving before this tab has caught up could overwrite newer values from another device.
    void (r.ready ? upload(r) : sync(r));
  }, UPLOAD_DELAY);
}

/** Starts syncing for an account by the first-sync rule. */
export async function startPreferenceSync(id: string, host: PreferenceHost): Promise<void> {
  stopPreferenceSync();
  const r: Run = { id, host, ready: false, revision: storedRevision(id), dirty: read('prefsDirty', id) !== null, syncing: false, again: false, timer: null, inFlight: 0, missed: null, unsubscribe: () => {} };
  run = r;
  r.unsubscribe = subscribeShortcuts(() => { if (!applying) preferencesChanged(); });
  await sync(r);
}

/** The live connection opened: catch up on saves made while this tab was not listening. */
export async function resyncPreferences(): Promise<void> {
  if (run) await sync(run);
}

/** Another device or tab saved: apply it unless this tab is about to save over it. */
export function receivePreferences(remote: Preferences): void {
  const r = run;
  if (!r) return;
  if (r.timer || r.inFlight || r.syncing) stash(r, remote);
  else if (remote.revision > (r.revision ?? 0)) apply(r, remote);
}

export function stopPreferenceSync(): void {
  const r = run;
  run = null;
  if (!r) return;
  if (r.timer) clearTimeout(r.timer);
  r.timer = null;
  r.unsubscribe();
}
