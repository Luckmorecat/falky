import { api, ApiError, type Room, type RoomAccessList } from '../api/client';
import { emptyChat } from '../chat/timeline';
import { t } from '../strings';
import {
  acceptVisitor, accessEnded, adoptSession, beginSessionChange, catchUp, currentSessionEpoch, dismissKnock, dropRoomDrafts,
  handleAccountError, loadChat, openReading, reconcileSession, refreshMe, resumeSession, sessionIsChanging, viewRoom, voice,
} from './controller';
import { clearEntryLinks, getEntryLinks, restoreRoomLink, subscribeEntryLinks } from './entryLinks';
import { prefs } from './prefs';
import { getState, setState, type AppState, type RoomGone, type RoomLinkProblem } from './store';
import { showToast } from './toasts';

type LinkResult = { link: string } | { error: string };
export type RoomLinkPreviewResult = { name: string } | { invalid: true } | { problem: RoomLinkProblem };
export type RoomEntryResult = null | { invalid: true } | { error: string };

/**
 * The state once these rooms are out of reach: gone from the list with their
 * chats, drafts and the reply or edit in progress, and the view moved to a
 * room still here.
 */
export function withoutRooms(s: AppState, ids: ReadonlySet<string>): Partial<AppState> {
  const keep = <T>(record: Record<string, T>) => Object.fromEntries(Object.entries(record).filter(([id]) => !ids.has(id)));
  const rooms = s.rooms.filter((r) => !ids.has(r.id));
  const viewedRoomId = s.viewedRoomId !== null && ids.has(s.viewedRoomId) ? (rooms[0]?.id ?? null) : s.viewedRoomId;
  return {
    rooms, chats: keep(s.chats), uploads: keep(s.uploads), viewedRoomId,
    ...(viewedRoomId !== s.viewedRoomId ? { newAfterId: null } : {}),
    ...(s.composing && ids.has(s.composing.roomId) ? { composing: null } : {}),
  };
}

/** The state with a private room this identity can now see, in place if it was already listed. */
export function withRoom(s: AppState, room: Room): Partial<AppState> {
  const known = s.rooms.some((r) => r.id === room.id);
  return {
    rooms: known ? s.rooms.map((r) => (r.id === room.id ? room : r)) : [...s.rooms, room],
    chats: s.chats[room.id] ? s.chats : { ...s.chats, [room.id]: emptyChat() },
    viewedRoomId: s.viewedRoomId ?? room.id,
    roomGone: null,
  };
}

/** What became of a room this identity can no longer see. */
export function roomGoneText(gone: RoomGone): { title: string; body?: string } {
  if (gone.reason === 'wiped') return { title: t.privateRooms.wipedTitle(gone.name), body: t.privateRooms.wipedBody };
  if (gone.reason === 'link_replaced') return { title: t.privateRooms.endedTitle(gone.name), body: t.privateRooms.endedBody };
  if (gone.reason === 'access_removed') return { title: t.privateRooms.endedTitle(gone.name), body: t.privateRooms.accessRemovedBody };
  if (gone.reason === 'room_removed') return { title: t.privateRooms.removedTitle(gone.name), body: t.privateRooms.removedBody };
  return { title: t.privateRooms.lostTitle(gone.name) };
}

const invalidLink = (err: unknown) => err instanceof ApiError && err.code === 'invalid_link';
const blocked = (err: unknown) => err instanceof ApiError && err.code === 'room_access_blocked';

/** A failure that may pass on its own, so the room link is worth trying again. */
function problemOf(err: unknown): RoomLinkProblem {
  const code = err instanceof ApiError ? err.code : 'other';
  return code === 'rate_limited' || code === 'network' ? code : 'other';
}

function privateRoomError(err: unknown): string {
  switch (err instanceof ApiError ? err.code : 'other') {
    case 'invalid_link': return t.privateRooms.invalidLink;
    case 'invalid_name': return t.privateRooms.invalidName;
    case 'private_room_limit': return t.privateRooms.limit;
    case 'private_rooms_not_allowed': return t.privateRooms.notAllowed;
    case 'room_not_found': return t.errors.postRoomGone;
    case 'identity_is_room_creator': return t.privateRooms.creatorKept;
    case 'room_access_not_found': return t.privateRooms.accessGone;
    default: return t.errors[problemOf(err)];
  }
}

/* ---------- Room access, as live events and catch-up report it ---------- */

/** A private room this identity can now see: created here, opened by its room link, or learnt of live. */
export function gainRoom(room: Room): void {
  const known = getState().rooms.some((r) => r.id === room.id);
  setState(withRoom(getState(), room));
  if (!known) void loadChat(room);
}

