import { beforeEach, expect, it, vi } from 'vitest';
import { ApiError } from '../api/client';

const seam = vi.hoisted(() => ({ admin: true, api: {
  accountSession: vi.fn(), logout: vi.fn(), me: vi.fn(), rooms: vi.fn(), messages: vi.fn(), colours: vi.fn(),
  adminAccessLink: vi.fn(), adminInvitations: vi.fn(), adminAccounts: vi.fn(), adminRemovedRooms: vi.fn(), overseerPrivateRooms: vi.fn(), overseerRemovedPrivateRooms: vi.fn(), adminSetPrivateRooms: vi.fn(),
} }));
vi.mock('../api/client', async (original) => ({ ...await original<typeof import('../api/client')>(), api: seam.api }));
vi.mock('../api/live', () => ({ LiveConnection: class { start() {} stop() {} } }));
vi.mock('@falky/voice', async () => {
  const { idleVoice } = await import('../voice/types');
  return { VoiceSession: class {
    constructor(private options: { onChange(snapshot: unknown): void }) {}
    end() { this.options.onChange(idleVoice); }
  } };
});
vi.mock('@falky/browser', () => ({}));
vi.mock('./appearance', () => ({ applyAppearance() {} }));

const me = { id: 'self', name: 'Alex', nameTaken: false, colour: { visitorId: 'self', palette: 'sky', revision: 1 } };
const session = () => ({ visitor: me, kind: 'account', expiresAt: '2027-01-01T00:00:00Z', admin: seam.admin });

beforeEach(() => {
  vi.resetModules(); vi.clearAllMocks(); localStorage.clear(); seam.admin = true;
  seam.api.accountSession.mockImplementation(async () => session());
  seam.api.me.mockResolvedValue(me); seam.api.rooms.mockResolvedValue([]); seam.api.messages.mockResolvedValue([]); seam.api.colours.mockResolvedValue([]);
});

async function booted() {
  const app = await import('./controller'); const store = await import('./store'); const admin = await import('./admin');
  await app.boot();
  return { app, store, admin };
}

it('takes the admin grant from each session fetch, so a withdrawn grant removes the tab', async () => {
  const { app, store, admin } = await booted();
  expect(admin.isAdmin(store.getState())).toBe(true);
  seam.admin = false;
  await app.refreshMe();
  expect(admin.isAdmin(store.getState())).toBe(false);
  expect(store.getState().phase).toBe('ready');
  seam.admin = true;
  window.dispatchEvent(new Event('focus'));
  await vi.waitFor(() => expect(admin.isAdmin(store.getState())).toBe(true));
});

it('never treats a guest as an admin', async () => {
  const { admin } = await booted();
  expect(admin.isAdmin({ accountSession: { ...session(), kind: 'guest', admin: true } as never })).toBe(false);
  expect(admin.isAdmin({ accountSession: null })).toBe(false);
});

it('tells an overseer from an admin, and never treats a guest or a missing field as an overseer', async () => {
  const { admin } = await booted();
  const overseer = { ...session(), admin: true, overseer: true } as never;
  expect(admin.isOverseer({ accountSession: overseer })).toBe(true);
  expect(admin.isAdmin({ accountSession: overseer })).toBe(true);
  expect(admin.isOverseer({ accountSession: session() as never })).toBe(false);
  expect(admin.isOverseer({ accountSession: { ...session(), kind: 'guest', admin: true, overseer: true } as never })).toBe(false);
  expect(admin.isOverseer({ accountSession: null })).toBe(false);
});

it('re-reads the session when a request finds the grant gone, and ends access on 401', async () => {
  const { store, admin } = await booted();
  seam.admin = false;
  await expect(admin.adminRequest(() => Promise.reject(new ApiError(403, 'admin_required', 'no')))).rejects.toMatchObject({ code: 'admin_required' });
  await vi.waitFor(() => expect(admin.isAdmin(store.getState())).toBe(false));
  await expect(admin.adminRequest(() => Promise.reject(new ApiError(401, 'visitor_required', 'gone')))).rejects.toMatchObject({ status: 401 });
  expect(store.getState().phase).toBe('revoked');
});

it('passes a proof refusal through untouched for the tab to ask for verification', async () => {
  const { store, admin } = await booted();
  const refusal = new ApiError(403, 'recent_proof_required', 'verify');
  await expect(admin.adminRequest(() => Promise.reject(refusal))).rejects.toBe(refusal);
  expect(admin.proofRequired(refusal)).toBe(true);
  expect(admin.isAdmin(store.getState())).toBe(true);
  expect(seam.api.accountSession).toHaveBeenCalledTimes(1);
});

it('drops a result that arrives after the session changed', async () => {
  const { app, admin } = await booted();
  let finish!: (value: string) => void;
  const pending = admin.adminRequest(() => new Promise<string>((resolve) => { finish = resolve; }));
  app.beginSessionChange();
  finish('late');
  await expect(pending).rejects.toMatchObject({ code: 'stale' });
});

