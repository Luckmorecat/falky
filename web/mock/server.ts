import { DeviceFixture } from './device-fixture.ts';
import { AccountFixture, FixtureError } from './account-fixture.ts';
import { randomBytes, randomInt } from 'node:crypto';
import { createServer, type IncomingMessage, type ServerResponse } from 'node:http';
import type { AddressInfo } from 'node:net';
import { WebSocket, WebSocketServer } from 'ws';
import { attachmentLimits, fixtureImage, newAttachmentId, parseMultipart, sniffImage, type StoredAttachment } from './attachments.ts';
import { scenarios, type MockPeer, type MockPrivateRoom, type MockState, type Scenario, type Schema } from './protocol.ts';

const palettes: Schema['PaletteName'][] = ['sky', 'apricot', 'lagoon', 'rose', 'violet', 'amber', 'moss', 'coral', 'indigo', 'plum', 'sunset', 'aurora', 'lime', 'clay', 'ocean', 'ruby'];
const alphabet = '0123456789ABCDEFGHJKMNPQRSTVWXYZ';
const validId = /^[0-7][0-9A-HJKMNP-TV-Z]{25}$/;
function encodeId(value: bigint) {
  let text = '';
  for (let i = 0; i < 26; i++) { text = alphabet[Number(value & 31n)] + text; value >>= 5n; }
  return text;
}
const messageReactions: Schema['MessageReaction'][] = ['up', 'heart', 'laugh', 'wow', 'fire', 'clap'];

function replyOf(m: Schema['Message']): Schema['MessageReply'] {
  const line = m.body.split(/\s+/).filter(Boolean).join(' ');
  return { id: m.id, authorName: m.authorName, deleted: m.deleted, excerpt: m.deleted ? '' : [...line].length > 120 ? [...line].slice(0, 119).join('') + '…' : line };
}

class Refused extends Error {
  constructor(readonly status: number, readonly code: string, message: string) { super(message); }
}
function json(res: ServerResponse, status: number, value: unknown) {
  res.writeHead(status, { 'Content-Type': 'application/json', 'Cache-Control': 'no-store' });
  res.end(JSON.stringify(value));
}
async function rawBody(req: IncomingMessage, limit: number): Promise<Buffer> {
  const chunks: Buffer[] = [];
  let size = 0;
  for await (const chunk of req as AsyncIterable<Buffer>) {
    size += chunk.length;
    if (size > limit) throw new Refused(413, 'attachment_too_large', 'The file is too large');
    chunks.push(chunk);
  }
  return Buffer.concat(chunks);
}
async function body(req: IncomingMessage): Promise<Record<string, unknown>> {
  if (!req.headers['content-type']?.startsWith('application/json')) throw new Refused(400, 'invalid_request', 'JSON body required');
  let raw = '';
  for await (const chunk of req) {
    raw += chunk;
    if (Buffer.byteLength(raw) > 64 * 1024) throw new Refused(400, 'invalid_request', 'Request too large');
  }
  try {
    const value: unknown = JSON.parse(raw);
    if (!value || typeof value !== 'object' || Array.isArray(value)) throw new Error();
    return value as Record<string, unknown>;
  } catch { throw new Refused(400, 'invalid_request', 'Invalid JSON object'); }
}
function scenarioName(value: unknown): Scenario {
  if (!scenarios.includes(value as Scenario)) throw new Refused(400, 'invalid_request', 'Unknown scenario');
  return value as Scenario;
}

