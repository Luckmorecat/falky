import { act, createElement } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { ApiError } from '../api/client';
import { setState } from '../app/store';
import { setLanguage, t } from '../strings';
import { AdminPanel } from './AdminPanel';

const seam = vi.hoisted(() => ({
  api: {
    rooms: vi.fn(), adminAccessLink: vi.fn(), adminInvitations: vi.fn(), adminAccounts: vi.fn(), adminCreateRoom: vi.fn(), adminRenameRoom: vi.fn(),
    adminRotateAccessLink: vi.fn(), adminCreateInvitation: vi.fn(), adminRevokeInvitation: vi.fn(), adminDisableAccount: vi.fn(), adminSetPrivateRooms: vi.fn(),
    adminRemoveRoom: vi.fn(), adminRemovedRooms: vi.fn(), adminRestoreRoom: vi.fn(),
    overseerPrivateRooms: vi.fn(), overseerRemovedPrivateRooms: vi.fn(), overseerRemovePrivateRoom: vi.fn(), overseerRestorePrivateRoom: vi.fn(),
    overseerRoomLink: vi.fn(), overseerReplaceRoomLink: vi.fn(), overseerTakeRoomAccess: vi.fn(), overseerRemoveRoomAccess: vi.fn(), overseerAllowRoomAccess: vi.fn(),
  },
  gainRoom: vi.fn(),
  reauthenticate: vi.fn(),
  ui: { locked: false, entryOpen: false, run: <T,>(action: () => Promise<T>) => action() },
}));
vi.mock('../api/client', async (original) => ({ ...await original<typeof import('../api/client')>(), api: seam.api }));
vi.mock('../app/controller', () => ({ accessEnded: () => false, currentSessionEpoch: () => 1, refreshMe: vi.fn() }));
vi.mock('../app/accounts', async (original) => ({ ...await original<typeof import('../app/accounts')>(), reauthenticate: seam.reauthenticate }));
vi.mock('../app/roomAccess', async (original) => ({ ...await original<typeof import('../app/roomAccess')>(), gainRoom: seam.gainRoom }));
vi.mock('./AccountFlow', async (original) => ({ ...await original<typeof import('./AccountFlow')>(), useAccountUI: () => seam.ui }));

const proof = () => new ApiError(403, 'recent_proof_required', 'verify');
const accounts = [
  { id: 'self', name: 'Alex', admin: true, disabled: false, privateRooms: true },
  { id: 'watch', name: 'Olena', admin: true, overseer: true, disabled: false, privateRooms: false },
  { id: 'sam', name: 'Sam', admin: false, disabled: false, privateRooms: false },
  { id: 'gone', name: 'Kim', admin: false, disabled: true, privateRooms: true },
];
const invitations = [
  { id: 'open', createdAt: '2026-12-10T00:00:00Z', expiresAt: '2099-12-17T00:00:00Z', redeemed: false, revoked: false },
  { id: 'used', createdAt: '2026-12-01T00:00:00Z', expiresAt: '2099-12-08T00:00:00Z', redeemed: true, revoked: false },
];
const created = { id: 'new', link: 'https://falky.test/#invite=once', createdAt: '2026-12-11T00:00:00Z', expiresAt: '2099-12-18T00:00:00Z' };
/** The Revoke label names the creation day as the panel formats it, in the local time zone. */
const revokeFor = (createdAt: string) => t.admin.revokeLabel(new Date(createdAt).toLocaleDateString(t.locale, { day: 'numeric', month: 'long', year: 'numeric' }));
let host: HTMLDivElement;
let root: Root;
const buttons = () => [...host.querySelectorAll('button')];
const button = (text: string) => buttons().find(b => b.textContent === text || b.getAttribute('aria-label') === text);
const click = (text: string) => act(async () => { const target = button(text); if (!target) throw new Error(`no button ${text}`); target.click(); });
const visible = (el: Element) => !el.closest('[hidden]');
const links = () => [...host.querySelectorAll<HTMLInputElement>('input[readonly]')].map(i => i.value);
const shown = (text: string) => [...host.querySelectorAll('*')].some(el => el.children.length === 0 && el.textContent?.includes(text) && visible(el));
async function type(input: HTMLInputElement, value: string) {
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(input, value);
    input.dispatchEvent(new Event('input', { bubbles: true }));
  });
}
async function render() { await act(async () => root.render(createElement(AdminPanel, { active: true }))); }

