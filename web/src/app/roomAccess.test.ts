import { beforeEach, expect, it, vi } from 'vitest';
import type { LiveHandlers } from '../api/live';
import type { Room, Visitor } from '../api/client';
import type { VoiceSnapshot } from '../voice/types';

const seam = vi.hoisted(() => ({
  api: {
    accountSession: vi.fn(), me: vi.fn(), rooms: vi.fn(), messages: vi.fn(), colours: vi.fn(), attachmentLimits: vi.fn(),
    openRoomLink: vi.fn(), openAccessLink: vi.fn(), enterByRoomLink: vi.fn(), createPrivateRoom: vi.fn(), wipeRoom: vi.fn(), previewRoomLink: vi.fn(),
  },
  live: {} as LiveHandlers, voiceChange: undefined as undefined | ((snapshot: VoiceSnapshot) => void),
  voice: { leave: vi.fn(async () => {}), cancelJoin: vi.fn(), end: vi.fn() },
}));
vi.mock('../api/client', async (original) => ({ ...await original<typeof import('../api/client')>(), api: seam.api }));
vi.mock('../api/live', () => ({ LiveConnection: class {
  constructor(options: typeof seam.live) { seam.live = options; }
  start() {} stop() {}
} }));
vi.mock('@falky/voice', async () => {
  const { idleVoice } = await import('../voice/types');
  return { VoiceSession: class {
    constructor(options: { onChange: typeof seam.voiceChange }) { seam.voiceChange = options.onChange; }
    leave() { return seam.voice.leave(); }
    cancelJoin() { seam.voice.cancelJoin(); }
    end() { seam.voice.end(); seam.voiceChange?.(idleVoice); }
  } };
});
vi.mock('@falky/browser', () => ({}));
vi.mock('./appearance', () => ({ applyAppearance() {} }));

const lounge: Room = { id: 'lounge', name: 'Lounge', occupancy: [] };
const bookClub: Room = { id: 'book', name: 'Book club', occupancy: [], private: true, wipesAt: '2027-01-08T00:00:00Z', isCreator: false };
const film: Room = { id: 'film', name: 'Film night', occupancy: [], private: true, isCreator: false };
const identity = (patch: Partial<Visitor> = {}): Visitor => ({ id: 'self', name: 'Alex', nameTaken: false, colour: { visitorId: 'self', palette: 'sky', revision: 1 }, ...patch });
const ended = (reason: 'wiped' | 'link_replaced' | 'access_removed' | 'room_removed') => ({ type: 'room.access.ended' as const, payload: { roomId: 'book', reason }, eventId: `ended-${reason}`, timestamp: '2026-12-09T00:00:00Z' });

async function start(me: Visitor, rooms: Room[], hash = '') {
  history.replaceState(null, '', '/' + hash);
  seam.api.me.mockResolvedValue(me);
  seam.api.rooms.mockResolvedValue(rooms);
  const app = await import('./controller');
  const access = await import('./roomAccess');
  const { getState } = await import('./store');
  const { getToasts } = await import('./toasts');
  const { t } = await import('../strings');
  await app.boot();
  return { app, access, getState, t, toastTitles: () => getToasts().map((toast) => toast.title) };
}

async function signedOut(hash: string) {
  const { ApiError } = await import('../api/client');
  seam.api.accountSession.mockRejectedValue(new ApiError(401, 'visitor_required', 'no'));
  history.replaceState(null, '', '/' + hash);
  const app = await import('./controller');
  const access = await import('./roomAccess');
  const { getState } = await import('./store');
  const { getEntryLinks } = await import('./entryLinks');
  const { t } = await import('../strings');
  await app.boot();
  expect(getState().phase).toBe('entry');
  return { access, getState, getEntryLinks, t, ApiError };
}

beforeEach(() => {
  vi.resetModules(); vi.clearAllMocks(); localStorage.clear();
  seam.api.accountSession.mockImplementation(async () => ({ visitor: await seam.api.me(), kind: 'guest', expiresAt: '2027-01-01T00:00:00Z' }));
  seam.api.messages.mockResolvedValue([]); seam.api.colours.mockResolvedValue([]);
  seam.api.attachmentLimits.mockResolvedValue({ maxFileBytes: 1, maxAttachments: 4, maxPending: 4, draftTtlSeconds: 60, multipartOverheadBytes: 1 });
});