it('loads only ordinary rooms with the admin lists', async () => {
  const { admin } = await booted();
  seam.api.rooms.mockResolvedValue([{ id: 'a', name: 'Lounge', occupancy: [] }, { id: 'p', name: 'Mine', occupancy: [], private: true }]);
  seam.api.adminAccessLink.mockResolvedValue('https://falky.test/#k=secret');
  seam.api.adminInvitations.mockResolvedValue([]); seam.api.adminAccounts.mockResolvedValue([]);
  const removed = { restoreDays: 7, rooms: [{ id: 'old', name: 'Old', removedAt: '2026-12-10T00:00:00Z', wipesAt: '2026-12-17T00:00:00Z' }] };
  seam.api.adminRemovedRooms.mockResolvedValue(removed);
  expect(await admin.loadAdmin()).toEqual({ link: 'https://falky.test/#k=secret', invitations: [], accounts: [], rooms: [{ id: 'a', name: 'Lounge', occupancy: [] }], removed });
  expect(seam.api.overseerPrivateRooms).not.toHaveBeenCalled();
});

it('loads every private room and the removed ones only for an overseer', async () => {
  const { admin } = await booted();
  seam.api.adminAccessLink.mockResolvedValue('https://falky.test/#k=secret');
  seam.api.adminInvitations.mockResolvedValue([]); seam.api.adminAccounts.mockResolvedValue([]);
  seam.api.adminRemovedRooms.mockResolvedValue({ restoreDays: 7, rooms: [] });
  const rooms = [{ id: 'p', name: 'Book club', creator: { visitorId: 'sam', name: 'Sam' }, lastUsedAt: '2026-12-10T00:00:00Z', wipesAt: '2027-01-09T00:00:00Z', access: [], blocked: [] }];
  seam.api.overseerPrivateRooms.mockResolvedValue(rooms);
  seam.api.overseerRemovedPrivateRooms.mockResolvedValue({ restoreDays: 7, rooms: [] });
  expect((await admin.loadAdmin(undefined, true)).oversight).toEqual({ rooms, removed: { restoreDays: 7, rooms: [] } });
});

it('re-reads the session when the server says this account is no longer an overseer', async () => {
  seam.api.accountSession.mockImplementation(async () => ({ ...session(), overseer: true }));
  const { store, admin } = await booted();
  expect(admin.isOverseer(store.getState())).toBe(true);
  seam.api.accountSession.mockImplementation(async () => session());
  await expect(admin.adminRequest(() => Promise.reject(new ApiError(403, 'overseer_required', 'no')))).rejects.toMatchObject({ code: 'overseer_required' });
  await vi.waitFor(() => expect(admin.isOverseer(store.getState())).toBe(false));
  expect(admin.isAdmin(store.getState())).toBe(true);
});

it('re-reads its own visitor after changing its own private-rooms mark, so the room list follows at once', async () => {
  const { store, admin } = await booted();
  seam.api.accountSession.mockImplementation(async () => ({ ...session(), visitor: { ...me, mayCreatePrivateRooms: true } }));
  await admin.setPrivateRooms('sam', true);
  expect(seam.api.adminSetPrivateRooms).toHaveBeenLastCalledWith('sam', true);
  expect(seam.api.accountSession).toHaveBeenCalledTimes(1);
  expect(store.getState().visitor?.mayCreatePrivateRooms).toBeFalsy();
  await admin.setPrivateRooms('self', true);
  expect(seam.api.adminSetPrivateRooms).toHaveBeenLastCalledWith('self', true);
  expect(store.getState().visitor?.mayCreatePrivateRooms).toBe(true);
});

it('leaves its visitor alone when the change to its own mark is refused', async () => {
  const { admin } = await booted();
  seam.api.adminSetPrivateRooms.mockRejectedValue(new ApiError(403, 'recent_proof_required', 'verify'));
  await expect(admin.setPrivateRooms('self', true)).rejects.toMatchObject({ code: 'recent_proof_required' });
  expect(seam.api.accountSession).toHaveBeenCalledTimes(1);
});

it('tells pending, used, revoked and expired invitations apart', async () => {
  const { invitationStatus } = await import('./admin');
  const base = { id: 'i', createdAt: '2026-12-01T00:00:00Z', expiresAt: '2026-12-08T00:00:00Z', redeemed: false, revoked: false };
  const now = Date.parse('2026-12-05T00:00:00Z');
  expect(invitationStatus(base, now)).toBe('pending');
  expect(invitationStatus({ ...base, redeemed: true }, now)).toBe('redeemed');
  expect(invitationStatus({ ...base, revoked: true }, now)).toBe('revoked');
  expect(invitationStatus(base, Date.parse('2026-12-09T00:00:00Z'))).toBe('expired');
});