beforeEach(() => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true); setLanguage('en'); vi.clearAllMocks();
  seam.api.rooms.mockResolvedValue([{ id: 'lounge', name: 'Lounge', occupancy: [] }, { id: 'mine', name: 'Hideout', occupancy: [], private: true }]);
  seam.api.adminAccessLink.mockResolvedValue('https://falky.test/#k=first');
  seam.api.adminInvitations.mockResolvedValue(invitations);
  seam.api.adminAccounts.mockResolvedValue(accounts);
  seam.api.adminRemovedRooms.mockResolvedValue({ restoreDays: 7, rooms: [] });
  seam.api.overseerRemovedPrivateRooms.mockResolvedValue({ restoreDays: 7, rooms: [] });
  seam.api.overseerPrivateRooms.mockResolvedValue([]);
  setState({ accountSession: null, visitor: null });
  seam.reauthenticate.mockResolvedValue({});
  host = document.createElement('div'); document.body.append(host); root = createRoot(host);
});
afterEach(async () => { await act(async () => root.unmount()); host.remove(); vi.unstubAllGlobals(); });

it('asks for a passkey before showing anything, then loads the content', async () => {
  seam.api.adminAccessLink.mockRejectedValueOnce(proof());
  await render();
  expect(button('Verify with a passkey')).toBeDefined();
  expect(shown('a security key or a passkey on your phone, or use a device that has one')).toBe(true);
  expect(shown('Account tab')).toBe(false);
  expect(shown('Lounge')).toBe(false);
  await click('Verify with a passkey');
  expect(seam.reauthenticate).toHaveBeenCalledTimes(1);
  expect(button('Verify with a passkey')).toBeUndefined();
  expect(shown('Lounge')).toBe(true);
  expect(shown('Hideout')).toBe(false);
});

it('says plainly when the passkey could not be used and stays on the verify step', async () => {
  seam.api.adminAccessLink.mockRejectedValue(proof());
  seam.reauthenticate.mockRejectedValueOnce({ code: 'rejected' });
  await render();
  await click('Verify with a passkey');
  expect(host.querySelector('[role="alert"]')?.textContent).toBe('The passkey could not be used. Try again or use another passkey.');
  expect(button('Verify with a passkey')).toBeDefined();
});

it('asks again when a change meets an expired proof, keeps the draft and does not repeat the change', async () => {
  await render();
  await click('Rename: Lounge');
  const input = host.querySelector<HTMLInputElement>('input[aria-invalid]')!;
  await type(input, 'Den');
  seam.api.adminRenameRoom.mockRejectedValueOnce(proof());
  await click('Save');
  expect(button('Verify with a passkey')).toBeDefined();
  expect(shown('your last change was not made')).toBe(true);
  expect(input.closest('[hidden]')).not.toBeNull();
  await click('Verify with a passkey');
  expect(seam.api.adminRenameRoom).toHaveBeenCalledTimes(1);
  expect(shown('Your last change was not made')).toBe(true);
  expect(input.isConnected && input.value).toBe('Den');
  seam.api.adminRenameRoom.mockResolvedValueOnce({ id: 'lounge', name: 'Den' });
  await click('Save');
  expect(seam.api.adminRenameRoom).toHaveBeenLastCalledWith('lounge', 'Den');
});

it('shows a name refusal next to the control', async () => {
  await render();
  const input = host.querySelector<HTMLInputElement>('.account-add input')!;
  await type(input, 'Lounge');
  seam.api.adminCreateRoom.mockRejectedValueOnce(new ApiError(409, 'name_taken', 'taken'));
  await click('Create room');
  expect(host.querySelector(`#${CSS.escape(input.getAttribute('aria-describedby')!)}`)?.textContent).toBe('Another room already has this name.');
});