/** Process-memory fixtures, isolated even when browsers share cookies across ports. */
export async function startMockServer(options: { port?: number; scenario?: string } = {}) {
  const instanceId = randomBytes(8).toString('hex');
  const cookieName = `falky_mock_${instanceId}`;
  let token = randomBytes(24).toString('hex');
  let sequence = BigInt('0x' + randomBytes(10).toString('hex'));
  const id = () => encodeId((BigInt(Date.now()) << 80n) + sequence++);
  const roomIds = [id(), id(), id()];
  const colours = new Map<string, Schema['VisitorColour']>();
  function assignColour(visitorId: string): Schema['VisitorColour'] {
    const existing = colours.get(visitorId);
    if (existing) return existing;
    const unused = palettes.filter((palette) => ![...colours.values()].some((c) => c.palette === palette));
    const connected = new Set(Object.values(state.peers).flat().map((peer) => peer.visitorId));
    if (state.visitor && sockets.clients.size) connected.add(state.visitor.id);
    const uses = palettes.map((palette) => [...connected].filter((id) => colours.get(id)?.palette === palette).length);
    const minimum = Math.min(...uses);
    const choices = unused.length ? unused : palettes.filter((_, i) => uses[i] === minimum);
    const colour = { visitorId, palette: choices[randomInt(choices.length)]!, revision: 1 };
    colours.set(visitorId, colour);
    return colour;
  }
  function visitor(name: string): Schema['Visitor'] {
    const visitorId = id();
    return { id: visitorId, name, nameTaken: false, colour: assignColour(visitorId) };
  }
  const messages = new Map<string, Schema['Message'][]>();
  const attachments = new Map<string, StoredAttachment>();
  function storeAttachment(roomId: string, ownerId: string, filename: string, data: Buffer, availability: Schema['Attachment']['availability']): Schema['Attachment'] {
    const sniffed = sniffImage(data);
    const attachmentId = newAttachmentId();
    const meta: Schema['Attachment'] = {
      id: attachmentId, filename, contentType: sniffed?.contentType ?? 'application/octet-stream', size: data.length,
      inline: !!sniffed && sniffed.contentType !== 'image/gif', width: sniffed?.width ?? 0, height: sniffed?.height ?? 0, availability,
      contentUrl: `/api/attachments/${attachmentId}/content`,
      ...(availability === 'ready' ? { expiresAt: new Date(Date.now() + attachmentLimits.draftTtlSeconds * 1000).toISOString() } : {}),
    };
    attachments.set(attachmentId, { meta, roomId, ownerId, data });
    return meta;
  }
  /** Generated pictures posted by someone else, as fixtures and the message action post them. */
  function fixtureAttachments(roomId: string, ownerId: string, count: number, seed: number): Schema['Attachment'][] {
    const sizes = [[1600, 1200], [1080, 1440], [1400, 1400], [2400, 1000], [1200, 900], [900, 1600]];
    return Array.from({ length: count }, (_, i) => {
      const [w, h] = sizes[(seed + i) % sizes.length]!;
      return storeAttachment(roomId, ownerId, `photo-${seed + i}.svg`, fixtureImage(seed + i, w!, h!), 'posted');
    });
  }
  const state: MockState = {
    instanceId, generation: 1, revision: 1, scenario: scenarioName(options.scenario ?? 'populated'), scenarios,
    visitor: null, voiceConnections: {},
    rooms: roomIds.map((roomId, i) => ({ id: roomId, name: ['Lounge', 'Games', 'Quiet'][i]!, occupancy: [] })),
    privateRooms: [], peers: {}, faults: { send: 'none', colourSave: 'none', colourDelayMs: 0, colourResponseDelayMs: 0, delayMs: 0, liveDisconnected: false, roomFull: null, micDenied: false, shareFailure: false, voiceReconnecting: false },
    accessLink: '/#k=mock-access-link',
  };
  if (state.scenario === 'entry') state.visitor = null;
  const samId = id();
  const robinId = id();
  const joId = id();
  const sam = { connectionId: samId + '.' + id(), visitorId: samId, name: 'Sam', muted: false, deafened: false, sharing: state.scenario === 'remote-share' };
  state.peers[roomIds[0]!] = [sam, { connectionId: robinId + '.' + id(), visitorId: robinId, name: 'Robin', muted: true, deafened: false, sharing: false }];
  state.rooms[0]!.occupancy = state.peers[roomIds[0]!]!.map(({ connectionId, visitorId, name }) => ({ connectionId, visitorId, name }));
  let conflictName: string | null = null;
  let accessSecret = 'mock-access-link';
  const requests = new Map<string, Schema['Message']>();
  const knocks = new Map<string, number>();
  const savedPreferences = new Map<string, Schema['Preferences']>();
  const sockets = new WebSocketServer({ noServer: true, maxPayload: 32 * 1024 });
  const privateSockets = new Map<WebSocket, string>();
  const socketIdentity = (socket: WebSocket) => accounts.sessions.get(privateSockets.get(socket) ?? '')?.visitor;
  /** The connections of these identities only. */
  const toIdentities = (identityIds: Iterable<string>) => {
    const ids = new Set(identityIds);
    return (socket: WebSocket) => ids.has(socketIdentity(socket)?.id ?? '');
  };
  /** Events about a room reach only those who may see it; `reaches` narrows who else an event is for. */
  function publish(type: Schema['EventType'], payload: Schema['Event']['payload'], roomId?: string, reaches?: (socket: WebSocket) => boolean) {
    const event: Schema['Event'] = { v: 1, type, eventId: id(), payload, timestamp: new Date().toISOString(), ...(roomId ? { roomId } : {}) };
    for (const socket of sockets.clients) {
      if (roomId) {
        const viewer = socketIdentity(socket);
        if (!viewer || !sees(viewer, roomId)) continue;
      }
      if (reaches && !reaches(socket)) continue;
      if (socket.bufferedAmount > 1024 * 1024) socket.close(4000, 'Event queue full');
      else if (socket.readyState === WebSocket.OPEN) socket.send(JSON.stringify(event));
    }
  }
  function changeColour(visitorId: string, palette: unknown): Schema['VisitorColour'] {
    if (!palettes.includes(palette as Schema['PaletteName'])) throw new Refused(400, 'invalid_palette', 'Unknown palette');
    const current = colours.get(visitorId)!;
    const colour = { visitorId, palette: palette as Schema['PaletteName'], revision: current.revision + 1 };
    colours.set(visitorId, colour);
    if (state.visitor?.id === visitorId) state.visitor.colour = colour;
    publish('visitor.colour.changed', colour, undefined, (socket) => {
      const viewer = socketIdentity(socket);
      return !!viewer && seeEachOther(viewer.id, visitorId);
    });
    return colour;
  }
  function occupancy() {
    for (const room of state.rooms) {
      const next = (state.peers[room.id] ?? []).map(({ connectionId, visitorId, name }) => ({ connectionId, visitorId, name }));
      for (const [connectionId, roomId] of Object.entries(state.voiceConnections)) {
        const identity = sessionIdentity(connectionIdentity(connectionId));
        if (roomId === room.id && identity) next.push({ connectionId, visitorId: identity.id, name: identity.name });
      }
      if (JSON.stringify(next) !== JSON.stringify(room.occupancy)) {
        room.occupancy = next;
        publish('occupancy.changed', { roomId: room.id, occupancy: next }, room.id);
      }
    }
  }
  function requestToken(req: IncomingMessage) { return req.headers.cookie?.split(';').map((part) => part.trim()).find((part) => part.startsWith(cookieName + '='))?.slice(cookieName.length + 1) ?? ''; }
  const accounts = new AccountFixture({ id, visitor, name, token: requestToken,
    issue: (res, next, existingToken) => {
      token = existingToken ?? randomBytes(24).toString('hex'); state.visitor = next; state.voiceConnections = {};
      if (next && !next.roomGuest) roomGuestIds.delete(next.id);
      for (const socket of sockets.clients) socket.close(4000, 'Session changed');
      occupancy(); setCookie(res); state.revision++; return token;
    },
  });
  const devices = new DeviceFixture({ id, accounts, cookieName: `falky_mock_signin_${instanceId}`, token: requestToken,
    publish(issuer, request) {
      const event: Schema['Event'] = { v: 1, eventId: id(), timestamp: new Date().toISOString(), type: 'account.signin.requested', payload: request };
      for (const [socket, owner] of privateSockets) if (owner === issuer && socket.readyState === WebSocket.OPEN) socket.send(JSON.stringify(event));
    },
  });
  function authenticated(req: IncomingMessage) {
    const session = accounts.resolve(req);
    if (session) state.visitor = session.visitor;
    return !!session;
  }
  function setCookie(res: ServerResponse) { res.setHeader('Set-Cookie', `${cookieName}=${token}; Path=/; HttpOnly; SameSite=Strict`); }
  function cleanName(input: unknown) {
    if (input === undefined) throw new Refused(400, 'invalid_name', 'A name is required');
    if (typeof input !== 'string') throw new Refused(400, 'invalid_request', 'Name must be a string');
    const trimmed = input.trim();
    if (!trimmed || [...trimmed].length > 32 || /[\p{Cc}\p{Cf}]/u.test(trimmed)) throw new Refused(400, 'invalid_name', 'Name must have 1–32 characters and no controls');
    return trimmed;
  }
  /** Room guests' names give way to anyone with server access, but a room guest takes no name someone holds. */
  function nameHeld(name: string, self = state.visitor?.id, byRoomGuests = false) {
    return conflictName === name.toLowerCase() || Object.values(state.peers).flat().some((peer) => peer.visitorId !== self && (byRoomGuests || !roomGuestIds.has(peer.visitorId)) && peer.name.trim().toLowerCase() === name.toLowerCase());
  }
  function name(input: unknown) {
    const trimmed = cleanName(input);
    if (nameHeld(trimmed)) throw new Refused(409, 'name_taken', 'That name is held by another visitor');
    return trimmed;
  }
  /** A held name is not refused here: the identity receives the next free one, as the server gives it. */
  function freeName(wanted: string, self: string, byRoomGuests: boolean) {
    for (let n = 2; nameHeld(wanted, self, byRoomGuests) && n <= 99; n++) {
      const candidate = `${[...wanted].slice(0, 32 - String(n).length - 1).join('').trim()} ${n}`;
      if (!nameHeld(candidate, self, byRoomGuests)) return candidate;
    }
    return wanted;
  }

  // Private rooms. A room guest is an identity with room access only; its sessions are guest sessions.
  const roomGuestIds = new Set<string>();
  const roomLink = (secret: string) => `${publicOrigin}/#room=${secret}`;
  const findPrivateRoom = (roomId: string) => state.privateRooms.find((room) => room.roomId === roomId);
  const roomOf = (privateRoom: MockPrivateRoom) => state.rooms.find((room) => room.id === privateRoom.roomId)!;
  /** Voice connection IDs begin with the identity's ID. */
  const connectionIdentity = (connectionId: string) => connectionId.split('.')[0]!;
  const roomSecret = () => randomBytes(12).toString('base64url');
  const privateRoomIdleMs = 30 * 86400_000;
  const restoreDays = 7;
  /** Removed rooms, most recently removed first; a private room keeps its room link and room access until restored or wiped. */
  interface MockRemovedRoom { room: Schema['Room']; privateRoom?: MockPrivateRoom; removedAt: string; wipesAt: string }
  let removedRooms: MockRemovedRoom[] = [];
  /** Names of identities no session or account holds, such as seeded room guests. */
  const identityNames = new Map<string, string>();
  function identityName(identityId: string) {
    return accounts.accountVisitor(identityId)?.name ?? sessionIdentity(identityId)?.name ?? identityNames.get(identityId)
      ?? Object.values(state.peers).flat().find((peer) => peer.visitorId === identityId)?.name ?? 'Guest';
  }
  const identityKind = (identityId: string): Schema['IdentityKind'] => accounts.accountVisitor(identityId) ? 'account' : roomGuestIds.has(identityId) ? 'room_guest' : 'guest';
  /** Whether this identity has room access to any private room, removed ones included, as they still hold it until wiped. */
  const holdsRoomAccess = (identityId: string) => state.privateRooms.some((room) => room.access.includes(identityId)) ||
    removedRooms.some((removed) => removed.privateRoom?.access.includes(identityId));
  function sessionIdentity(identityId: string) {
    for (const session of accounts.sessions.values()) if (session.visitor.id === identityId) return session.visitor;
    return state.visitor?.id === identityId ? state.visitor : undefined;
  }
  function sees(viewer: Schema['Visitor'], roomId: string) {
    if (!state.rooms.some((room) => room.id === roomId)) return false;
    const room = findPrivateRoom(roomId);
    return room ? room.access.includes(viewer.id) : !viewer.roomGuest;
  }
  /** Those with server access see each other; a room guest and anyone else see each other while both have room access to one private room. */
  function seeEachOther(one: string, other: string) {
    if (one === other || (!roomGuestIds.has(one) && !roomGuestIds.has(other))) return true;
    return state.privateRooms.some((room) => room.access.includes(one) && room.access.includes(other));
  }
  function roomFor(viewer: Schema['Visitor'], room: Schema['Room']): Schema['Room'] {
    const privateRoom = findPrivateRoom(room.id);
    return privateRoom ? { ...room, isCreator: privateRoom.creatorId === viewer.id } : room;
  }
  function addPrivateRoom(roomName: string, creatorId: string, secret = roomSecret()): MockPrivateRoom {
    const room: Schema['Room'] = { id: id(), name: roomName, occupancy: [], private: true, wipesAt: new Date(Date.now() + privateRoomIdleMs).toISOString() };
    const privateRoom: MockPrivateRoom = { roomId: room.id, creatorId, secret, link: roomLink(secret), access: [creatorId], createdAt: new Date().toISOString(), grantedAt: {}, blocked: [] };
    state.rooms.push(room);
    state.privateRooms.push(privateRoom);
    messages.set(room.id, []);
    return privateRoom;
  }
  function gainRoom(identityId: string, privateRoom: MockPrivateRoom) {
    if (privateRoom.access.includes(identityId)) return;
    privateRoom.access.push(identityId);
    privateRoom.grantedAt[identityId] = new Date().toISOString();
    privateRoom.blocked = privateRoom.blocked.filter((entry) => entry.visitorId !== identityId);
    const identity = sessionIdentity(identityId);
    if (identity) publish('room.access.gained', roomFor(identity, roomOf(privateRoom)), undefined, toIdentities([identityId]));
  }
  /** Ends voice in the room for identities that lost room access to it. */
  function fenceVoice(roomId: string, identityIds: readonly string[]) {
    for (const [connectionId, room] of Object.entries(state.voiceConnections)) {
      if (room === roomId && identityIds.includes(connectionIdentity(connectionId))) delete state.voiceConnections[connectionId];
    }
    occupancy();
  }
  function closeSockets(identityIds: Iterable<string>, code: number, reason: string) {
    const reached = toIdentities(identityIds);
    for (const socket of sockets.clients) if (reached(socket)) socket.close(code, reason);
  }
  function replaceRoomLink(privateRoom: MockPrivateRoom) {
    privateRoom.secret = roomSecret();
    privateRoom.link = roomLink(privateRoom.secret);
    const ended = privateRoom.access.filter((identityId) => roomGuestIds.has(identityId));
    privateRoom.access = privateRoom.access.filter((identityId) => !ended.includes(identityId));
    publish('room.access.ended', { roomId: privateRoom.roomId, reason: 'link_replaced' }, undefined, toIdentities(ended));
    fenceVoice(privateRoom.roomId, ended);
    state.revision++;
  }
  /** Removes the room and all it held; room guests left with nothing are removed and their connections closed with 4001. */
  function wipeRoom(privateRoom: MockPrivateRoom) {
    const roomId = privateRoom.roomId;
    const holders = privateRoom.access;
    const authors = new Set((messages.get(roomId) ?? []).map((message) => message.authorId));
    state.rooms = state.rooms.filter((room) => room.id !== roomId);
    state.privateRooms = state.privateRooms.filter((room) => room !== privateRoom);
    messages.delete(roomId);
    for (const [attachmentId, stored] of attachments) if (stored.roomId === roomId) attachments.delete(attachmentId);
    delete state.peers[roomId];
    if (state.faults.roomFull === roomId) state.faults.roomFull = null;
    const removed = new Set([...roomGuestIds].filter((identityId) => (holders.includes(identityId) || authors.has(identityId)) &&
      !holdsRoomAccess(identityId) &&
      ![...messages.values()].some((history) => history.some((message) => message.authorId === identityId))));
    publish('room.access.ended', { roomId, reason: 'wiped' }, undefined, toIdentities(holders));
    closeSockets(removed, 4001, 'Room access ended');
    for (const [sessionToken, session] of accounts.sessions) if (removed.has(session.visitor.id)) accounts.sessions.delete(sessionToken);
    for (const identityId of removed) roomGuestIds.delete(identityId);
    for (const [connectionId, room] of Object.entries(state.voiceConnections)) if (room === roomId) delete state.voiceConnections[connectionId];
    occupancy();
    state.revision++;
  }
  /** The private room, if this identity is its room creator. */
  function creatorsRoom(roomId: string, identityId: string) {
    const privateRoom = findPrivateRoom(roomId);
    if (!privateRoom || privateRoom.creatorId !== identityId) throw new Refused(403, 'not_room_creator', 'Only the room creator may do this');
    return privateRoom;
  }
  function linkedRoom(secret: unknown) {
    const privateRoom = typeof secret === 'string' && secret ? state.privateRooms.find((room) => room.secret === secret) : undefined;
    if (!privateRoom) throw new Refused(403, 'invalid_link', 'The room link is invalid');
    return privateRoom;
  }
  /**
   * Replaces the access link. Guests with room access carry on as room guests;
   * other guests lose the session, and so do accounts unless they keep theirs,
   * as when an admin replaces the link.
   */
  function replaceAccessLink(accountsKeep: boolean) {
    const kept = new Set<string>();
    const refreshed = new Set<string>();
    for (const [sessionToken, session] of accounts.sessions) {
      const self = session.visitor;
      if (accountsKeep && session.kind === 'account') { kept.add(sessionToken); continue; }
      if (session.kind !== 'guest' || !(self.roomGuest || holdsRoomAccess(self.id))) continue;
      kept.add(sessionToken);
      if (!self.roomGuest) refreshed.add(self.id);
      self.roomGuest = true;
      roomGuestIds.add(self.id);
    }
    const keptIds = new Set([...kept].map((sessionToken) => accounts.sessions.get(sessionToken)!.visitor.id));
    closeSockets(refreshed, 1001, 'Identity changed; reconnect');
    const revoked = (socket: WebSocket) => !kept.has(privateSockets.get(socket) ?? '');
    publish('access.revoked', { reason: 'link_replaced' }, undefined, revoked);
    for (const socket of sockets.clients) if (revoked(socket)) socket.close(4001, 'Access revoked');
    for (const sessionToken of [...accounts.sessions.keys()]) if (!kept.has(sessionToken)) accounts.sessions.delete(sessionToken);
    if (!accountsKeep || !kept.has(token)) {
      state.visitor = null;
      token = randomBytes(24).toString('hex');
    }
    state.voiceConnections = Object.fromEntries(Object.entries(state.voiceConnections).filter(([connectionId, roomId]) => {
      const identityId = connectionIdentity(connectionId);
      return keptIds.has(identityId) && (!roomGuestIds.has(identityId) || !!findPrivateRoom(roomId));
    }));
    accessSecret = `mock-access-${state.generation}-${state.revision}`;
    state.accessLink = `${publicOrigin}/#k=${accessSecret}`;
    requests.clear();
    occupancy();
  }
  /** Who has room access and who is blocked, as both the room creator and an overseer see them. */
  function accessList(privateRoom: MockPrivateRoom): Schema['RoomAccessList'] {
    return {
      access: privateRoom.access.map((visitorId) => ({ visitorId, name: identityName(visitorId), kind: identityKind(visitorId),
        grantedAt: privateRoom.grantedAt[visitorId] ?? privateRoom.createdAt, roomCreator: visitorId === privateRoom.creatorId })),
      blocked: privateRoom.blocked.map(({ visitorId, at }) => ({ visitorId, name: identityName(visitorId), kind: identityKind(visitorId), blockedAt: at })),
    };
  }
  /** Ends one identity's room access and blocks it, so the room link no longer lets it in. Removing a blocked identity again changes nothing. */
  function removeRoomAccess(privateRoom: MockPrivateRoom, visitorId: string) {
    if (visitorId === privateRoom.creatorId) throw new Refused(409, 'identity_is_room_creator', 'The room creator keeps room access');
    const blocked = privateRoom.blocked.some((entry) => entry.visitorId === visitorId);
    if (!privateRoom.access.includes(visitorId)) {
      if (blocked) return;
      throw new Refused(404, 'room_access_not_found', 'This identity has no room access to this room');
    }
    privateRoom.access = privateRoom.access.filter((identityId) => identityId !== visitorId);
    delete privateRoom.grantedAt[visitorId];
    if (!blocked) privateRoom.blocked.push({ visitorId, at: new Date().toISOString() });
    publish('room.access.ended', { roomId: privateRoom.roomId, reason: 'access_removed' }, undefined, toIdentities([visitorId]));
    fenceVoice(privateRoom.roomId, [visitorId]);
    state.revision++;
  }
  function allowRoomAccess(privateRoom: MockPrivateRoom, visitorId: string) {
    privateRoom.blocked = privateRoom.blocked.filter((entry) => entry.visitorId !== visitorId);
    state.revision++;
  }
  /**
   * Removes a room until it is restored or wiped: it leaves everyone's room
   * list, its voice ends, and its name is free; its messages are kept.
   */
  function removeRoom(room: Schema['Room']) {
    const privateRoom = findPrivateRoom(room.id);
    const reached = privateRoom ? toIdentities(privateRoom.access) : (socket: WebSocket) => { const viewer = socketIdentity(socket); return !!viewer && !viewer.roomGuest; };
    state.rooms = state.rooms.filter((candidate) => candidate !== room);
    if (privateRoom) state.privateRooms = state.privateRooms.filter((candidate) => candidate !== privateRoom);
    const removedAt = new Date();
    removedRooms.unshift({ room, ...(privateRoom ? { privateRoom } : {}), removedAt: removedAt.toISOString(), wipesAt: new Date(removedAt.getTime() + restoreDays * 86400_000).toISOString() });
    delete state.peers[room.id];
    if (state.faults.roomFull === room.id) state.faults.roomFull = null;
    publish('room.access.ended', { roomId: room.id, reason: 'room_removed' }, undefined, reached);
    for (const [connectionId, roomId] of Object.entries(state.voiceConnections)) if (roomId === room.id) delete state.voiceConnections[connectionId];
    occupancy();
    state.revision++;
  }
  /** Brings a removed room back as it was; a private room's unused clock starts again. */
  function restoreRoom(removed: MockRemovedRoom) {
    removedRooms = removedRooms.filter((candidate) => candidate !== removed);
    const { room, privateRoom } = removed;
    if (privateRoom) room.wipesAt = new Date(Date.now() + privateRoomIdleMs).toISOString();
    room.occupancy = [];
    state.rooms.push(room);
    if (privateRoom) state.privateRooms.push(privateRoom);
    for (const socket of sockets.clients) {
      const viewer = socketIdentity(socket);
      if (viewer && sees(viewer, room.id) && socket.readyState === WebSocket.OPEN) {
        socket.send(JSON.stringify({ v: 1, type: 'room.access.gained', eventId: id(), payload: roomFor(viewer, room), timestamp: new Date().toISOString() } satisfies Schema['Event']));
      }
    }
    state.revision++;
  }
  function removedRoom(roomId: string, wantPrivate: boolean) {
    const removed = removedRooms.find((candidate) => candidate.room.id === roomId && !!candidate.privateRoom === wantPrivate);
    if (!removed) throw new Refused(404, 'room_not_found', 'No such removed room');
    return removed;
  }
  const creatorOf = (privateRoom: MockPrivateRoom): Schema['RoomCreator'] => ({ visitorId: privateRoom.creatorId, name: identityName(privateRoom.creatorId) });
  function lastUsedAt(room: Schema['Room']) {
    return new Date(new Date(room.wipesAt!).getTime() - privateRoomIdleMs).toISOString();
  }
  /** The overseer API: who has room access to every private room, and the same changes its room creator can make. */
  function overseerRoute(path: string, req: IncomingMessage, res: ServerResponse) {
    const session = accounts.requireOverseer(req);
    const method = req.method;
    const done = () => { res.writeHead(204).end(); };
    if (path === '/api/admin/private-rooms' && method === 'GET') {
      return json(res, 200, { rooms: state.privateRooms.map((privateRoom) => {
        const room = roomOf(privateRoom);
        return { id: room.id, name: room.name, creator: creatorOf(privateRoom), lastUsedAt: lastUsedAt(room), wipesAt: room.wipesAt!, ...accessList(privateRoom) };
      }) } satisfies Schema['AdminPrivateRoomList']);
    }
    if (path === '/api/admin/removed-private-rooms' && method === 'GET') {
      return json(res, 200, { restoreDays, rooms: removedRooms.filter((removed) => removed.privateRoom).map(({ room, privateRoom, removedAt, wipesAt }) =>
        ({ id: room.id, name: room.name, creator: creatorOf(privateRoom!), removedAt, wipesAt })) } satisfies Schema['AdminRemovedPrivateRoomList']);
    }
    const restore = /^\/api\/admin\/removed-private-rooms\/([^/]+)\/restore$/.exec(path);
    if (restore && method === 'POST') { restoreRoom(removedRoom(decodeURIComponent(restore[1]!), true)); return done(); }
    const route = /^\/api\/admin\/private-rooms\/([^/]+)(?:\/(link|access|blocked)(?:\/([^/]+))?)?$/.exec(path);
    const privateRoom = route ? findPrivateRoom(decodeURIComponent(route[1]!)) : undefined;
    if (!route || !privateRoom) throw new Refused(404, route ? 'room_not_found' : 'not_found', 'No such private room');
    const [, , part, target] = route;
    const visitorId = target === undefined ? undefined : decodeURIComponent(target);
    if (!part && method === 'DELETE') { removeRoom(roomOf(privateRoom)); return done(); }
    if (part === 'link' && (method === 'GET' || method === 'POST')) {
      if (method === 'POST') replaceRoomLink(privateRoom);
      return json(res, 200, { url: privateRoom.link } satisfies Schema['RoomLink']);
    }
    if (part === 'access' && !visitorId && method === 'POST') {
      gainRoom(session.visitor.id, privateRoom);
      state.revision++;
      return json(res, 200, roomFor(session.visitor, roomOf(privateRoom)));
    }
    if (part === 'access' && visitorId && method === 'DELETE') { removeRoomAccess(privateRoom, visitorId); return done(); }
    if (part === 'blocked' && visitorId && method === 'DELETE') { allowRoomAccess(privateRoom, visitorId); return done(); }
    throw new Refused(404, 'not_found', 'No such mock route');
  }
  function ordinaryRoomNamed(roomName: string, except?: string) {
    return state.rooms.some((room) => room.id !== except && !findPrivateRoom(room.id) && room.name.toLowerCase() === roomName.toLowerCase());
  }
  /** The admin API: the fixture guards it, as the server does, before any route is matched. */
  function adminRoute(path: string, req: IncomingMessage, res: ServerResponse, input: Record<string, unknown>) {
    if (/^\/api\/admin\/(?:removed-)?private-rooms(?:\/|$)/.test(path)) return overseerRoute(path, req, res);
    accounts.requireAdmin(req);
    const method = req.method;
    if (path === '/api/admin/rooms' && method === 'POST') {
      const roomName = cleanName(input.name);
      if (ordinaryRoomNamed(roomName)) throw new Refused(409, 'name_taken', 'Another room has this name');
      const room: Schema['Room'] = { id: id(), name: roomName, occupancy: [] };
      state.rooms.push(room);
      messages.set(room.id, []);
      publish('room.changed', { id: room.id, name: room.name }, room.id);
      state.revision++;
      return json(res, 201, { id: room.id, name: room.name } satisfies Schema['AdminRoom']);
    }
    const rename = /^\/api\/admin\/rooms\/([^/]+)$/.exec(path);
    if (rename && method === 'PATCH') {
      const room = state.rooms.find((candidate) => candidate.id === decodeURIComponent(rename[1]!) && !findPrivateRoom(candidate.id));
      if (!room) throw new Refused(404, 'room_not_found', 'No such room');
      const roomName = cleanName(input.name);
      if (ordinaryRoomNamed(roomName, room.id)) throw new Refused(409, 'name_taken', 'Another room has this name');
      room.name = roomName;
      publish('room.changed', { id: room.id, name: room.name }, room.id);
      state.revision++;
      return json(res, 200, { id: room.id, name: room.name } satisfies Schema['AdminRoom']);
    }
    if (rename && method === 'DELETE') {
      const room = state.rooms.find((candidate) => candidate.id === decodeURIComponent(rename[1]!) && !findPrivateRoom(candidate.id));
      if (!room) throw new Refused(404, 'room_not_found', 'No such room');
      removeRoom(room);
      res.writeHead(204).end();
      return;
    }
    if (path === '/api/admin/removed-rooms' && method === 'GET') {
      return json(res, 200, { restoreDays, rooms: removedRooms.filter((removed) => !removed.privateRoom).map(({ room, removedAt, wipesAt }) =>
        ({ id: room.id, name: room.name, removedAt, wipesAt })) } satisfies Schema['AdminRemovedRoomList']);
    }
    const restore = /^\/api\/admin\/removed-rooms\/([^/]+)\/restore$/.exec(path);
    if (restore && method === 'POST') {
      const removed = removedRoom(decodeURIComponent(restore[1]!), false);
      const roomName = input.name === undefined ? removed.room.name : cleanName(input.name);
      if (ordinaryRoomNamed(roomName)) throw new Refused(409, 'name_taken', 'Another room has this name');
      removed.room.name = roomName;
      restoreRoom(removed);
      return json(res, 200, { id: removed.room.id, name: removed.room.name } satisfies Schema['AdminRoom']);
    }
    if (path === '/api/admin/link' && method === 'GET') return json(res, 200, { link: `${publicOrigin}/#k=${accessSecret}` } satisfies Schema['AdminAccessLink']);
    if (path === '/api/admin/link/rotate' && method === 'POST') {
      replaceAccessLink(true);
      state.revision++;
      return json(res, 200, { link: `${publicOrigin}/#k=${accessSecret}` } satisfies Schema['AdminAccessLink']);
    }
    if (path === '/api/admin/invitations' && method === 'GET') return json(res, 200, { invitations: accounts.adminInvitations() } satisfies Schema['AdminInvitationList']);
    if (path === '/api/admin/invitations' && method === 'POST') return json(res, 201, accounts.createInvitation(publicOrigin) satisfies Schema['AdminNewInvitation']);
    const invitation = /^\/api\/admin\/invitations\/([^/]+)$/.exec(path);
    if (invitation && method === 'DELETE') { accounts.revokeInvitation(decodeURIComponent(invitation[1]!)); res.writeHead(204).end(); return; }
    if (path === '/api/admin/accounts' && method === 'GET') return json(res, 200, { accounts: accounts.adminAccounts() } satisfies Schema['AdminAccountList']);
    const account = /^\/api\/admin\/accounts\/([^/]+)\/(disable|private-rooms)$/.exec(path);
    if (account && account[2] === 'disable' && method === 'POST') {
      const disabled = accounts.disableAccount(decodeURIComponent(account[1]!));
      closeSockets([disabled], 4001, 'Account disabled');
      state.voiceConnections = Object.fromEntries(Object.entries(state.voiceConnections).filter(([connectionId]) => connectionIdentity(connectionId) !== disabled));
      occupancy();
      state.revision++;
      res.writeHead(204).end();
      return;
    }
    if (account && account[2] === 'private-rooms' && (method === 'PUT' || method === 'DELETE')) {
      accounts.allowPrivateRooms(decodeURIComponent(account[1]!), method === 'PUT');
      state.revision++;
      res.writeHead(204).end();
      return;
    }
    throw new Refused(404, 'not_found', 'No such mock route');
  }
  /** Alex is an admin beside Robin, Olena is an overseer, Sam's account is not an admin, and Kim's is disabled; Alex has a private room of their own. */
  function seedAdmin(self: Schema['Visitor']) {
    self.mayCreatePrivateRooms = true;
    const hideout = addPrivateRoom('Hideout', self.id, 'mock-admin-room-link');
    hideout.access = [self.id];
    accounts.seedAccount(null, { id: robinId, name: 'Robin', nameTaken: false, colour: assignColour(robinId) }, { admin: true });
    accounts.seedAccount(null, visitor('Olena'), { overseer: true });
    accounts.seedAccount(null, { id: samId, name: 'Sam', nameTaken: false, colour: assignColour(samId) });
    const kim = visitor('Kim');
    kim.mayCreatePrivateRooms = true;
    accounts.seedAccount(null, kim, { disabled: true });
    const day = 86400_000;
    accounts.createInvitation(publicOrigin, Date.now() - day, 'mock-admin-invitation');
    accounts.redeemInvitation(accounts.createInvitation(publicOrigin, Date.now() - 3 * day, 'mock-admin-invitation-used').id, { at: new Date(Date.now() - 2 * day).toISOString(), accountId: samId, accountName: 'Sam', ip: '203.0.113.42', location: { countryCode: 'UA', city: 'Kyiv' } });
    accounts.revokeInvitationNow(accounts.createInvitation(publicOrigin, Date.now() - 5 * day, 'mock-admin-invitation-revoked').id);
  }
  for (const room of state.rooms) messages.set(room.id, []);
  // The same two people throughout, as in a real room; their IDs are the ones they hold in voice.
  const historyAuthors = state.peers[roomIds[0]!]!;
  for (let i = 1; i <= 125; i++) {
    const author = historyAuthors[i % 2]!;
    messages.get(roomIds[0]!)!.push({ id: id(), roomId: roomIds[0]!, authorId: author.visitorId, authorName: author.name, deleted: false, reactions: [],
      body: i === 125 ? 'Welcome back! Try sending a message or joining voice.' : `Lounge history ${i}`,
      attachments: i === 118 ? fixtureAttachments(roomIds[0]!, author.visitorId, 1, 1)
        : i === 121 ? fixtureAttachments(roomIds[0]!, author.visitorId, 2, 3)
          : i === 123 ? fixtureAttachments(roomIds[0]!, author.visitorId, 3, 7)
            : i === 124 ? fixtureAttachments(roomIds[0]!, author.visitorId, 4, 11) : [],
      createdAt: new Date().toISOString() });
    // Pictures alone need no words.
    if (i === 124) messages.get(roomIds[0]!)!.at(-1)!.body = '';
  }
  const fixtureMessages = structuredClone(messages);
  const fixtureAttachmentIds = new Set(attachments.keys());
  const fixturePeers = structuredClone(state.peers);
  let publicOrigin = '';
  let bootstrapVisitor: Schema['Visitor'] | null = null;
  function seed(scenario: Scenario) {
    state.scenario = scenario;
    colours.clear();
    for (const history of fixtureMessages.values()) for (const message of history) assignColour(message.authorId);
    state.visitor = ['entry', 'signed-out', 'room-link'].includes(scenario) ? null : visitor('Alex');
    bootstrapVisitor = state.visitor;
    state.voiceConnections = {};
    state.peers = scenario === 'quiet' ? {} : structuredClone(fixturePeers);
    for (const peers of Object.values(state.peers)) for (const peer of peers) peer.sharing = scenario === 'remote-share' && peer.name === 'Sam';
    if (scenario === 'same-person' && state.visitor) {
      const self = state.visitor;
      state.peers[roomIds[0]!] = [
        { connectionId: self.id + '.' + id(), visitorId: self.id, name: self.name, muted: false, deafened: false, sharing: true, camera: true },
        { connectionId: self.id + '.' + id(), visitorId: self.id, name: self.name, muted: true, deafened: false, sharing: false, camera: false },
      ];
    }
    messages.clear();
    for (const [roomId, history] of fixtureMessages) messages.set(roomId, scenario === 'quiet' ? [] : structuredClone(history));
    state.rooms = [...state.rooms, ...removedRooms.map((removed) => removed.room)].filter((room) => roomIds.includes(room.id))
      .sort((one, other) => roomIds.indexOf(one.id) - roomIds.indexOf(other.id));
    state.privateRooms = [];
    removedRooms = [];
    roomGuestIds.clear();
    identityNames.clear();
    if (scenario === 'private-room' || scenario === 'room-guest' || scenario === 'room-link') seedPrivateRoom(scenario);
    for (const [attachmentId, stored] of attachments) {
      if (fixtureAttachmentIds.has(attachmentId)) stored.meta.availability = 'posted';
      else attachments.delete(attachmentId);
    }
    for (const room of state.rooms) room.occupancy = (state.peers[room.id] ?? []).map(({ connectionId, visitorId, name }) => ({ connectionId, visitorId, name }));
    state.faults = { send: 'none', colourSave: 'none', colourDelayMs: 0, colourResponseDelayMs: 0, delayMs: 0, liveDisconnected: false, roomFull: null, micDenied: false, shareFailure: false, voiceReconnecting: false };
    requests.clear();
    conflictName = null;
    accessSecret = 'mock-access-link';
    state.accessLink = `${publicOrigin}/#k=${accessSecret}`;
    token = randomBytes(24).toString('hex');
    accounts.reset();
    devices.reset();
    if ((scenario === 'admin' || scenario === 'overseer') && state.visitor) seedAdmin(state.visitor);
    if (scenario === 'overseer') seedOversight();
    if (state.visitor) startSession(state.visitor);
  }
  function startSession(self: Schema['Visitor']) {
    if (state.scenario === 'account' || state.scenario === 'private-room' || state.scenario === 'admin' || state.scenario === 'overseer') {
      accounts.seedAccount(token, self, state.scenario === 'admin' ? { admin: true } : state.scenario === 'overseer' ? { overseer: true } : {});
    }
    else accounts.guest(token, self);
  }
  /**
   * For an overseer: Sam's Book club, where Jo is a room guest and Lee is
   * blocked; Robin's Studio, removed; and the Games room, removed.
   */
  function seedOversight() {
    const leeId = id();
    identityNames.set(joId, 'Jo').set(leeId, 'Lee');
    assignColour(joId); assignColour(leeId);
    roomGuestIds.add(joId).add(leeId);
    const club = addPrivateRoom('Book club', samId, 'mock-overseer-room-link');
    const week = 7 * 86400_000;
    club.createdAt = new Date(Date.now() - 2 * week).toISOString();
    club.access.push(joId);
    club.grantedAt[joId] = new Date(Date.now() - week).toISOString();
    club.blocked.push({ visitorId: leeId, at: new Date(Date.now() - 86400_000).toISOString() });
    messages.get(club.roomId)!.push({ id: id(), roomId: club.roomId, authorId: samId, authorName: 'Sam', body: 'Chapter four tonight?', deleted: false, reactions: [], attachments: [], createdAt: new Date().toISOString() });
    removeRoom(roomOf(addPrivateRoom('Studio', robinId, 'mock-overseer-removed-link')));
    removeRoom(state.rooms.find((room) => room.id === roomIds[1])!);
  }
  /** Book club: Alex's own private room, or Sam's with Alex as a room guest; Jo is a room guest in either. */
  function seedPrivateRoom(scenario: 'private-room' | 'room-guest' | 'room-link') {
    const self = state.visitor;
    const creator = scenario === 'private-room' && self ? { identityId: self.id, name: self.name } : { identityId: samId, name: 'Sam' };
    const privateRoom = addPrivateRoom('Book club', creator.identityId, 'mock-room-link');
    roomGuestIds.add(joId);
    identityNames.set(joId, 'Jo');
    privateRoom.access.push(joId);
    assignColour(joId);
    if (self && scenario === 'private-room') self.mayCreatePrivateRooms = true;
    if (self && scenario === 'room-guest') {
      self.roomGuest = true;
      roomGuestIds.add(self.id);
      privateRoom.access.push(self.id);
    }
    const history = messages.get(privateRoom.roomId)!;
    for (const [author, body] of [[creator, 'Chapter four tonight? Same time as last week.'], [{ identityId: joId, name: 'Jo' }, 'Yes! Halfway through it already.'], [creator, 'Bring the bit you underlined.']] as const) {
      history.push({ id: id(), roomId: privateRoom.roomId, authorId: author.identityId, authorName: author.name, body, deleted: false, reactions: [], attachments: [], createdAt: new Date().toISOString() });
    }
  }
  function reset(scenario: Scenario) {
    state.generation++;
    state.revision++;
    for (const socket of sockets.clients) socket.close(4000, 'Mock reset');
    seed(scenario);
  }
  seed(state.scenario);
  const ownOrigins = new Set<string>();
  const server = createServer((req, res) => { void handle(req, res).catch((error: unknown) => {
    const failure = error instanceof Refused || error instanceof FixtureError ? error : new Refused(500, 'internal', 'Mock request failed');
    json(res, failure.status, { code: failure.code, message: failure.message } satisfies Schema['Error']);
  }); });
  server.on('upgrade', (req, socket, head) => {
    let status = 0;
    if (!ownOrigins.has(`http://${req.headers.host}`) || !ownOrigins.has(req.headers.origin ?? '')) status = 403;
    else if (req.url !== '/api/live') status = 404;
    else if (!authenticated(req)) status = 401;
    else if (state.visitor?.nameTaken) status = 409;
    else if (state.faults.liveDisconnected) status = 503;
    if (status) { socket.end(`HTTP/1.1 ${status} Refused\r\nConnection: close\r\n\r\n`); return; }
    sockets.handleUpgrade(req, socket, head, (ws) => {
      privateSockets.set(ws, requestToken(req));
      for (const request of devices.initial(requestToken(req))) ws.send(JSON.stringify({ v: 1, eventId: id(), timestamp: new Date().toISOString(), type: 'account.signin.requested', payload: request } satisfies Schema['Event']));
      ws.on('error', () => {});
      let timeout: ReturnType<typeof setTimeout> | undefined;
      ws.on('pong', () => { clearTimeout(timeout); timeout = undefined; });
      const ping = setInterval(() => {
        ws.ping();
        timeout = setTimeout(() => ws.terminate(), 10_000);
      }, 20_000);
      ws.on('close', () => { privateSockets.delete(ws); clearInterval(ping); clearTimeout(timeout); });
    });
  });
  async function handle(req: IncomingMessage, res: ServerResponse) {
    const url = new URL(req.url ?? '/', 'http://localhost');
    if (!ownOrigins.has(`http://${req.headers.host}`) || (req.headers.origin && !ownOrigins.has(req.headers.origin))) {
      throw new Refused(403, 'origin_forbidden', 'Only the local mock origins are allowed');
    }
    const generation = state.generation;
    const hasBody = req.headers['transfer-encoding'] || Number(req.headers['content-length'] ?? 0) > 0;
    const multipart = req.headers['content-type']?.startsWith('multipart/form-data') ?? false;
    const input = (req.method === 'POST' || req.method === 'PATCH' || req.method === 'PUT') && hasBody && !multipart ? await body(req) : {};
    if (generation !== state.generation) throw new Refused(409, 'invalid_request', 'Mock generation changed');
    if (url.pathname === '/__mock/bootstrap' && req.method === 'POST') {
      const switched = input.scenario !== undefined && scenarioName(input.scenario) !== state.scenario;
      if (switched) reset(scenarioName(input.scenario));
      const session = accounts.resolve(req);
      if (session) state.visitor = session.visitor;
      else if (switched || !requestToken(req)) {
        token = randomBytes(24).toString('hex');
        state.visitor = bootstrapVisitor;
        if (state.visitor) startSession(state.visitor);
        setCookie(res);
      }
      return json(res, 200, state);
    }
    if (url.pathname === '/__mock' && req.method === 'GET') return json(res, 200, {
      scenarios, endpoints: { bootstrap: 'POST /__mock/bootstrap {scenario?}', state: 'GET /__mock/state', reset: 'POST /__mock/reset {scenario?}', action: 'POST /__mock/action' },
      actions: ['colour', 'message', 'participants', 'faults', 'name-conflict', 'revoke', 'voice-disconnect', 'expire-attachments', 'account-fault', 'expire-proof', 'device-fault', 'device-expire', 'knock', 'private-room', 'replace-room-link', 'wipe-room', 'remove-room', 'remove-access'],
      faults: state.faults,
      lifecycle: 'Same-scenario bootstrap preserves state. Reset advances generation; poll state independently of /api/live. Mock media disconnect releases exact connected presence in the current generation; it does not model durable authorization.',
    });
    if (url.pathname === '/__mock/state' && req.method === 'GET') return json(res, 200, state);
    if (url.pathname === '/__mock/reset' && req.method === 'POST') {
      reset(input.scenario === undefined ? state.scenario : scenarioName(input.scenario));
      setCookie(res);
      return json(res, 200, state);
    }
    if (url.pathname === '/__mock/action' && req.method === 'POST') {
      if (input.type === 'device-fault') {
        if (!['none', 'rate-limited', 'finish-lost'].includes(String(input.fault))) throw new Refused(400, 'invalid_request', 'Invalid device fault');
        devices.fault = input.fault as typeof devices.fault;
      } else if (input.type === 'device-expire') devices.expire(typeof input.requestId === 'string' ? input.requestId : undefined, typeof input.linkId === 'string' ? input.linkId : undefined);
      else if (input.type === 'account-fault') {
        if (!['none', 'finish-expired', 'finish-lost', 'regenerate-lost', 'last-passkey', 'invalid-proof'].includes(String(input.fault))) throw new Refused(400, 'invalid_request', 'Invalid account fault');
        accounts.fault = input.fault as typeof accounts.fault;
      } else if (input.type === 'expire-proof') accounts.expireProof();
      else if (input.type === 'knock') {
        const room = state.rooms.find((r) => r.id === input.roomId);
        if (!room) throw new Refused(404, 'room_not_found', 'No such room');
        if (typeof input.name !== 'string' || !input.name.trim()) throw new Refused(400, 'invalid_request', 'Expected a name');
        publish('knock', { roomId: room.id, from: { visitorId: id(), name: input.name.trim() } }, room.id);
      }
      else if (input.type === 'faults') {
        const faults = input.faults;
        if (!faults || typeof faults !== 'object' || Array.isArray(faults)) throw new Refused(400, 'invalid_request', 'Expected faults object');
        for (const [key, value] of Object.entries(faults)) {
          if (['delayMs', 'colourDelayMs', 'colourResponseDelayMs'].includes(key) && typeof value === 'number' && Number.isInteger(value) && value >= 0 && value <= 30_000) state.faults[key as 'delayMs' | 'colourDelayMs' | 'colourResponseDelayMs'] = value;
          else if (key === 'colourSave' && ['none', 'fail'].includes(String(value))) state.faults.colourSave = value as MockState['faults']['colourSave'];
          else if (key === 'send' && ['none', 'fail', 'lost-response'].includes(String(value))) state.faults.send = value as MockState['faults']['send'];
          else if (key === 'roomFull' && (value === null || state.rooms.some((room) => room.id === value))) state.faults.roomFull = value as string | null;
          else if (key === 'scannerError' && ['', 'NotAllowedError', 'NotFoundError', 'NotReadableError', 'DecodeError'].includes(String(value))) state.faults.scannerError = value as typeof state.faults.scannerError;
          else if (key === 'scannerDelayMs' && typeof value === 'number' && value >= 0 && value <= 30000) state.faults.scannerDelayMs = value;
          else if (['liveDisconnected', 'micDenied', 'shareFailure', 'voiceReconnecting', 'audioBlocked'].includes(key) && typeof value === 'boolean') {
            state.faults[key as 'micDenied' | 'shareFailure' | 'voiceReconnecting' | 'liveDisconnected' | 'audioBlocked'] = value;
          } else throw new Refused(400, 'invalid_request', 'Invalid fault value');
        }
        if (state.faults.liveDisconnected) for (const socket of sockets.clients) socket.close(4000, 'Scripted disconnect');
      } else if (input.type === 'colour') {
        if (typeof input.visitorId !== 'string' || !colours.has(input.visitorId)) throw new Refused(404, 'not_found', 'Unknown visitor');
        changeColour(input.visitorId, input.palette);
      } else if (input.type === 'voice-disconnect') {
        if (input.generation !== state.generation) throw new Refused(409, 'stale_generation', 'Mock was reset');
        if (typeof input.connectionId !== 'string' || !input.connectionId) throw new Refused(400, 'bad_request', 'Missing connection');
        delete state.voiceConnections[input.connectionId];
        occupancy(); state.revision++;
      } else if (input.type === 'participants') {
        if (!state.rooms.some((room) => room.id === input.roomId)) throw new Refused(404, 'room_not_found', 'No such room');
        if (!Array.isArray(input.participants)) throw new Refused(400, 'invalid_request', 'Expected participants array');
        const peers = input.participants as unknown[];
        const ids = new Set<string>();
        for (const raw of peers) {
          const peer = raw as Record<string, unknown> | null;
          if (!peer || typeof peer.visitorId !== 'string' || !validId.test(peer.visitorId) || typeof peer.connectionId !== 'string' || !peer.connectionId || ids.has(peer.connectionId) ||
            typeof peer.name !== 'string' || !peer.name.trim() || [...peer.name.trim()].length > 32 || /[\p{Cc}\p{Cf}]/u.test(peer.name) ||
            ['muted', 'deafened', 'sharing'].some((key) => typeof peer[key] !== 'boolean')) throw new Refused(400, 'invalid_request', 'Invalid scripted participant');
          ids.add(peer.connectionId);
          assignColour(peer.visitorId);
        }
        for (const room of state.rooms) state.peers[room.id] = (state.peers[room.id] ?? []).filter((peer) => !ids.has(peer.connectionId));
        state.peers[input.roomId as string] = peers.map((raw) => {
          const peer = raw as MockState['peers'][string][number];
          return { connectionId: peer.connectionId, visitorId: peer.visitorId, camera: peer.camera ?? false, name: peer.name.trim(), muted: peer.muted || peer.deafened, deafened: peer.deafened, sharing: peer.sharing };
        });
        occupancy();
      } else if (input.type === 'name-conflict') {
        if (typeof input.active !== 'boolean') throw new Refused(400, 'invalid_request', 'Expected active boolean');
        if (state.visitor) {
          conflictName = input.active ? state.visitor.name.toLowerCase() : null;
          state.visitor.nameTaken = input.active;
          if (input.active) {
            state.voiceConnections = {};
            occupancy();
            for (const socket of sockets.clients) socket.close(4000, 'Name taken');
          }
        }
      } else if (input.type === 'revoke') replaceAccessLink(false);
      else if (input.type === 'private-room') {
        if (!state.visitor) throw new Refused(404, 'not_found', 'No identity in this session');
        gainRoom(state.visitor.id, addPrivateRoom(cleanName(input.name), samId));
      } else if (input.type === 'replace-room-link' || input.type === 'wipe-room') {
        const privateRoom = typeof input.roomId === 'string' ? findPrivateRoom(input.roomId) : undefined;
        if (!privateRoom) throw new Refused(404, 'room_not_found', 'No such private room');
        if (input.type === 'wipe-room') wipeRoom(privateRoom);
        else replaceRoomLink(privateRoom);
      } else if (input.type === 'remove-room') {
        const room = state.rooms.find((candidate) => candidate.id === input.roomId);
        if (!room) throw new Refused(404, 'room_not_found', 'No such room');
        removeRoom(room);
      } else if (input.type === 'remove-access') {
        const privateRoom = typeof input.roomId === 'string' ? findPrivateRoom(input.roomId) : undefined;
        if (!privateRoom || !state.visitor) throw new Refused(404, 'room_not_found', 'No such private room');
        removeRoomAccess(privateRoom, state.visitor.id);
      } else if (input.type === 'message') {
        const history = typeof input.roomId === 'string' ? messages.get(input.roomId) : undefined;
        if (!history) throw new Refused(404, 'room_not_found', 'No such room');
        const images = input.images === undefined ? 0 : Number(input.images);
        if (!Number.isInteger(images) || images < 0 || images > 4) throw new Refused(400, 'invalid_request', 'images must be 0–4');
        const text = input.body === undefined ? '' : input.body;
        if (typeof text !== 'string' || (!text.trim() && !images) || [...text].length > 4000) throw new Refused(400, 'invalid_message', 'Invalid message body');
        const authorName = typeof input.authorName === 'string' ? input.authorName : 'Sam';
        const author = Object.values(state.peers).flat().find((peer) => peer.name === authorName);
        const authorId = author?.visitorId ?? id();
        const message: Schema['Message'] = { id: id(), roomId: input.roomId as string, authorId, authorName, body: text, deleted: false, reactions: [],
          attachments: fixtureAttachments(input.roomId as string, authorId, images, randomInt(1000)), createdAt: new Date().toISOString() };
        assignColour(message.authorId);
        history.push(message);
        publish('message.created', message, message.roomId);
      } else if (input.type === 'expire-attachments') {
        if (!messages.has(input.roomId as string)) throw new Refused(404, 'room_not_found', 'No such room');
        const expired: string[] = [];
        for (const stored of attachments.values()) {
          if (stored.roomId === input.roomId && stored.meta.availability === 'posted') {
            stored.meta.availability = 'expired';
            expired.push(stored.meta.id);
          }
        }
        for (const message of messages.get(input.roomId as string)!) {
          message.attachments = message.attachments.map((a) => attachments.get(a.id)?.meta ?? a);
        }
        if (expired.length) publish('attachments.expired', { attachmentIds: expired }, input.roomId as string);
      } else throw new Refused(400, 'invalid_request', 'Unknown action');
      state.revision++;
      return json(res, 200, state);
    }
    if (!url.pathname.startsWith('/api/')) throw new Refused(404, 'not_found', 'No such mock route');
    const delayMs = state.faults.delayMs;
    if (delayMs) {
      state.faults.delayMs = 0;
      state.revision++;
      await new Promise((resolve) => setTimeout(resolve, delayMs));
      if (generation !== state.generation) throw new Refused(409, 'invalid_request', 'Mock generation changed');
    }
    if (url.pathname === '/api/enter' && req.method === 'POST') {
      if (input.secret !== accessSecret) throw new Refused(403, 'invalid_link', 'The access link is invalid');
      const chosen = name(input.name);
      state.voiceConnections = {};
      for (const socket of sockets.clients) socket.close(4000, 'Visitor entered again');
      state.visitor = visitor(chosen);
      occupancy();
      requests.clear();
      token = randomBytes(24).toString('hex');
      accounts.guest(token, state.visitor);
      setCookie(res);
      state.revision++;
      return json(res, 201, state.visitor);
    }
    if (url.pathname === '/api/room-links/preview' && req.method === 'POST') {
      return json(res, 200, { name: roomOf(linkedRoom(input.secret)).name } satisfies Schema['RoomLinkPreview']);
    }
    if (url.pathname === '/api/room-links/enter' && req.method === 'POST') {
      const privateRoom = linkedRoom(input.secret);
      const wanted = cleanName(input.name);
      const guest = visitor(wanted);
      guest.name = freeName(wanted, guest.id, true);
      guest.roomGuest = true;
      roomGuestIds.add(guest.id);
      privateRoom.access.push(guest.id);
      privateRoom.grantedAt[guest.id] = new Date().toISOString();
      state.visitor = guest;
      token = randomBytes(24).toString('hex');
      accounts.guest(token, guest);
      setCookie(res);
      state.revision++;
      return json(res, 201, { visitor: guest, room: roomFor(guest, roomOf(privateRoom)) } satisfies Schema['RoomEntry']);
    }
    const accountResult = devices.handle(url.pathname, req, res, input, req.headers.origin ?? publicOrigin) ?? accounts.handle(url.pathname, req, res, input, req.headers.origin ?? publicOrigin);
    if (url.pathname.startsWith('/api/admin/')) return adminRoute(url.pathname, req, res, input);
    if (accountResult) {
      if (accountResult.lost) {
        // Keep the committed cookie, but withhold a readable once-only result.
        res.writeHead(accountResult.status, { 'Content-Type': 'application/json' }); res.end('{'); return;
      }
      return json(res, accountResult.status, accountResult.value);
    }
    if (!authenticated(req) || !state.visitor) throw new Refused(401, 'visitor_required', 'Enter through the access link');
    const scoped = /^\/api\/rooms\/([^/]+)(?:\/|$)/.exec(url.pathname);
    if (scoped && !sees(state.visitor, scoped[1]!)) throw new Refused(404, 'room_not_found', 'No such room');
    if (url.pathname === '/api/room-links/open' && req.method === 'POST') {
      const privateRoom = linkedRoom(input.secret);
      if (privateRoom.blocked.some((entry) => entry.visitorId === state.visitor!.id)) throw new Refused(403, 'room_access_blocked', 'This identity’s room access was removed');
      gainRoom(state.visitor.id, privateRoom);
      state.revision++;
      return json(res, 200, roomFor(state.visitor, roomOf(privateRoom)));
    }
    if (url.pathname === '/api/access-link/open' && req.method === 'POST') {
      if (input.secret !== accessSecret) throw new Refused(403, 'invalid_link', 'The access link is invalid');
      const self = state.visitor;
      if (self.roomGuest) {
        roomGuestIds.delete(self.id);
        self.roomGuest = false;
        self.name = freeName(self.name, self.id, false);
        closeSockets(new Set([self.id]), 1001, 'Identity changed; reconnect');
        state.revision++;
      }
      return json(res, 200, self);
    }
    if (url.pathname === '/api/rooms' && req.method === 'POST') {
      if (!state.visitor.mayCreatePrivateRooms) throw new Refused(403, 'private_rooms_not_allowed', 'Only accounts the operator allows may create private rooms');
      const roomName = cleanName(input.name);
      if (state.privateRooms.filter((room) => room.creatorId === state.visitor!.id).length >= 5) throw new Refused(409, 'private_room_limit', 'You have five private rooms already; wipe one first');
      const privateRoom = addPrivateRoom(roomName, state.visitor.id);
      const room = roomFor(state.visitor, roomOf(privateRoom));
      publish('room.access.gained', room, undefined, toIdentities([state.visitor.id]));
      state.revision++;
      return json(res, 201, { room, link: { url: privateRoom.link } } satisfies Schema['CreatedPrivateRoom']);
    }
    const accessRoute = /^\/api\/rooms\/([^/]+)\/(access|blocked)(?:\/([^/]+))?$/.exec(url.pathname);
    if (accessRoute) {
      const privateRoom = creatorsRoom(decodeURIComponent(accessRoute[1]!), state.visitor.id);
      const visitorId = accessRoute[3] === undefined ? undefined : decodeURIComponent(accessRoute[3]);
      if (accessRoute[2] === 'access' && !visitorId && req.method === 'GET') return json(res, 200, accessList(privateRoom));
      if (visitorId && req.method === 'DELETE') {
        if (accessRoute[2] === 'access') removeRoomAccess(privateRoom, visitorId);
        else allowRoomAccess(privateRoom, visitorId);
        res.writeHead(204).end();
        return;
      }
    }
    const linkRoute = /^\/api\/rooms\/([^/]+)\/link$/.exec(url.pathname);
    if (linkRoute && (req.method === 'GET' || req.method === 'POST')) {
      const privateRoom = creatorsRoom(linkRoute[1]!, state.visitor.id);
      if (req.method === 'POST') replaceRoomLink(privateRoom);
      return json(res, 200, { url: privateRoom.link } satisfies Schema['RoomLink']);
    }
    const wipeRoute = /^\/api\/rooms\/([^/]+)$/.exec(url.pathname);
    if (wipeRoute && req.method === 'DELETE') {
      wipeRoom(creatorsRoom(wipeRoute[1]!, state.visitor.id));
      res.writeHead(204).end();
      return;
    }
    if (url.pathname === '/api/visitor-colours' && req.method === 'POST') {
      if (!Array.isArray(input.visitorIds) || input.visitorIds.length > 100 || input.visitorIds.some((id) => typeof id !== 'string')) throw new Refused(400, 'invalid_request', 'Expected at most 100 visitor IDs');
      return json(res, 200, { colours: [...new Set(input.visitorIds as string[])].flatMap((id) => colours.has(id) ? [colours.get(id)!] : []) } satisfies Schema['VisitorColourList']);
    }
    if (url.pathname === '/api/me/colour' && req.method === 'PUT') {
      if (!palettes.includes(input.palette as Schema['PaletteName'])) throw new Refused(400, 'invalid_palette', 'Unknown palette');
      const visitorId = state.visitor.id;
      const delay = state.faults.colourDelayMs;
      const responseDelay = state.faults.colourResponseDelayMs;
      const failure = state.faults.colourSave;
      state.faults.colourDelayMs = 0; state.faults.colourResponseDelayMs = 0; state.faults.colourSave = 'none';
      state.revision++;
      if (delay) await new Promise((resolve) => setTimeout(resolve, delay));
      if (generation !== state.generation) throw new Refused(409, 'invalid_request', 'Mock generation changed');
      if (!authenticated(req) || state.visitor?.id !== visitorId) throw new Refused(401, 'visitor_required', 'Enter through the access link');
      if (failure === 'fail') throw new Refused(503, 'internal', 'Scripted colour save failure; retry the colour');
      const colour = changeColour(visitorId, input.palette);
      state.revision++;
      if (responseDelay) await new Promise((resolve) => setTimeout(resolve, responseDelay));
      return json(res, 200, colour);
    }
    if (url.pathname === '/api/me/preferences' && req.method === 'GET') return json(res, 200, savedPreferences.get(state.visitor.id) ?? { revision: 0 });
    if (url.pathname === '/api/me/preferences' && req.method === 'PUT') {
      if (!['dark', 'light', 'system'].includes(input.theme as string) || typeof input.shortcuts !== 'object' || input.shortcuts === null) throw new Refused(400, 'invalid_preferences', 'Unknown preference value');
      const saved: Schema['Preferences'] = { revision: (savedPreferences.get(state.visitor.id)?.revision ?? 0) + 1, preferences: input as unknown as Schema['PreferenceValues'] };
      savedPreferences.set(state.visitor.id, saved);
      publish('preferences.changed', saved);
      state.revision++;
      return json(res, 200, saved);
    }
    if (url.pathname === '/api/me/voice-connections' && req.method === 'GET') {
      const self = state.visitor.id;
      const elsewhere = Object.entries(state.peers).flatMap(([roomId, peers]) => peers.filter((peer) => peer.visitorId === self).map((peer, i) => ({
        connectionId: peer.connectionId, roomId, device: i % 2 ? { browser: 'Firefox', os: 'Linux' } : { browser: 'Safari', os: 'iPhone' },
        since: new Date(Date.now() - (i + 1) * 1_800_000).toISOString(), connected: true, thisSession: false,
      })));
      const here = Object.entries(state.voiceConnections).map(([connectionId, roomId]) => ({ connectionId, roomId, device: { browser: '', os: '' }, since: new Date().toISOString(), connected: true, thisSession: true }));
      return json(res, 200, { connections: [...elsewhere, ...here] } satisfies Schema['VoiceConnections']);
    }
    const ownConnection = /^\/api\/me\/voice-connections\/([^/]+)$/.exec(url.pathname);
    if (ownConnection && req.method === 'DELETE') {
      if (!ownOrigins.has(req.headers.origin ?? '')) throw new Refused(403, 'origin_forbidden', 'Voice changes require this origin');
      const connectionId = decodeURIComponent(ownConnection[1]!);
      const mine = (peer: MockPeer) => peer.connectionId === connectionId && peer.visitorId === state.visitor!.id;
      const peerRoom = Object.keys(state.peers).find((roomId) => state.peers[roomId]!.some(mine));
      if (peerRoom) state.peers[peerRoom] = state.peers[peerRoom]!.filter((peer) => !mine(peer));
      else if (connectionId in state.voiceConnections) delete state.voiceConnections[connectionId];
      else throw new Refused(404, 'voice_connection_not_found', 'No such active voice connection of yours');
      occupancy();
      state.revision++;
      res.writeHead(204).end();
      return;
    }
    if (url.pathname === '/api/me' && req.method === 'GET') return json(res, 200, state.visitor);
    if (url.pathname === '/api/me' && req.method === 'PATCH') {
      state.visitor.name = name(input.name);
      for (const peers of Object.values(state.peers)) for (const peer of peers) {
        if (peer.visitorId === state.visitor.id) peer.name = state.visitor.name;
      }
      state.visitor.nameTaken = false;
      occupancy();
      state.revision++;
      return json(res, 200, state.visitor);
    }
    if (url.pathname === '/api/rooms' && req.method === 'GET') {
      const viewer = state.visitor;
      return json(res, 200, { rooms: state.rooms.filter((room) => sees(viewer, room.id)).map((room) => roomFor(viewer, room)) } satisfies Schema['RoomList']);
    }
    const voice = /^\/api\/rooms\/([^/]+)\/voice$/.exec(url.pathname);
    if (voice && req.method === 'POST') {
      if (res.destroyed) return;
      const roomId = voice[1]!;
      if (!state.rooms.some((room) => room.id === roomId)) throw new Refused(404, 'room_not_found', 'No such room');
      if (state.visitor.nameTaken) throw new Refused(409, 'name_taken', 'Rename before joining voice');
      if (state.faults.roomFull === roomId) throw new Refused(409, 'room_full', 'The room is full');
      const grantId = state.visitor.id + '.' + id();
      state.voiceConnections[grantId] = roomId;
      occupancy();
      state.revision++;
      // Syntactically JWT-shaped; consumed only by the dev-only voice adapter.
      const jwt = (value: unknown) => Buffer.from(JSON.stringify(value)).toString('base64url');
      return json(res, 200, { grantId: grantId, url: publicOrigin.replace('http', 'ws') + '/rtc', token: `${jwt({ alg: 'none', typ: 'JWT' })}.${jwt({ sub: grantId, room: roomId, mock: true })}.mock` } satisfies Schema['VoiceCredentials']);
    }
    const knock = /^\/api\/rooms\/([^/]+)\/knock$/.exec(url.pathname);
    if (knock && req.method === 'POST') {
      const roomId = knock[1]!;
      if (!state.rooms.some((room) => room.id === roomId)) throw new Refused(404, 'room_not_found', 'No such room');
      if (typeof input.visitorId !== 'string' || !input.visitorId || input.visitorId === state.visitor.id) throw new Refused(400, 'invalid_request', 'Name someone else to knock');
      if (!Object.values(state.voiceConnections).includes(roomId)) throw new Refused(409, 'not_in_voice', 'Join this room\'s voice before knocking');
      const pair = `${state.visitor.id} ${input.visitorId}`;
      const last = knocks.get(pair) ?? 0;
      if (Date.now() - last < 30_000) {
        res.setHeader('Retry-After', String(Math.ceil((30_000 - (Date.now() - last)) / 1000)));
        throw new Refused(429, 'knock_too_soon', 'Knocked too often; try again later');
      }
      knocks.set(pair, Date.now());
      res.writeHead(204).end();
      return;
    }
    if (url.pathname === '/api/attachments/limits' && req.method === 'GET') return json(res, 200, attachmentLimits);
    const upload = /^\/api\/rooms\/([^/]+)\/attachments$/.exec(url.pathname);
    if (upload && req.method === 'POST') {
      if (!messages.has(upload[1]!)) throw new Refused(404, 'room_not_found', 'No such room');
      if (!multipart) throw new Refused(400, 'invalid_request', 'Multipart body required');
      const uploaderId = state.visitor.id;
      const raw = await rawBody(req, attachmentLimits.maxFileBytes + attachmentLimits.multipartOverheadBytes);
      const part = parseMultipart(req.headers['content-type']!, raw);
      if (!part) throw new Refused(400, 'invalid_request', 'Expected one file part');
      if (part.data.length > attachmentLimits.maxFileBytes) throw new Refused(413, 'attachment_too_large', 'The file is too large');
      const owned = [...attachments.values()].filter((a) => a.ownerId === uploaderId && a.meta.availability === 'ready');
      if (owned.length >= attachmentLimits.maxPending) throw new Refused(429, 'attachment_busy', 'Too many pending drafts');
      // Long enough to watch the progress on a fast machine.
      await new Promise((resolve) => setTimeout(resolve, 350));
      const sniffed = sniffImage(part.data);
      const filename = sniffed && sniffed.contentType !== 'image/gif' && sniffed.contentType !== 'image/svg+xml' ? part.filename.replace(/\.[^.]*$/, '') + '.webp' : part.filename;
      state.revision++;
      return json(res, 201, storeAttachment(upload[1]!, uploaderId, filename, part.data, 'ready'));
    }
    const attachmentRoute = /^\/api\/attachments\/([0-9a-f]{32})(\/content)?$/.exec(url.pathname);
    if (attachmentRoute) {
      const stored = attachments.get(attachmentRoute[1]!);
      const visible = stored && sees(state.visitor, stored.roomId) && (stored.meta.availability === 'posted' || stored.meta.availability === 'expired' || stored.ownerId === state.visitor.id);
      if (!stored || !visible) throw new Refused(404, 'attachment_not_found', 'No such attachment');
      if (attachmentRoute[2] && req.method === 'GET') {
        if (stored.meta.availability === 'expired' || stored.meta.availability === 'cancelled') throw new Refused(410, 'attachment_expired', 'The attachment has expired');
        const etag = `"${stored.meta.id}"`;
        const tags = req.headers['if-none-match']?.split(',').map((tag) => tag.trim());
        if (req.headers['if-none-match']?.trim() === '*' || tags?.some((tag) => tag === etag || tag === `W/${etag}`)) {
          res.writeHead(304, { 'Cache-Control': 'private, no-cache', ETag: etag });
          res.end();
          return;
        }
        res.writeHead(200, { 'Content-Type': stored.meta.contentType, 'Content-Length': stored.data.length, 'Cache-Control': 'private, no-cache', ETag: etag, 'X-Content-Type-Options': 'nosniff',
          'Content-Disposition': `${stored.meta.inline ? 'inline' : 'attachment'}; filename="${stored.meta.filename}"` });
        res.end(stored.data);
        return;
      }
      if (!attachmentRoute[2] && req.method === 'GET') return json(res, 200, stored.meta);
      if (!attachmentRoute[2] && req.method === 'DELETE') {
        if (stored.ownerId !== state.visitor.id || stored.meta.availability === 'posted' || stored.meta.availability === 'expired') throw new Refused(404, 'attachment_not_found', 'No such draft');
        stored.meta.availability = 'cancelled';
        res.writeHead(204).end();
        return;
      }
    }
    const change = /^\/api\/rooms\/([^/]+)\/messages\/([^/]+)(?:\/reactions\/([^/]+))?$/.exec(url.pathname);
    if (change && ['PATCH', 'DELETE', 'PUT'].includes(req.method ?? '')) {
      const [, roomId, messageId, reaction] = change;
      const history = messages.get(roomId!);
      if (!history) throw new Refused(404, 'room_not_found', 'No such room');
      const message = history.find((m) => m.id === messageId);
      if (!message) throw new Refused(404, 'message_not_found', 'No such message in this room');
      let changed = false;
      if (reaction !== undefined) {
        if (!messageReactions.includes(reaction as Schema['MessageReaction'])) throw new Refused(400, 'invalid_request', 'Unknown reaction');
        if (req.method === 'PATCH') throw new Refused(405, 'invalid_request', 'Use PUT or DELETE');
        const on = req.method === 'PUT';
        if (on && message.deleted) throw new Refused(409, 'message_deleted', 'The message was deleted');
        const group = message.reactions.find((g) => g.reaction === reaction);
        const has = !!group?.visitorIds.includes(state.visitor.id);
        if (on && !has) {
          if (group) group.visitorIds.push(state.visitor.id);
          else message.reactions.push({ reaction: reaction as Schema['MessageReaction'], visitorIds: [state.visitor.id] });
          message.reactions.sort((a, b) => messageReactions.indexOf(a.reaction) - messageReactions.indexOf(b.reaction));
          changed = true;
        } else if (!on && has) {
          group!.visitorIds = group!.visitorIds.filter((v) => v !== state.visitor!.id);
          message.reactions = message.reactions.filter((g) => g.visitorIds.length);
          changed = true;
        }
      } else {
        if (message.authorId !== state.visitor.id) throw new Refused(403, 'not_author', 'Only the author can change this message');
        if (req.method === 'PATCH') {
          if (message.deleted) throw new Refused(409, 'message_deleted', 'The message was deleted');
          const text = input.body;
          if (typeof text !== 'string') throw new Refused(400, 'invalid_request', 'A body is required');
          if ((!text.trim() && !message.attachments.length) || [...text].length > 4000) throw new Refused(400, 'invalid_message', 'Message must have text or attachments, and at most 4000 characters');
          if (text !== message.body) {
            message.body = text;
            message.editedAt = new Date().toISOString();
            changed = true;
          }
        } else if (req.method === 'DELETE' && !message.deleted) {
          Object.assign(message, { deleted: true, body: '', attachments: [], reactions: [] });
          delete message.replyTo;
          changed = true;
        } else if (req.method === 'PUT') throw new Refused(405, 'invalid_request', 'Use PATCH or DELETE');
        if (changed) for (const m of history) if (m.replyTo?.id === message.id) m.replyTo = replyOf(message);
      }
      if (changed) {
        publish('message.updated', message, message.roomId);
        state.revision++;
      }
      return json(res, 200, message);
    }
    const match = /^\/api\/rooms\/([^/]+)\/messages$/.exec(url.pathname);
    if (match && req.method === 'POST') {
      const history = messages.get(match[1]!);
      if (!history) throw new Refused(404, 'room_not_found', 'No such room');
      if (typeof input.requestKey !== 'string' || !/^[A-Za-z0-9_-]{1,64}$/.test(input.requestKey)) throw new Refused(400, 'invalid_request', 'Invalid request key');
      if (input.body !== undefined && typeof input.body !== 'string') throw new Refused(400, 'invalid_request', 'Message body must be a string');
      const ids = input.attachmentIds === undefined ? [] : input.attachmentIds;
      if (!Array.isArray(ids) || ids.length > attachmentLimits.maxAttachments || ids.some((x) => typeof x !== 'string') || new Set(ids).size !== ids.length) throw new Refused(400, 'invalid_attachments', 'Invalid attachment IDs');
      const text = input.body ?? '';
      if (typeof text !== 'string' || (!text.trim() && !ids.length) || [...text].length > 4000) throw new Refused(400, 'invalid_message', 'Message must have text or attachments, and at most 4000 characters');
      if (input.replyTo !== undefined && (typeof input.replyTo !== 'string' || !input.replyTo)) throw new Refused(400, 'invalid_request', 'replyTo must be a message ID');
      const replyTo = input.replyTo as string | undefined;
      const previous = requests.get(state.visitor.id + ':' + input.requestKey);
      if (previous) {
        if (previous.roomId !== match[1] || previous.body !== text || previous.replyTo?.id !== replyTo || previous.attachments.map((a) => a.id).join() !== ids.join()) throw new Refused(409, 'request_key_reused', 'Request key was used for another message');
        return json(res, 200, previous);
      }
      const target = replyTo ? history.find((m) => m.id === replyTo) : undefined;
      if (replyTo && (!target || target.deleted)) throw new Refused(400, 'invalid_reply', 'Can only reply to a message of this room that still exists');
      const sendFault = state.faults.send;
      state.faults.send = 'none';
      if (sendFault === 'fail') { state.revision++; throw new Refused(503, 'internal', 'Scripted send failure; retry the message'); }
      const drafts = (ids as string[]).map((x) => attachments.get(x));
      if (drafts.some((d) => !d || d.ownerId !== state.visitor!.id || d.roomId !== match[1] || d.meta.availability !== 'ready')) throw new Refused(400, 'invalid_attachments', 'Unknown, foreign or used drafts');
      for (const d of drafts) {
        d!.meta.availability = 'posted';
        delete d!.meta.expiresAt;
      }
      const message: Schema['Message'] = { id: id(), roomId: match[1]!, authorId: state.visitor.id, authorName: state.visitor.name, body: text, attachments: drafts.map((d) => structuredClone(d!.meta)), createdAt: new Date().toISOString(),
        deleted: false, reactions: [], ...(target ? { replyTo: replyOf(target) } : {}) };
      history.push(message);
      requests.set(state.visitor.id + ':' + input.requestKey, message);
      const used = state.rooms.find((room) => room.id === message.roomId && room.private);
      if (used) used.wipesAt = new Date(Date.now() + privateRoomIdleMs).toISOString();
      publish('message.created', message, message.roomId);
      state.revision++;
      if (sendFault === 'lost-response') { res.destroy(); return; }
      return json(res, 201, message);
    }
    if (match && req.method === 'GET') {
      const history = messages.get(match[1]!);
      if (!history) throw new Refused(404, 'room_not_found', 'No such room');
      const before = url.searchParams.get('before') || null;
      const after = url.searchParams.get('after') || null;
      const rawLimit = url.searchParams.get('limit') ?? '50';
      const limit = Number(rawLimit);
      if ((before && after) || (before && !validId.test(before)) || (after && !validId.test(after)) || !/^\d+$/.test(rawLimit) || limit < 1 || limit > 100) {
        throw new Refused(400, 'invalid_request', 'Invalid message cursor or limit');
      }
      const page = history.filter((message) => (!before || message.id < before) && (!after || message.id > after));
      if (!after) page.reverse();
      return json(res, 200, { messages: page.slice(0, limit) } satisfies Schema['MessageList']);
    }
    throw new Refused(404, 'not_found', 'No such mock route');
  }
  await new Promise<void>((resolve, reject) => { server.once('error', reject); server.listen(options.port ?? 0, '127.0.0.1', resolve); });
  const url = `http://127.0.0.1:${(server.address() as AddressInfo).port}`;
  ownOrigins.add(url);
  publicOrigin = url;
  for (const privateRoom of state.privateRooms) privateRoom.link = roomLink(privateRoom.secret);
  return { url, setPublicOrigin(origin: string) {
    ownOrigins.add(origin); ownOrigins.add(origin.replace('127.0.0.1', 'localhost')); publicOrigin = origin; state.accessLink = `${publicOrigin}/#k=mock-access-link`;
    for (const privateRoom of state.privateRooms) privateRoom.link = roomLink(privateRoom.secret);
  },
    close: () => new Promise<void>((resolve, reject) => { for (const socket of sockets.clients) { socket.close(1001, 'Mock shutdown'); socket.terminate(); } sockets.close(); server.close((error) => error ? reject(error) : resolve()); server.closeAllConnections(); }) };
}