it('a room guest whose room is wiped or whose link is replaced is told the room is gone, and a gained room takes its place', async () => {
  const { getState, toastTitles } = await start(identity({ roomGuest: true }), [bookClub]);
  expect(getState().viewedRoomId).toBe('book');
  seam.live.onEvent!(ended('link_replaced'));
  expect(getState().rooms).toEqual([]);
  expect(getState().viewedRoomId).toBeNull();
  expect(getState().roomGone).toEqual({ name: 'Book club', reason: 'link_replaced' });
  expect(toastTitles()).toEqual([]);
  seam.live.onEvent!({ type: 'room.access.gained', payload: film, eventId: 'gained', timestamp: '2026-12-09T00:00:00Z' });
  expect(getState().rooms.map((r) => r.id)).toEqual(['film']);
  expect(getState().viewedRoomId).toBe('film');
  expect(getState().roomGone).toBeNull();
  await vi.waitFor(() => expect(seam.api.messages).toHaveBeenCalledWith('film', expect.anything()));
});

it('someone with server access who loses a private room moves to another room and keeps no gone notice', async () => {
  const { getState, t, toastTitles } = await start(identity(), [lounge, bookClub]);
  const { setState } = await import('./store');
  setState({ viewedRoomId: 'book' });
  seam.live.onEvent!(ended('wiped'));
  expect(getState().rooms.map((r) => r.id)).toEqual(['lounge']);
  expect(getState().viewedRoomId).toBe('lounge');
  expect(getState().chats.book).toBeUndefined();
  expect(getState().roomGone).toBeNull();
  expect(toastTitles()).toEqual([t.privateRooms.wipedTitle('Book club')]);
  seam.live.onEvent!(ended('wiped'));
  expect(toastTitles()).toHaveLength(1);
});

it('a reconnect drops rooms that are no longer listed, and a private room the server does not announce stays unknown', async () => {
  const { getState } = await start(identity(), [lounge, bookClub]);
  seam.live.onEvent!({ type: 'room.changed', payload: { id: 'secret', name: 'Not yours', private: true }, eventId: 'changed', timestamp: '2026-12-09T00:00:00Z' });
  expect(getState().rooms.map((r) => r.id)).toEqual(['lounge', 'book']);
  seam.api.rooms.mockResolvedValue([lounge]);
  seam.live.onOpen!();
  await vi.waitFor(() => expect(getState().rooms.map((r) => r.id)).toEqual(['lounge']));
  expect(getState().chats.book).toBeUndefined();
});

it('a room link opened with a session gives room access and shows the room', async () => {
  seam.api.openRoomLink.mockResolvedValue(film);
  const { getState } = await start(identity(), [lounge], '#room=film-secret');
  await vi.waitFor(() => expect(getState().viewedRoomId).toBe('film'));
  expect(seam.api.openRoomLink).toHaveBeenCalledWith('film-secret');
  expect(getState().rooms.map((r) => r.id)).toEqual(['lounge', 'film']);
  expect(location.hash).toBe('');
});

it('a room link that no longer works says so and leaves the rooms alone', async () => {
  const { ApiError } = await import('../api/client');
  seam.api.openRoomLink.mockRejectedValue(new ApiError(403, 'invalid_link', 'no'));
  const { access, getState, t, toastTitles } = await start(identity(), [lounge], '#room=old');
  await vi.waitFor(() => expect(toastTitles()).toEqual([t.privateRooms.linkFailed]));
  expect(getState().rooms.map((r) => r.id)).toEqual(['lounge']);
  expect(getState().roomLinkProblem).toBeNull();
  access.retryRoomLink();
  expect(seam.api.openRoomLink).toHaveBeenCalledTimes(1);
});

it('a room link opened with a session that fails for a passing reason is kept to try again until it opens', async () => {
  const { ApiError } = await import('../api/client');
  seam.api.openRoomLink.mockRejectedValueOnce(new ApiError(0, 'network', 'down')).mockRejectedValueOnce(new ApiError(503, 'unavailable', 'busy')).mockResolvedValueOnce(film);
  const { access, getState, toastTitles } = await start(identity(), [lounge], '#room=film-secret');
  await vi.waitFor(() => expect(getState().roomLinkProblem).toBe('network'));
  expect(getState().rooms.map((r) => r.id)).toEqual(['lounge']);
  expect(toastTitles()).toEqual([]);
  access.retryRoomLink();
  await vi.waitFor(() => expect(getState().roomLinkProblem).toBe('other'));
  access.retryRoomLink();
  await vi.waitFor(() => expect(getState().viewedRoomId).toBe('film'));
  expect(seam.api.openRoomLink.mock.calls).toEqual([['film-secret'], ['film-secret'], ['film-secret']]);
  expect(getState().roomLinkProblem).toBeNull();
});