it('replaces the access link only after the inline confirmation, then shows the new link', async () => {
  await render();
  await click('Replace access link');
  expect(seam.api.adminRotateAccessLink).not.toHaveBeenCalled();
  expect(shown('Guests lose access immediately. Accounts keep theirs.')).toBe(true);
  await click('Cancel');
  expect(shown('Guests lose access immediately.')).toBe(false);
  await click('Replace access link');
  seam.api.adminRotateAccessLink.mockResolvedValueOnce('https://falky.test/#k=second');
  seam.api.adminAccessLink.mockResolvedValue('https://falky.test/#k=second');
  await click('Replace link');
  expect(seam.api.adminRotateAccessLink).toHaveBeenCalledTimes(1);
  expect([...host.querySelectorAll<HTMLInputElement>('input[readonly]')].map(i => i.value)).toContain('https://falky.test/#k=second');
  expect(shown('The access link was replaced.')).toBe(true);
});

it('shows a new invitation link once, lists invitations without links and revokes a pending one in one click', async () => {
  await render();
  expect(host.querySelectorAll('input[readonly]')).toHaveLength(1);
  expect(shown('Pending')).toBe(true); expect(shown('Used')).toBe(true);
  expect(buttons().filter(b => b.textContent === 'Revoke')).toHaveLength(1);
  seam.api.adminCreateInvitation.mockResolvedValueOnce({ id: 'new', link: 'https://falky.test/#invite=once', createdAt: '2026-12-11T00:00:00Z', expiresAt: '2099-12-18T00:00:00Z' });
  await click('Create invitation');
  expect([...host.querySelectorAll<HTMLInputElement>('input[readonly]')].map(i => i.value)).toContain('https://falky.test/#invite=once');
  const loads = seam.api.adminInvitations.mock.calls.length;
  await click('Revoke');
  expect(seam.api.adminRevokeInvitation).toHaveBeenCalledWith('open');
  expect(seam.api.adminInvitations.mock.calls.length).toBe(loads + 1);
});

it('names the account that used an invitation, its ID and where it registered from, as far as the server knows them', async () => {
  const day = (at: string) => new Date(at).toLocaleDateString(t.locale, { day: 'numeric', month: 'long', year: 'numeric' });
  const used = { expiresAt: '2099-12-09T00:00:00Z', redeemed: true, revoked: false };
  seam.api.adminInvitations.mockResolvedValue([
    { ...used, id: 'known', createdAt: '2026-12-02T00:00:00Z', redemption: { at: '2026-12-03T12:00:00Z', accountId: '01JBX6Z8Q3M5W2K7R9T4V1C0DE', accountName: 'Sam', ip: '203.0.113.42', location: { countryCode: 'UA', city: 'Kyiv' } } },
    { ...used, id: 'unmatched', createdAt: '2026-11-20T00:00:00Z', redemption: { at: '2026-11-21T12:00:00Z' } },
  ]);
  await render();
  expect(shown('Used by Sam')).toBe(true);
  expect(shown(`Created ${day('2026-12-02T00:00:00Z')} · used ${day('2026-12-03T12:00:00Z')}`)).toBe(true);
  expect([...host.querySelectorAll('.admin-redeemer-id')].map(el => el.textContent)).toEqual(['Account ID 01JBX6Z8Q3M5W2K7R9T4V1C0DE']);
  expect([...host.querySelectorAll('.admin-redeemer-from')].map(el => el.textContent)).toEqual(['Approximate location ≈ Kyiv, Ukraine · 203.0.113.42']);
  expect(shown(`Created ${day('2026-11-20T00:00:00Z')} · used ${day('2026-11-21T12:00:00Z')}`)).toBe(true);
  expect([...host.querySelectorAll('strong')].filter(el => el.textContent === 'Used')).toHaveLength(1);
});