/**
 * Leaves rooms this identity can no longer see: their view, voice, drafts and
 * knock go with them, and the person is told why about each private room and
 * each removed ordinary room.
 */
export function loseRooms(ids: readonly string[], reason: RoomGone['reason']): void {
  const s = getState();
  const lost = s.rooms.filter((r) => ids.includes(r.id));
  if (!lost.length) return;
  const gone = new Set(lost.map((r) => r.id));
  const v = s.voice;
  if (v.status !== 'idle' && v.roomId !== null && gone.has(v.roomId)) void voice.leave();
  else if (v.joiningRoomId !== null && gone.has(v.joiningRoomId)) voice.cancelJoin();
  if (s.knock && gone.has(s.knock.roomId)) dismissKnock();
  dropRoomDrafts(gone);
  const privateLost = lost.filter((r) => r.private);
  const last = privateLost.at(-1);
  setState({ ...withoutRooms(getState(), gone), ...(s.visitor?.roomGuest && last ? { roomGone: { name: last.name, reason } } : {}) });
  const next = getState().viewedRoomId;
  if (next && next !== s.viewedRoomId) {
    prefs.setViewedRoom(next);
    if (getState().chatOpen) openReading(next);
  }
  // A room guest left with no room reads why on the stage instead.
  if (s.visitor?.roomGuest && !getState().rooms.length) return;
  for (const room of lost.filter((r) => r.private || reason === 'room_removed')) showToast(roomGoneText({ name: room.name, reason }));
}

/* ---------- Room links and access links opened with a session ---------- */

/**
 * The room link being opened with this session, kept from the first try until
 * it opens, proves invalid or is dismissed. A try that fails after the session
 * changed puts it back with the captured links for the next session to open.
 */
let heldRoomLink: { secret: string } | null = null;

subscribeEntryLinks(() => {
  if (getState().phase === 'ready' && !sessionIsChanging()) openEntryLinks();
});

/** Opens a room link, or the access link for a room guest, that came with this session. */
export function openEntryLinks(): void {
  const links = getEntryLinks();
  if (links.room) void openRoomLink(links.room);
  else if (links.guest && getState().visitor?.roomGuest) void openAccessLink(links.guest);
}

/** Gives this identity room access, and shows the room. */
async function openRoomLink(secret: string): Promise<void> {
  clearEntryLinks('room');
  const attempt = { secret };
  heldRoomLink = attempt;
  setState({ roomLinkProblem: null });
  const epoch = currentSessionEpoch();
  try {
    const room = await api.openRoomLink(secret);
    if (heldRoomLink === attempt) heldRoomLink = null;
    if (epoch !== currentSessionEpoch()) return;
    gainRoom(room);
    viewRoom(room.id);
  } catch (err) {
    if (heldRoomLink !== attempt) return;
    if (epoch !== currentSessionEpoch()) {
      heldRoomLink = null;
      restoreRoomLink(secret);
      return;
    }
    if (accessEnded(err)) return;
    if (invalidLink(err) || blocked(err)) {
      heldRoomLink = null;
      showToast({ title: t.privateRooms.linkFailed, body: blocked(err) ? t.privateRooms.blockedLink : t.privateRooms.invalidLink });
    } else setState({ roomLinkProblem: problemOf(err) });
  }
}

/** Tries the held room link again after a failure that may have passed. */
export function retryRoomLink(): void {
  if (heldRoomLink && getState().phase === 'ready' && !sessionIsChanging()) void openRoomLink(heldRoomLink.secret);
}

/** Lets go of a room link that did not open. */
export function dismissRoomLink(): void {
  heldRoomLink = null;
  if (getState().roomLinkProblem) setState({ roomLinkProblem: null });
}

/** A room guest who opens the access link keeps their identity and now sees every room. */
async function openAccessLink(secret: string): Promise<void> {
  clearEntryLinks('guest');
  const epoch = currentSessionEpoch();
  const before = getState().visitor?.name;
  try {
    const self = await api.openAccessLink(secret);
    if (epoch !== currentSessionEpoch()) return;
    acceptVisitor(self);
    showToast({ title: self.name === before ? t.privateRooms.serverAccessTitle : t.privateRooms.serverAccessAs(self.name), body: t.privateRooms.serverAccessBody });
    void catchUp();
  } catch (err) {
    if (epoch !== currentSessionEpoch() || accessEnded(err)) return;
    const code = err instanceof ApiError ? err.code : 'other';
    showToast({ title: code === 'invalid_link' || code === 'rate_limited' || code === 'network' ? t.errors[code] : t.errors.other });
  }
}

/* ---------- Entering by room link ---------- */