it('a room link whose open fails while the session changes is opened again once the session is back', async () => {
  const { ApiError } = await import('../api/client');
  let fail!: (err: unknown) => void;
  seam.api.openRoomLink.mockImplementationOnce(() => new Promise((_, reject) => { fail = reject; })).mockImplementation(async () => {
    seam.api.rooms.mockResolvedValue([lounge, film]);
    return film;
  });
  const { app, getState, toastTitles } = await start(identity(), [lounge], '#room=film-secret');
  const { getEntryLinks } = await import('./entryLinks');
  const epoch = app.beginSessionChange();
  fail(new ApiError(0, 'network', 'down'));
  await vi.waitFor(() => expect(getEntryLinks().room).toBe('film-secret'));
  expect(seam.api.openRoomLink).toHaveBeenCalledTimes(1);
  app.resumeSession(epoch);
  await vi.waitFor(() => expect(getState().viewedRoomId).toBe('film'));
  expect(seam.api.openRoomLink.mock.calls).toEqual([['film-secret'], ['film-secret']]);
  expect(getEntryLinks().room).toBeUndefined();
  expect(getState().roomLinkProblem).toBeNull();
  expect(toastTitles()).toEqual([]);
});

it('a room link whose open fails after the session changed is opened again under the new session', async () => {
  const { ApiError } = await import('../api/client');
  let fail!: (err: unknown) => void;
  seam.api.openRoomLink.mockImplementationOnce(() => new Promise((_, reject) => { fail = reject; })).mockResolvedValue(film);
  const { app, access, getState } = await start(identity(), [lounge], '#room=film-secret');
  await app.reconcileSession();
  fail(new ApiError(503, 'unavailable', 'busy'));
  await vi.waitFor(() => expect(getState().viewedRoomId).toBe('film'));
  expect(seam.api.openRoomLink.mock.calls).toEqual([['film-secret'], ['film-secret']]);
  expect(getState().roomLinkProblem).toBeNull();
  access.retryRoomLink();
  expect(seam.api.openRoomLink).toHaveBeenCalledTimes(2);
});

it('a room link the person dismisses after a passing failure is let go', async () => {
  const { ApiError } = await import('../api/client');
  seam.api.openRoomLink.mockRejectedValueOnce(new ApiError(429, 'rate_limited', 'slow down'));
  const { access, getState } = await start(identity(), [lounge], '#room=film-secret');
  await vi.waitFor(() => expect(getState().roomLinkProblem).toBe('rate_limited'));
  access.dismissRoomLink();
  expect(getState().roomLinkProblem).toBeNull();
  access.retryRoomLink();
  expect(seam.api.openRoomLink).toHaveBeenCalledTimes(1);
});

it('the entry screen calls a room link invalid only when the server refuses it, and keeps it for another try otherwise', async () => {
  const { access, getEntryLinks, ApiError } = await signedOut('#room=book-secret');
  seam.api.previewRoomLink.mockRejectedValueOnce(new ApiError(429, 'rate_limited', 'slow down'))
    .mockRejectedValueOnce(new ApiError(0, 'network', 'down'))
    .mockRejectedValueOnce(new ApiError(502, 'other', 'bad gateway'))
    .mockResolvedValueOnce({ name: 'Book club' })
    .mockRejectedValueOnce(new ApiError(403, 'invalid_link', 'no'));
  expect(await access.previewRoomLink()).toEqual({ problem: 'rate_limited' });
  expect(await access.previewRoomLink()).toEqual({ problem: 'network' });
  expect(await access.previewRoomLink()).toEqual({ problem: 'other' });
  expect(getEntryLinks().room).toBe('book-secret');
  expect(await access.previewRoomLink()).toEqual({ name: 'Book club' });
  expect(await access.previewRoomLink()).toEqual({ invalid: true });
  expect(seam.api.previewRoomLink.mock.calls.map(([secret]) => secret)).toEqual(Array(5).fill('book-secret'));
});