it('disables an account only after naming it and saying it is permanent, never an admin or a disabled one', async () => {
  await render();
  expect(buttons().filter(b => b.textContent === 'Disable')).toHaveLength(1);
  await click('Disable');
  expect(seam.api.adminDisableAccount).not.toHaveBeenCalled();
  expect(shown('Disable Sam?')).toBe(true);
  expect(shown('This is permanent.')).toBe(true);
  const loads = seam.api.adminAccounts.mock.calls.length;
  await click('Disable for good');
  expect(seam.api.adminDisableAccount).toHaveBeenCalledWith('sam');
  expect(seam.api.adminAccounts.mock.calls.length).toBe(loads + 1);
  expect(host.textContent).not.toMatch(/recover/i);
});

it('allows private rooms per account without confirmation and only marks a disabled account', async () => {
  await render();
  const switches = [...host.querySelectorAll<HTMLInputElement>('input[role="switch"]')];
  expect(switches.map(s => s.getAttribute('aria-label'))).toEqual(['Alex may create private rooms', 'Olena may create private rooms', 'Sam may create private rooms']);
  expect(shown('Disabled · May create private rooms')).toBe(true);
  await act(async () => switches[2]!.click());
  expect(seam.api.adminSetPrivateRooms).toHaveBeenCalledWith('sam', true);
});

it('marks an overseer apart from an admin and offers to disable neither', async () => {
  await render();
  const marks = [...host.querySelectorAll('.admin-account')].map(row => [row.querySelector('strong')?.textContent, row.querySelector('.set-note')?.textContent ?? '']);
  expect(marks).toEqual([['Alex', 'Admin'], ['Olena', 'Overseer'], ['Sam', ''], ['Kim', 'Disabled · May create private rooms']]);
  expect(buttons().filter(b => b.textContent === 'Disable')).toHaveLength(1);
});

it('after verifying, shows a failed reload with a way to try again instead of asking to verify', async () => {
  await render();
  await click('Replace access link');
  seam.api.adminRotateAccessLink.mockRejectedValueOnce(proof());
  await click('Replace link');
  seam.api.adminAccessLink.mockRejectedValueOnce(new ApiError(0, 'network', 'unreachable'));
  await click('Verify with a passkey');
  expect(button('Verify with a passkey')).toBeUndefined();
  expect(shown('Verify again to carry on')).toBe(false);
  expect([...host.querySelectorAll('[role="alert"]')].filter(visible).map(e => e.textContent)).toEqual([expect.stringContaining('Could not load the Admin tab.')]);
  await click('Try again');
  expect(host.querySelector('[role="alert"]')).toBeNull();
  expect(shown('Lounge')).toBe(true);
});

it('shows a failed load with a way to try again when the tab opens again while a proof is due', async () => {
  seam.api.adminAccessLink.mockRejectedValueOnce(proof());
  await render();
  await act(async () => root.render(createElement(AdminPanel, { active: false })));
  seam.api.adminAccessLink.mockRejectedValueOnce(new ApiError(0, 'network', 'unreachable'));
  await render();
  expect(host.querySelector('[role="alert"]')?.textContent).toContain('Could not load the Admin tab.');
  seam.api.adminAccessLink.mockRejectedValueOnce(proof());
  await click('Try again');
  expect(host.querySelector('[role="alert"]')).toBeNull();
  expect(button('Verify with a passkey')).toBeDefined();
});

it('does not repeat a refused access link replacement after verifying', async () => {
  await render();
  await click('Replace access link');
  seam.api.adminRotateAccessLink.mockRejectedValueOnce(proof());
  await click('Replace link');
  await click('Verify with a passkey');
  expect(seam.api.adminRotateAccessLink).toHaveBeenCalledTimes(1);
  expect(button('Replace link')).toBeUndefined();
  expect(shown('Your last change was not made')).toBe(true);
  expect(shown('The access link was replaced')).toBe(false);
});

it('does not repeat a refused disable after verifying', async () => {
  await render();
  await click('Disable');
  seam.api.adminDisableAccount.mockRejectedValueOnce(proof());
  await click('Disable for good');
  await click('Verify with a passkey');
  expect(seam.api.adminDisableAccount).toHaveBeenCalledTimes(1);
  expect(button('Disable for good')).toBeUndefined();
  expect(button('Disable')).toBeDefined();
  expect(shown('Your last change was not made')).toBe(true);
});