/** The name of the captured room link's private room, for the entry screen; the link stays captured whatever the answer. */
export async function previewRoomLink(signal?: AbortSignal): Promise<RoomLinkPreviewResult> {
  const secret = getEntryLinks().room;
  if (!secret) return { invalid: true };
  try {
    return { name: (await api.previewRoomLink(secret, signal)).name };
  } catch (err) {
    return invalidLink(err) ? { invalid: true } : { problem: problemOf(err) };
  }
}

/** Enters as a room guest with the captured room link, which is let go only once in. */
export async function enterRoom(name: string): Promise<RoomEntryResult> {
  const secret = getEntryLinks().room;
  if (!secret) return { invalid: true };
  const epoch = beginSessionChange();
  let entered = false;
  try {
    const entry = await api.enterByRoomLink(secret, name);
    entered = true;
    if (epoch !== currentSessionEpoch()) return null;
    clearEntryLinks('room');
    const resolved = await api.accountSession();
    await adoptSession(resolved, epoch, entry.room.id);
    // Someone else's name never keeps a room guest out: they enter under another.
    if (epoch === currentSessionEpoch() && resolved.visitor.name !== name.trim()) showToast({ title: t.privateRooms.enteredAs(resolved.visitor.name), body: t.privateRooms.enteredAsBody(name.trim()) });
    return null;
  } catch (err) {
    if (epoch !== currentSessionEpoch()) return null;
    if (entered || !(err instanceof ApiError) || err.status === 0 || err.status >= 500 || err.code === 'invalid_response') {
      void reconcileSession().catch(() => {});
    } else resumeSession(epoch);
    return !entered && invalidLink(err) ? { invalid: true } : { error: privateRoomError(err) };
  }
}

/* ---------- The room creator's private rooms ---------- */

/** Creates a private room and shows it; answers its room link, or why it was not created. */
export async function createPrivateRoom(name: string): Promise<LinkResult> {
  if (sessionIsChanging()) return { error: t.errors.other };
  const epoch = currentSessionEpoch();
  try {
    const created = await api.createPrivateRoom(name);
    if (epoch !== currentSessionEpoch()) return { error: t.errors.other };
    gainRoom(created.room);
    viewRoom(created.room.id);
    return { link: created.link.url };
  } catch (err) {
    if (epoch !== currentSessionEpoch() || accessEnded(err)) return { error: t.errors.other };
    // The operator may have withdrawn the permission; the control goes with it.
    if (err instanceof ApiError && err.code === 'private_rooms_not_allowed') void refreshMe();
    return { error: privateRoomError(err) };
  }
}

/** The room link of a private room this identity created. */
export async function roomLink(roomId: string, signal?: AbortSignal): Promise<LinkResult> {
  const epoch = currentSessionEpoch();
  try {
    return { link: (await api.roomLink(roomId, signal)).url };
  } catch (err) {
    handleAccountError(err, epoch);
    return { error: privateRoomError(err) };
  }
}

/** Gives a private room a new room link; room guests lose their room access to it. */
export async function replaceRoomLink(roomId: string): Promise<LinkResult> {
  if (sessionIsChanging()) return { error: t.errors.other };
  const epoch = currentSessionEpoch();
  try {
    return { link: (await api.replaceRoomLink(roomId)).url };
  } catch (err) {
    handleAccountError(err, epoch);
    return { error: privateRoomError(err) };
  }
}

/** Wipes a private room this identity created; answers why not, or null once it is gone. */
export async function wipeRoom(roomId: string): Promise<string | null> {
  if (sessionIsChanging()) return t.errors.other;
  const epoch = currentSessionEpoch();
  try {
    await api.wipeRoom(roomId);
    if (epoch === currentSessionEpoch()) loseRooms([roomId], 'wiped');
    return null;
  } catch (err) {
    if (epoch !== currentSessionEpoch() || accessEnded(err)) return null;
    return privateRoomError(err);
  }
}

/** Who has room access to a private room this identity created, and who is blocked. */
export async function roomAccess(roomId: string, signal?: AbortSignal): Promise<{ list: RoomAccessList } | { error: string }> {
  const epoch = currentSessionEpoch();
  try {
    return { list: await api.roomAccess(roomId, signal) };
  } catch (err) {
    handleAccountError(err, epoch);
    return { error: privateRoomError(err) };
  }
}

/** Ends one identity's room access and blocks it, or allows a blocked one again; answers why not, or null when done. */
export async function changeRoomAccess(roomId: string, visitorId: string, change: 'remove' | 'allow'): Promise<string | null> {
  if (sessionIsChanging()) return t.errors.other;
  const epoch = currentSessionEpoch();
  try {
    await (change === 'remove' ? api.removeRoomAccess(roomId, visitorId) : api.allowRoomAccess(roomId, visitorId));
    return null;
  } catch (err) {
    handleAccountError(err, epoch);
    return privateRoomError(err);
  }
}