it('entering by a room link that fails for a passing reason keeps the link, and a refused link says it is invalid', async () => {
  const { access, getState, getEntryLinks, t, ApiError } = await signedOut('#room=book-secret');
  seam.api.enterByRoomLink.mockRejectedValueOnce(new ApiError(429, 'rate_limited', 'slow down'));
  expect(await access.enterRoom('Sam')).toEqual({ error: t.errors.rate_limited });
  expect(getEntryLinks().room).toBe('book-secret');
  seam.api.enterByRoomLink.mockRejectedValueOnce(new ApiError(0, 'network', 'down'));
  expect(await access.enterRoom('Sam')).toEqual({ error: t.errors.network });
  await vi.waitFor(() => expect(getState().phase).toBe('entry'));
  expect(getEntryLinks().room).toBe('book-secret');
  seam.api.enterByRoomLink.mockRejectedValueOnce(new ApiError(403, 'invalid_link', 'no'));
  expect(await access.enterRoom('Sam')).toEqual({ invalid: true });
  expect(seam.api.enterByRoomLink.mock.calls.map(([secret]) => secret)).toEqual(Array(3).fill('book-secret'));
});

it('losing a room ends voice in it, cancels a join to it, and leaves voice elsewhere alone', async () => {
  const { idleVoice } = await import('../voice/types');
  const { getState } = await start(identity(), [lounge, bookClub, film]);
  seam.voiceChange!({ ...idleVoice, status: 'connected', roomId: 'book' });
  seam.live.onEvent!(ended('wiped'));
  expect(seam.voice.leave).toHaveBeenCalledTimes(1);
  expect(seam.voice.cancelJoin).not.toHaveBeenCalled();
  seam.voiceChange!({ ...idleVoice, status: 'joining', joiningRoomId: 'film' });
  seam.live.onEvent!({ type: 'room.access.ended', payload: { roomId: 'film', reason: 'link_replaced' }, eventId: 'ended-film', timestamp: '2026-12-09T00:00:00Z' });
  expect(seam.voice.cancelJoin).toHaveBeenCalledTimes(1);
  expect(getState().rooms.map((r) => r.id)).toEqual(['lounge']);
  seam.api.rooms.mockResolvedValue([lounge, bookClub]);
  seam.live.onOpen!();
  await vi.waitFor(() => expect(getState().rooms.map((r) => r.id)).toEqual(['lounge', 'book']));
  seam.voiceChange!({ ...idleVoice, status: 'connected', roomId: 'lounge', joiningRoomId: 'book' });
  seam.live.onEvent!({ ...ended('wiped'), eventId: 'ended-again' });
  expect(seam.voice.cancelJoin).toHaveBeenCalledTimes(2);
  expect(seam.voice.leave).toHaveBeenCalledTimes(1);
});

it('a connection closed with 4001 ends the session, voice included', async () => {
  const { idleVoice } = await import('../voice/types');
  const { getState } = await start(identity({ roomGuest: true }), [bookClub]);
  seam.voiceChange!({ ...idleVoice, status: 'connected', roomId: 'book' });
  seam.voice.end.mockClear();
  seam.live.onRevoked!();
  expect(seam.voice.end).toHaveBeenCalledTimes(1);
  expect(getState()).toMatchObject({ phase: 'revoked', visitor: null, rooms: [], viewedRoomId: null });
  expect(getState().voice.status).toBe('idle');
});

it('a room guest who opens the access link keeps their identity and sees every room', async () => {
  seam.api.openAccessLink.mockImplementation(async () => {
    seam.api.me.mockResolvedValue(identity());
    seam.api.rooms.mockResolvedValue([lounge, bookClub]);
    return identity();
  });
  const { getState, t, toastTitles } = await start(identity({ roomGuest: true }), [bookClub], '#k=access');
  expect(seam.api.openAccessLink).toHaveBeenCalledWith('access');
  await vi.waitFor(() => expect(getState().rooms.map((r) => r.id)).toEqual(['lounge', 'book']));
  expect(getState().visitor?.roomGuest).toBeFalsy();
  expect(getState().phase).toBe('ready');
  expect(toastTitles()).toEqual([t.privateRooms.serverAccessTitle]);
});