it('keeps a new invitation link across the verify step, and drops it when the tab closes or the invitation is no longer pending', async () => {
  await render();
  seam.api.adminCreateInvitation.mockResolvedValueOnce(created);
  seam.api.adminInvitations.mockResolvedValue([{ ...created, redeemed: false, revoked: false }, ...invitations]);
  await click('Create invitation');
  await click('Rename: Lounge');
  seam.api.adminRenameRoom.mockRejectedValueOnce(proof());
  await click('Save');
  expect(button('Verify with a passkey')).toBeDefined();
  await click('Verify with a passkey');
  expect(links()).toContain(created.link);
  await act(async () => root.render(createElement(AdminPanel, { active: false })));
  await render();
  expect(links()).not.toContain(created.link);

  seam.api.adminCreateInvitation.mockResolvedValueOnce(created);
  await click('Create invitation');
  expect(links()).toContain(created.link);
  seam.api.adminInvitations.mockResolvedValue([{ ...created, redeemed: false, revoked: true }, ...invitations]);
  await click(revokeFor(created.createdAt));
  expect(links()).not.toContain(created.link);
});

describe('a new invitation link stays until the server says it is used or revoked', () => {

  it('even when the browser clock already counts it as expired', async () => {
    const past = { ...created, expiresAt: '2000-01-01T00:00:00Z' };
    await render();
    seam.api.adminCreateInvitation.mockResolvedValueOnce(past);
    seam.api.adminInvitations.mockResolvedValue([{ ...past, redeemed: false, revoked: false }, ...invitations]);
    await click('Create invitation');
    expect(shown('Expired')).toBe(true);
    expect(links()).toContain(created.link);
  });

  it('when the refreshed list lacks it', async () => {
    await render();
    seam.api.adminCreateInvitation.mockResolvedValueOnce(created);
    await click('Create invitation');
    expect(links()).toContain(created.link);
    await click(revokeFor(invitations[0]!.createdAt));
    expect(links()).toContain(created.link);
  });

  it('when the reload after creating it fails', async () => {
    await render();
    seam.api.adminCreateInvitation.mockResolvedValueOnce(created);
    seam.api.adminAccessLink.mockRejectedValueOnce(new ApiError(0, 'network', 'unreachable'));
    await click('Create invitation');
    expect(links()).toContain(created.link);
    expect(host.querySelector('[role="alert"]')?.textContent).toContain('Could not load the Admin tab.');
    await click('Try again');
    expect(links()).toContain(created.link);
  });

  it('when the reload after creating it is refused for proof', async () => {
    await render();
    seam.api.adminCreateInvitation.mockResolvedValueOnce(created);
    seam.api.adminAccessLink.mockRejectedValueOnce(proof());
    await click('Create invitation');
    expect(button('Verify with a passkey')).toBeDefined();
    expect([...host.querySelectorAll<HTMLInputElement>('input[readonly]')].filter(visible).map(i => i.value)).not.toContain(created.link);
    seam.api.adminInvitations.mockResolvedValue([{ ...created, redeemed: false, revoked: false }, ...invitations]);
    await click('Verify with a passkey');
    expect(links()).toContain(created.link);
    expect(shown('Your last change was not made')).toBe(false);
    expect(seam.api.adminCreateInvitation).toHaveBeenCalledTimes(1);
  });
});

const dayOf = (at: string) => new Date(at).toLocaleDateString(t.locale, { day: 'numeric', month: 'long', year: 'numeric' });
const alerts = () => [...host.querySelectorAll('[role="alert"]')].filter(visible).map(e => e.textContent);
const self = { id: 'self', name: 'Alex', nameTaken: false, colour: { visitorId: 'self', palette: 'sky' as const, revision: 1 } };
function signedIn(overseer: boolean) {
  setState({ visitor: self, accountSession: { visitor: self, kind: 'account', expiresAt: '2099-01-01T00:00:00Z', admin: true, ...(overseer ? { overseer: true } : {}) } });
}

