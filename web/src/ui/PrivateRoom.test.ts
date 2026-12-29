import { act, createElement } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { ApiError, type Room } from '../api/client';
import { setState } from '../app/store';
import { setLanguage, t } from '../strings';
import { wipeDate } from './PrivateRoom';
import { Rooms } from './Rooms';

const seam = vi.hoisted(() => ({
  api: { roomLink: vi.fn(), roomAccess: vi.fn(), removeRoomAccess: vi.fn(), allowRoomAccess: vi.fn(), replaceRoomLink: vi.fn() },
}));
vi.mock('../api/client', async (original) => ({ ...await original<typeof import('../api/client')>(), api: seam.api }));
vi.mock('../app/controller', () => ({ currentSessionEpoch: () => 1, handleAccountError: vi.fn(), sessionIsChanging: () => false, viewRoom: vi.fn() }));

const club: Room = { id: 'club', name: 'Book club', occupancy: [], private: true, wipesAt: '2027-01-09T12:00:00Z', isCreator: true };
const list = {
  access: [
    { visitorId: 'self', name: 'Alex', kind: 'account' as const, grantedAt: '2026-11-01T12:00:00Z', roomCreator: true },
    { visitorId: 'jo', name: 'Jo', kind: 'room_guest' as const, grantedAt: '2026-11-20T12:00:00Z', roomCreator: false },
  ],
  blocked: [{ visitorId: 'lee', name: 'Lee', kind: 'guest' as const, blockedAt: '2026-12-01T12:00:00Z' }],
};
let host: HTMLDivElement;
let root: Root;
const button = (text: string) => [...document.querySelectorAll('button')].find(b => b.textContent === text || b.getAttribute('aria-label') === text);
const click = (text: string) => act(async () => { const target = button(text); if (!target) throw new Error(`no button ${text}`); target.click(); });
const dialogText = () => document.querySelector('dialog')?.textContent ?? '';
async function render(room: Room | null) { await act(async () => root.render(createElement(Rooms, { room, status: null }))); }
async function openDetails(room: Room) {
  await render(room);
  await click(`${t.privateRooms.privateRoom}: ${t.privateRooms.wipesOn(wipeDate(room.wipesAt!))}`);
}

beforeEach(() => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true); setLanguage('en'); vi.clearAllMocks();
  HTMLDialogElement.prototype.showModal = function() { this.open = true; };
  HTMLDialogElement.prototype.close = function() { this.open = false; };
  seam.api.roomLink.mockResolvedValue({ url: 'https://falky.test/#room=club' });
  seam.api.roomAccess.mockResolvedValue(list);
  seam.api.removeRoomAccess.mockResolvedValue(undefined);
  seam.api.allowRoomAccess.mockResolvedValue(undefined);
  setState({ rooms: [], viewedRoomId: null, visitor: null });
  host = document.createElement('div'); document.body.append(host); root = createRoot(host);
});
afterEach(async () => { await act(async () => root.unmount()); host.remove(); vi.unstubAllGlobals(); });

it('tells everyone with room access that overseers can see the room and who has access, and shows them no access list', async () => {
  await openDetails({ ...club, isCreator: false });
  expect(dialogText()).toContain('Overseers of this server can see this room and who has room access to it.');
  expect(seam.api.roomAccess).not.toHaveBeenCalled();
  expect(dialogText()).not.toContain('Room access');
});

it('shows the room creator who has room access and who is blocked, with Remove for all but themself and Allow again', async () => {
  await openDetails(club);
  expect(dialogText()).toContain('Overseers of this server can see this room');
  expect(seam.api.roomAccess).toHaveBeenCalledWith('club', expect.anything());
  const rows = [...document.querySelectorAll('.room-person')].map(row => row.querySelector('strong')?.textContent);
  expect(rows).toEqual(['Alex', 'Jo', 'Lee']);
  expect(dialogText()).toContain('Room creator · since');
  expect(dialogText()).toContain('Room guest · since');
  expect(dialogText()).toContain('Guest · blocked');
  expect(button('Remove Alex’s room access')).toBeUndefined();

  seam.api.roomAccess.mockResolvedValue({ access: [list.access[0]], blocked: [...list.blocked, { visitorId: 'jo', name: 'Jo', kind: 'room_guest', blockedAt: '2026-12-11T12:00:00Z' }] });
  await click('Remove Jo’s room access');
  expect(seam.api.removeRoomAccess).toHaveBeenCalledWith('club', 'jo');
  expect(button('Remove Jo’s room access')).toBeUndefined();
  expect(button('Allow Jo again')).toBeDefined();

  seam.api.roomAccess.mockResolvedValue({ access: [list.access[0]], blocked: [] });
  await click('Allow Lee again');
  expect(seam.api.allowRoomAccess).toHaveBeenCalledWith('club', 'lee');
  expect(dialogText()).not.toContain('Blocked');
});

it('drops the room guests from the access list once the room creator replaces the room link', async () => {
  seam.api.replaceRoomLink.mockResolvedValue({ url: 'https://falky.test/#room=fresh' });
  await openDetails(club);
  expect(button('Remove Jo’s room access')).toBeDefined();

  seam.api.roomAccess.mockResolvedValue({ access: [list.access[0]], blocked: list.blocked });
  await click('Replace link');
  await click('Replace link');
  expect(seam.api.replaceRoomLink).toHaveBeenCalledWith('club');
  expect(dialogText()).toContain(t.privateRooms.replaced);
  expect(document.querySelector<HTMLInputElement>('dialog .room-link input')?.value).toBe('https://falky.test/#room=fresh');
  const rows = [...document.querySelectorAll('.room-person')].map(row => row.querySelector('strong')?.textContent);
  expect(rows).toEqual(['Alex', 'Lee']);
  expect(button('Remove Jo’s room access')).toBeUndefined();
});

it('says why a change was refused', async () => {
  seam.api.removeRoomAccess.mockRejectedValueOnce(new ApiError(409, 'identity_is_room_creator', 'no'));
  await openDetails(club);
  await click('Remove Jo’s room access');
  expect(document.querySelector('dialog [role="alert"]')?.textContent).toBe('The room creator’s room access can’t be removed.');
});

it('shows the existing empty state once the last room is gone', async () => {
  setState({ visitor: { id: 'self', name: 'Alex', nameTaken: false, colour: { visitorId: 'self', palette: 'sky', revision: 1 } } });
  await render(null);
  expect(host.querySelector('.room-now-name')?.textContent).toBe(t.noRoomsTitle);
});