it('entering by a room link under a held name says which name the room guest received', async () => {
  const { access, getState } = await signedOut('#room=book-secret');
  const { getToasts } = await import('./toasts');
  const { t } = await import('../strings');
  seam.api.accountSession.mockImplementation(async () => ({ visitor: await seam.api.me(), kind: 'guest', expiresAt: '2027-01-01T00:00:00Z' }));
  seam.api.enterByRoomLink.mockResolvedValue({ visitor: identity({ name: 'Sam 2', roomGuest: true }), room: bookClub });
  seam.api.me.mockResolvedValue(identity({ name: 'Sam 2', roomGuest: true }));
  seam.api.rooms.mockResolvedValue([bookClub]);
  expect(await access.enterRoom(' Sam ')).toBeNull();
  expect(seam.api.enterByRoomLink).toHaveBeenCalledWith('book-secret', ' Sam ');
  expect(getState()).toMatchObject({ phase: 'ready', viewedRoomId: 'book' });
  expect(getToasts().map((toast) => [toast.title, toast.body])).toEqual([[t.privateRooms.enteredAs('Sam 2'), t.privateRooms.enteredAsBody('Sam')]]);
});

it('creating and wiping a private room show and remove it, and refusals answer in words', async () => {
  const { ApiError } = await import('../api/client');
  const mine: Room = { ...film, isCreator: true };
  const { access, getState, t } = await start(identity({ mayCreatePrivateRooms: true }), [lounge]);
  seam.api.createPrivateRoom.mockResolvedValueOnce({ room: mine, link: { url: 'http://x/#room=s' } });
  expect(await access.createPrivateRoom('Film night')).toEqual({ link: 'http://x/#room=s' });
  expect(getState().viewedRoomId).toBe('film');
  seam.api.createPrivateRoom.mockRejectedValueOnce(new ApiError(409, 'private_room_limit', 'no'));
  expect(await access.createPrivateRoom('Six')).toEqual({ error: t.privateRooms.limit });
  seam.api.wipeRoom.mockResolvedValueOnce(undefined);
  expect(await access.wipeRoom('film')).toBeNull();
  expect(getState().rooms.map((r) => r.id)).toEqual(['lounge']);
  expect(getState().viewedRoomId).toBe('lounge');
});

it('a person whose room access was removed sees the room leave and reads why', async () => {
  const { getState, t, toastTitles } = await start(identity(), [lounge, bookClub]);
  const { getToasts } = await import('./toasts');
  seam.live.onEvent!(ended('access_removed'));
  expect(getState().rooms.map((r) => r.id)).toEqual(['lounge']);
  expect(toastTitles()).toEqual([t.privateRooms.endedTitle('Book club')]);
  expect(getToasts()[0]!.body).toBe(t.privateRooms.accessRemovedBody);
});

it('a room guest whose room access was removed reads why on the stage', async () => {
  const { getState, access, t } = await start(identity({ roomGuest: true }), [bookClub]);
  seam.live.onEvent!(ended('access_removed'));
  expect(getState().roomGone).toEqual({ name: 'Book club', reason: 'access_removed' });
  expect(access.roomGoneText(getState().roomGone!)).toEqual({ title: t.privateRooms.endedTitle('Book club'), body: t.privateRooms.accessRemovedBody });
});

it('a removed private room, or a removed ordinary room, leaves with a notice that it was removed', async () => {
  const { getState, t, toastTitles } = await start(identity(), [lounge, bookClub]);
  const { getToasts } = await import('./toasts');
  seam.live.onEvent!({ ...ended('room_removed'), eventId: 'removed-book' });
  expect(toastTitles()).toEqual([t.privateRooms.removedTitle('Book club')]);
  expect(getToasts()[0]!.body).toBe(t.privateRooms.removedBody);
  seam.live.onEvent!({ ...ended('room_removed'), payload: { roomId: 'lounge', reason: 'room_removed' }, eventId: 'removed-lounge' });
  expect(toastTitles()).toEqual([t.privateRooms.removedTitle('Lounge')]);
  expect(getState().rooms).toEqual([]);
  expect(getState().viewedRoomId).toBeNull();
  expect(getState().roomGone).toBeNull();
});

it('a room link whose room access was removed says the person no longer has access and lets the link go', async () => {
  const { ApiError } = await import('../api/client');
  seam.api.openRoomLink.mockRejectedValue(new ApiError(403, 'room_access_blocked', 'no'));
  const { access, getState, t, toastTitles } = await start(identity(), [lounge], '#room=club');
  const { getToasts } = await import('./toasts');
  await vi.waitFor(() => expect(toastTitles()).toEqual([t.privateRooms.linkFailed]));
  expect(getToasts()[0]!.body).toBe(t.privateRooms.blockedLink);
  expect(getState().roomLinkProblem).toBeNull();
  expect(getState().rooms.map((r) => r.id)).toEqual(['lounge']);
  access.retryRoomLink();
  expect(seam.api.openRoomLink).toHaveBeenCalledTimes(1);
});