describe('removing and restoring ordinary rooms', () => {
  it('removes a room only after a confirmation naming how long it stays restorable and that it is then wiped for good', async () => {
    seam.api.adminRemovedRooms.mockResolvedValue({ restoreDays: 3, rooms: [] });
    await render();
    await click('Remove: Lounge');
    expect(shown('Remove “Lounge”?')).toBe(true);
    expect(shown('For 3 days any admin can restore it with its messages and images; then it’s wiped for good.')).toBe(true);
    expect(seam.api.adminRemoveRoom).not.toHaveBeenCalled();
    await click('Cancel');
    expect(shown('Remove “Lounge”?')).toBe(false);
    await click('Remove: Lounge');
    seam.api.rooms.mockResolvedValue([]);
    await click('Remove room');
    expect(seam.api.adminRemoveRoom).toHaveBeenCalledWith('lounge');
    expect(shown(t.admin.noRooms)).toBe(true);
  });

  it('lists removed rooms with the day each is wiped for good, and restores one', async () => {
    const wipesAt = '2026-12-18T12:00:00Z';
    seam.api.adminRemovedRooms.mockResolvedValue({ restoreDays: 7, rooms: [{ id: 'games', name: 'Games', removedAt: '2026-12-11T12:00:00Z', wipesAt }] });
    seam.api.adminRestoreRoom.mockResolvedValue({ id: 'games', name: 'Games' });
    await render();
    expect(shown(`Wiped for good on ${dayOf(wipesAt)}`)).toBe(true);
    await click('Restore: Games');
    expect(seam.api.adminRestoreRoom).toHaveBeenCalledWith('games', undefined);
  });

  it('asks for a new name when the removed room’s name is taken, then restores it under that name', async () => {
    seam.api.adminRemovedRooms.mockResolvedValue({ restoreDays: 7, rooms: [{ id: 'old', name: 'Lounge', removedAt: '2026-12-11T12:00:00Z', wipesAt: '2026-12-18T12:00:00Z' }] });
    seam.api.adminRestoreRoom.mockRejectedValueOnce(new ApiError(409, 'name_taken', 'taken')).mockResolvedValueOnce({ id: 'old', name: 'Old lounge' });
    await render();
    await click('Restore: Lounge');
    expect(alerts()).toEqual([t.admin.nameTaken]);
    const input = host.querySelector<HTMLInputElement>('input[aria-invalid="true"]')!;
    expect(host.querySelector(`label[for="${input.id}"]`)?.textContent).toBe('“Lounge” is taken. Restore the room under a new name');
    await type(input, 'Old lounge');
    await click('Restore');
    expect(seam.api.adminRestoreRoom).toHaveBeenLastCalledWith('old', 'Old lounge');
  });

  it('shows no private rooms group to an admin who is not an overseer', async () => {
    signedIn(false);
    await render();
    expect(seam.api.overseerPrivateRooms).not.toHaveBeenCalled();
    expect(shown('Every private room on this server')).toBe(false);
  });
});

describe('overseeing private rooms', () => {
  const club = {
    id: 'club', name: 'Book club', creator: { visitorId: 'sam', name: 'Sam' }, lastUsedAt: '2026-12-10T12:00:00Z', wipesAt: '2027-01-09T12:00:00Z',
    access: [
      { visitorId: 'sam', name: 'Sam', kind: 'account' as const, grantedAt: '2026-11-01T12:00:00Z', roomCreator: true },
      { visitorId: 'jo', name: 'Jo', kind: 'room_guest' as const, grantedAt: '2026-11-20T12:00:00Z', roomCreator: false },
    ],
    blocked: [{ visitorId: 'lee', name: 'Lee', kind: 'guest' as const, blockedAt: '2026-12-01T12:00:00Z' }],
  };
  beforeEach(() => {
    signedIn(true);
    seam.api.overseerPrivateRooms.mockResolvedValue([club]);
    seam.api.overseerRoomLink.mockResolvedValue({ url: 'https://falky.test/#room=first' });
    seam.api.overseerReplaceRoomLink.mockResolvedValue({ url: 'https://falky.test/#room=second' });
  });

  it('lists every private room with its room creator and last use', async () => {
    await render();
    expect(shown('Room creator: Sam · last used ' + dayOf(club.lastUsedAt))).toBe(true);
    expect(shown('Jo')).toBe(false);
  });

  it('shows the room link and replaces it only after the confirmation', async () => {
    await render();
    await click('Manage: Book club');
    expect(button('Manage: Book club')?.getAttribute('aria-expanded')).toBe('true');
    expect(links()).toContain('https://falky.test/#room=first');
    await click('Replace link');
    expect(shown('Replace the room link?')).toBe(true);
    expect(seam.api.overseerReplaceRoomLink).not.toHaveBeenCalled();
    expect(button('Remove Jo’s room access')).toBeDefined();
    seam.api.overseerPrivateRooms.mockResolvedValue([{ ...club, access: [club.access[0]] }]);
    await click('Replace link');
    expect(seam.api.overseerReplaceRoomLink).toHaveBeenCalledWith('club');
    expect(links()).toContain('https://falky.test/#room=second');
    expect(button('Remove Jo’s room access')).toBeUndefined();
  });

  it('shows the access list with Remove for all but the room creator, and the blocked list with Allow again', async () => {
    await render();
    await click('Manage: Book club');
    expect(shown('Room creator · since ' + dayOf('2026-11-01T12:00:00Z'))).toBe(true);
    expect(shown('Room guest · since ' + dayOf('2026-11-20T12:00:00Z'))).toBe(true);
    expect(button('Remove Sam’s room access')).toBeUndefined();
    await click('Remove Jo’s room access');
    expect(seam.api.overseerRemoveRoomAccess).toHaveBeenCalledWith('club', 'jo');
    expect(shown('Guest · blocked ' + dayOf('2026-12-01T12:00:00Z'))).toBe(true);
    await click('Allow Lee again');
    expect(seam.api.overseerAllowRoomAccess).toHaveBeenCalledWith('club', 'lee');
  });

  it('takes room access and puts the room in the overseer’s rooms, offering it only while they lack it', async () => {
    const room = { id: 'club', name: 'Book club', occupancy: [], private: true };
    seam.api.overseerTakeRoomAccess.mockResolvedValue(room);
    await render();
    await click('Manage: Book club');
    seam.api.overseerPrivateRooms.mockResolvedValue([{ ...club, access: [...club.access, { visitorId: 'self', name: 'Alex', kind: 'account', grantedAt: '2026-12-11T12:00:00Z', roomCreator: false }] }]);
    await click('Take room access');
    expect(seam.api.overseerTakeRoomAccess).toHaveBeenCalledWith('club');
    expect(seam.gainRoom).toHaveBeenCalledWith(room);
    expect(shown('You have room access to “Book club” now.')).toBe(true);
    expect(button('Take room access')).toBeUndefined();
  });

  it('removes a private room only after a confirmation naming the restore period, and restores a removed one', async () => {
    seam.api.overseerRemovedPrivateRooms.mockResolvedValue({ restoreDays: 5, rooms: [{ id: 'studio', name: 'Studio', creator: { visitorId: 'robin', name: 'Robin' }, removedAt: '2026-12-10T12:00:00Z', wipesAt: '2026-12-15T12:00:00Z' }] });
    await render();
    expect(shown('Room creator: Robin · wiped for good on ' + dayOf('2026-12-15T12:00:00Z'))).toBe(true);
    await click('Manage: Book club');
    await click('Remove: Book club');
    expect(shown('For 5 days an overseer can restore it with everything in it; then it’s wiped for good.')).toBe(true);
    await click('Remove room');
    expect(seam.api.overseerRemovePrivateRoom).toHaveBeenCalledWith('club');
    await click('Restore: Studio');
    expect(seam.api.overseerRestorePrivateRoom).toHaveBeenCalledWith('studio');
  });

  it('says why a change was refused next to the room', async () => {
    seam.api.overseerRemoveRoomAccess.mockRejectedValueOnce(new ApiError(404, 'room_access_not_found', 'gone'));
    await render();
    await click('Manage: Book club');
    await click('Remove Jo’s room access');
    expect(alerts()).toEqual(['They no longer have room access to this room.']);
  });
});
