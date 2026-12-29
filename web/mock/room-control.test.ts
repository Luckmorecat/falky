import assert from 'node:assert/strict';
import { afterEach, test } from 'node:test';
import { WebSocket } from 'ws';
import { startMockServer } from './server.ts';

const running: Awaited<ReturnType<typeof startMockServer>>[] = [];
afterEach(async () => { await Promise.all(running.splice(0).map((server) => server.close())); });

interface Room { id: string; name: string; private?: boolean; isCreator?: boolean; wipesAt?: string }
interface LiveEvent { type: string; payload: Record<string, unknown> }
interface Holder { visitorId: string; name: string; kind: string; grantedAt: string; roomCreator: boolean }
interface PrivateRoom { id: string; name: string; creator: { visitorId: string; name: string }; lastUsedAt: string; wipesAt: string; access: Holder[]; blocked: { visitorId: string; name: string; kind: string; blockedAt: string }[] }

async function mock(scenario: string) {
  const server = await startMockServer({ scenario });
  running.push(server);
  /** One browser: its own cookie, so several identities share the mock. */
  const browser = () => {
    let cookie = '';
    const call = async (path: string, body?: unknown, method = body === undefined ? 'GET' : 'POST') => {
      const response = await fetch(server.url + path, {
        method, headers: { cookie, 'Content-Type': 'application/json' },
        body: body === undefined ? undefined : JSON.stringify(body),
      });
      const next = response.headers.get('set-cookie');
      if (next) cookie = next.split(';')[0]!;
      return response;
    };
    const live = async () => {
      const ws = new WebSocket(server.url.replace('http', 'ws') + '/api/live', { origin: server.url, headers: { cookie } });
      const events: LiveEvent[] = [];
      ws.on('message', (raw) => events.push(JSON.parse(String(raw))));
      await new Promise<void>((resolve, reject) => { ws.once('open', resolve); ws.once('error', reject); });
      return { events, close: () => ws.close(), access: () => events.filter((e) => e.type.startsWith('room.access')).map(({ type, payload }) => ({ type, payload })) };
    };
    const rooms = async () => ((await (await call('/api/rooms')).json()) as { rooms: Room[] }).rooms;
    const json = async <T,>(path: string, body?: unknown, method?: string) => (await (await call(path, body, method)).json()) as T;
    return { call, live, rooms, json };
  };
  const self = browser();
  const state = await (await self.call('/__mock/bootstrap', { scenario })).json();
  return { server, browser, self, state };
}
const settle = () => new Promise((resolve) => setTimeout(resolve, 50));
const code = async (response: Response) => [response.status, response.status === 204 ? '' : (await response.json()).code ?? ''];
const secretOf = (url: string) => new URL(url).hash.slice('#room='.length);
const days = (from: string, to: string) => Math.round((Date.parse(to) - Date.parse(from)) / 86400_000);

test('an admin removes ordinary rooms down to none, and each leaves everyone with server access but no room guest', async () => {
  const { browser, self: admin } = await mock('admin');
  const [lounge, games, quiet] = (await admin.rooms()).filter((room) => !room.private);
  const guest = browser();
  const link = (await admin.json<{ link: string }>('/api/admin/link')).link;
  assert.equal((await guest.call('/api/enter', { secret: new URL(link).hash.slice(3), name: 'Pat' })).status, 201);
  const hideout = (await admin.json<{ url: string }>(`/api/rooms/${(await admin.rooms()).find((room) => room.private)!.id}/link`)).url;
  const roomGuest = browser();
  await roomGuest.call('/api/room-links/enter', { secret: secretOf(hideout), name: 'Rhea' });
  const [guestLive, roomGuestLive, adminLive] = [await guest.live(), await roomGuest.live(), await admin.live()];

  assert.equal((await admin.call(`/api/admin/rooms/${lounge!.id}`, undefined, 'DELETE')).status, 204);
  await settle();
  const removed = { type: 'room.access.ended', payload: { roomId: lounge!.id, reason: 'room_removed' } };
  assert.deepEqual(guestLive.access(), [removed]);
  assert.deepEqual(adminLive.access(), [removed]);
  assert.deepEqual(roomGuestLive.access(), []);
  assert.deepEqual((await guest.rooms()).map((room) => room.name), ['Games', 'Quiet']);
  assert.deepEqual(await code(await guest.call(`/api/rooms/${lounge!.id}/messages`)), [404, 'room_not_found']);
  assert.deepEqual(await code(await admin.call(`/api/admin/rooms/${lounge!.id}`, undefined, 'DELETE')), [404, 'room_not_found']);

  const list = await admin.json<{ restoreDays: number; rooms: { id: string; name: string; removedAt: string; wipesAt: string }[] }>('/api/admin/removed-rooms');
  assert.equal(list.restoreDays, 7);
  assert.deepEqual(list.rooms.map((room) => [room.id, room.name, days(room.removedAt, room.wipesAt)]), [[lounge!.id, 'Lounge', 7]]);

  for (const room of [games!, quiet!]) assert.equal((await admin.call(`/api/admin/rooms/${room.id}`, undefined, 'DELETE')).status, 204);
  assert.deepEqual(await guest.rooms(), []);
  assert.deepEqual((await admin.rooms()).map((room) => room.name), ['Hideout']);
  assert.deepEqual((await admin.json<{ rooms: { name: string }[] }>('/api/admin/removed-rooms')).rooms.map((room) => room.name), ['Quiet', 'Games', 'Lounge']);
  for (const live of [guestLive, roomGuestLive, adminLive]) live.close();
});

test('restoring a removed room asks for a new name on a clash and brings it back with its messages', async () => {
  const { self: admin } = await mock('admin');
  const lounge = (await admin.rooms()).find((room) => room.name === 'Lounge')!;
  const history = (await admin.json<{ messages: unknown[] }>(`/api/rooms/${lounge.id}/messages`)).messages.length;
  assert.equal((await admin.call(`/api/admin/rooms/${lounge.id}`, undefined, 'DELETE')).status, 204);
  assert.equal((await admin.call('/api/admin/rooms', { name: 'Lounge' })).status, 201);
  const adminLive = await admin.live();
  assert.deepEqual(await code(await admin.call(`/api/admin/removed-rooms/${lounge.id}/restore`, {})), [409, 'name_taken']);
  assert.deepEqual(await code(await admin.call(`/api/admin/removed-rooms/${lounge.id}/restore`, { name: ' ' })), [400, 'invalid_name']);
  assert.deepEqual(await admin.json(`/api/admin/removed-rooms/${lounge.id}/restore`, { name: 'Old lounge' }), { id: lounge.id, name: 'Old lounge' });
  await settle();
  assert.deepEqual(adminLive.access().map(({ type, payload }) => [type, payload.id, payload.name]), [['room.access.gained', lounge.id, 'Old lounge']]);
  assert.equal((await admin.json<{ messages: unknown[] }>(`/api/rooms/${lounge.id}/messages`)).messages.length, history);
  assert.deepEqual((await admin.json<{ rooms: unknown[] }>('/api/admin/removed-rooms')).rooms, []);
  assert.deepEqual(await code(await admin.call(`/api/admin/removed-rooms/${lounge.id}/restore`, {})), [404, 'room_not_found']);
  adminLive.close();
});

test('guards the overseer API in the contract order: session, admin, overseer, then a recent proof', async () => {
  const { browser, self: admin } = await mock('admin');
  assert.deepEqual(await code(await browser().call('/api/admin/private-rooms')), [401, 'visitor_required']);
  assert.deepEqual(await code(await admin.call('/api/admin/private-rooms')), [403, 'overseer_required']);
  assert.deepEqual(await code(await admin.call('/api/admin/removed-private-rooms')), [403, 'overseer_required']);
  await admin.call('/__mock/bootstrap', { scenario: 'account' });
  assert.deepEqual(await code(await admin.call('/api/admin/private-rooms')), [403, 'admin_required']);
  await admin.call('/__mock/bootstrap', { scenario: 'overseer' });
  assert.equal((await admin.json<{ overseer?: boolean }>('/api/accounts/session')).overseer, true);
  assert.equal((await admin.call('/api/admin/private-rooms')).status, 200);
  await admin.call('/__mock/action', { type: 'expire-proof' });
  assert.deepEqual(await code(await admin.call('/api/admin/private-rooms')), [403, 'recent_proof_required']);
});

test('an overseer sees every private room with its room creator, room access and blocked identities, and the removed ones', async () => {
  const { self: overseer } = await mock('overseer');
  const { rooms } = await overseer.json<{ rooms: PrivateRoom[] }>('/api/admin/private-rooms');
  assert.deepEqual(rooms.map((room) => [room.name, room.creator.name]), [['Hideout', 'Alex'], ['Book club', 'Sam']]);
  const club = rooms[1]!;
  assert.equal(days(club.lastUsedAt, club.wipesAt), 30);
  assert.deepEqual(club.access.map((holder) => [holder.name, holder.kind, holder.roomCreator]), [['Sam', 'account', true], ['Jo', 'room_guest', false]]);
  assert.deepEqual(club.blocked.map((identity) => [identity.name, identity.kind]), [['Lee', 'room_guest']]);
  const removed = await overseer.json<{ restoreDays: number; rooms: { name: string; creator: { name: string } }[] }>('/api/admin/removed-private-rooms');
  assert.equal(removed.restoreDays, 7);
  assert.deepEqual(removed.rooms.map((room) => [room.name, room.creator.name]), [['Studio', 'Robin']]);
  assert.deepEqual((await overseer.json<{ rooms: { name: string }[] }>('/api/admin/removed-rooms')).rooms.map((room) => room.name), ['Games']);
  assert.ok(!(await overseer.rooms()).some((room) => room.name === 'Book club'));
});

test('an overseer reads and replaces the room link, takes room access, removes it from others and allows them again', async () => {
  const { self: overseer, browser } = await mock('overseer');
  const club = (await overseer.json<{ rooms: PrivateRoom[] }>('/api/admin/private-rooms')).rooms.find((room) => room.name === 'Book club')!;
  const first = (await overseer.json<{ url: string }>(`/api/admin/private-rooms/${club.id}/link`)).url;
  const guest = browser();
  await guest.call('/api/room-links/enter', { secret: secretOf(first), name: 'Rhea' });
  const rhea = (await guest.json<{ id: string }>('/api/me')).id;
  const guestLive = await guest.live();
  const overseerLive = await overseer.live();

  const taken = await overseer.json<Room>(`/api/admin/private-rooms/${club.id}/access`, {});
  assert.deepEqual([taken.id, taken.private, taken.isCreator], [club.id, true, false]);
  await settle();
  assert.deepEqual(overseerLive.access().map(({ type, payload }) => [type, payload.id]), [['room.access.gained', club.id]]);
  assert.ok((await overseer.rooms()).some((room) => room.id === club.id));
  assert.equal((await overseer.call(`/api/admin/private-rooms/${club.id}/access`, {})).status, 200);
  await settle();
  assert.equal(overseerLive.access().length, 1);

  assert.deepEqual(await code(await overseer.call(`/api/admin/private-rooms/${club.id}/access/${club.creator.visitorId}`, undefined, 'DELETE')), [409, 'identity_is_room_creator']);
  assert.equal((await overseer.call(`/api/admin/private-rooms/${club.id}/access/${rhea}`, undefined, 'DELETE')).status, 204);
  await settle();
  assert.deepEqual(guestLive.access(), [{ type: 'room.access.ended', payload: { roomId: club.id, reason: 'access_removed' } }]);
  assert.equal((await overseer.call(`/api/admin/private-rooms/${club.id}/access/${rhea}`, undefined, 'DELETE')).status, 204);
  assert.deepEqual(await code(await overseer.call(`/api/admin/private-rooms/${club.id}/access/nobody`, undefined, 'DELETE')), [404, 'room_access_not_found']);
  await settle();
  assert.equal(guestLive.access().length, 1);
  const after = (await overseer.json<{ rooms: PrivateRoom[] }>('/api/admin/private-rooms')).rooms.find((room) => room.id === club.id)!;
  assert.deepEqual(after.access.map((holder) => holder.name), ['Sam', 'Jo', 'Alex']);
  assert.deepEqual(after.blocked.map((identity) => identity.name), ['Lee', 'Rhea']);
  assert.deepEqual(await code(await guest.call('/api/room-links/open', { secret: secretOf(first) })), [403, 'room_access_blocked']);

  assert.equal((await overseer.call(`/api/admin/private-rooms/${club.id}/blocked/${rhea}`, undefined, 'DELETE')).status, 204);
  assert.equal((await overseer.call(`/api/admin/private-rooms/${club.id}/blocked/${rhea}`, undefined, 'DELETE')).status, 204);
  assert.ok(!(await guest.rooms()).some((room) => room.id === club.id));
  const second = (await overseer.json<{ url: string }>(`/api/admin/private-rooms/${club.id}/link`, {})).url;
  assert.notEqual(second, first);
  assert.deepEqual(await code(await guest.call('/api/room-links/open', { secret: secretOf(first) })), [403, 'invalid_link']);
  assert.equal((await guest.call('/api/room-links/open', { secret: secretOf(second) })).status, 200);
  assert.deepEqual(await code(await overseer.call('/api/admin/private-rooms/nope/link')), [404, 'room_not_found']);
  guestLive.close(); overseerLive.close();
});

test('an overseer removes a private room from everyone with room access and restores it with its room link and room access', async () => {
  const { self: overseer, browser } = await mock('overseer');
  const club = (await overseer.json<{ rooms: PrivateRoom[] }>('/api/admin/private-rooms')).rooms.find((room) => room.name === 'Book club')!;
  const link = (await overseer.json<{ url: string }>(`/api/admin/private-rooms/${club.id}/link`)).url;
  const guest = browser();
  await guest.call('/api/room-links/enter', { secret: secretOf(link), name: 'Rhea' });
  const guestLive = await guest.live();
  const overseerLive = await overseer.live();

  assert.equal((await overseer.call(`/api/admin/private-rooms/${club.id}`, undefined, 'DELETE')).status, 204);
  await settle();
  assert.deepEqual(guestLive.access(), [{ type: 'room.access.ended', payload: { roomId: club.id, reason: 'room_removed' } }]);
  assert.deepEqual(overseerLive.access(), []);
  assert.deepEqual(await guest.rooms(), []);
  assert.equal((await guest.call('/api/me')).status, 200);
  assert.deepEqual(await code(await guest.call('/api/room-links/open', { secret: secretOf(link) })), [403, 'invalid_link']);
  const removed = await overseer.json<{ rooms: { id: string; removedAt: string; wipesAt: string }[] }>('/api/admin/removed-private-rooms');
  assert.deepEqual(removed.rooms.map((room) => [room.id, days(room.removedAt, room.wipesAt)]).slice(0, 1), [[club.id, 7]]);

  assert.equal((await overseer.call(`/api/admin/removed-private-rooms/${club.id}/restore`, {})).status, 204);
  await settle();
  assert.deepEqual(guestLive.access().map(({ type, payload }) => [type, payload.id ?? payload.roomId]), [['room.access.ended', club.id], ['room.access.gained', club.id]]);
  assert.deepEqual((await guest.rooms()).map((room) => room.id), [club.id]);
  assert.equal((await guest.call('/api/room-links/open', { secret: secretOf(link) })).status, 200);
  assert.deepEqual(await code(await overseer.call(`/api/admin/removed-private-rooms/${club.id}/restore`, {})), [404, 'room_not_found']);
  guestLive.close(); overseerLive.close();
});

test('the room creator reads who has room access, removes a room guest, who cannot come back by the link until allowed again', async () => {
  const { self: creator, browser, state } = await mock('private-room');
  const club = state.rooms.find((room: Room) => room.private) as Room;
  const link = state.privateRooms[0].link as string;
  const guest = browser();
  await guest.call('/api/room-links/enter', { secret: secretOf(link), name: 'Rhea' });
  const rhea = (await guest.json<{ id: string }>('/api/me')).id;
  const list = await creator.json<{ access: Holder[]; blocked: unknown[] }>(`/api/rooms/${club.id}/access`);
  assert.deepEqual(list.access.map((holder) => [holder.name, holder.kind, holder.roomCreator]), [['Alex', 'account', true], ['Jo', 'room_guest', false], ['Rhea', 'room_guest', false]]);
  assert.deepEqual(list.blocked, []);
  assert.deepEqual(await code(await guest.call(`/api/rooms/${club.id}/access`)), [403, 'not_room_creator']);
  assert.deepEqual(await code(await guest.call(`/api/rooms/${club.id}/access/${list.access[1]!.visitorId}`, undefined, 'DELETE')), [403, 'not_room_creator']);

  const guestLive = await guest.live();
  assert.deepEqual(await code(await creator.call(`/api/rooms/${club.id}/access/${list.access[0]!.visitorId}`, undefined, 'DELETE')), [409, 'identity_is_room_creator']);
  assert.equal((await creator.call(`/api/rooms/${club.id}/access/${rhea}`, undefined, 'DELETE')).status, 204);
  await settle();
  assert.deepEqual(guestLive.access(), [{ type: 'room.access.ended', payload: { roomId: club.id, reason: 'access_removed' } }]);
  assert.deepEqual((await creator.json<{ blocked: { name: string }[] }>(`/api/rooms/${club.id}/access`)).blocked.map((identity) => identity.name), ['Rhea']);
  assert.deepEqual(await code(await guest.call('/api/room-links/open', { secret: secretOf(link) })), [403, 'room_access_blocked']);
  assert.equal((await creator.call(`/api/rooms/${club.id}/access/${rhea}`, undefined, 'DELETE')).status, 204);
  assert.deepEqual((await creator.json<{ blocked: { name: string }[] }>(`/api/rooms/${club.id}/access`)).blocked.map((identity) => identity.name), ['Rhea']);
  assert.deepEqual(await code(await creator.call(`/api/rooms/${club.id}/access/nobody`, undefined, 'DELETE')), [404, 'room_access_not_found']);
  assert.equal((await creator.call(`/api/rooms/${club.id}/blocked/${rhea}`, undefined, 'DELETE')).status, 204);
  assert.ok(!(await guest.rooms()).some((room) => room.id === club.id));
  assert.equal((await guest.call('/api/room-links/open', { secret: secretOf(link) })).status, 200);
  guestLive.close();
});

test('mock actions remove a room and this identity\'s room access from elsewhere', async () => {
  const { self, state } = await mock('room-guest');
  const club = state.rooms.find((room: Room) => room.private) as Room;
  const live = await self.live();
  assert.equal((await self.call('/__mock/action', { type: 'remove-access', roomId: club.id })).status, 200);
  await settle();
  assert.deepEqual(live.access(), [{ type: 'room.access.ended', payload: { roomId: club.id, reason: 'access_removed' } }]);
  assert.deepEqual(await code(await self.call('/api/room-links/open', { secret: 'mock-room-link' })), [403, 'room_access_blocked']);
  live.close();
  await self.call('/__mock/bootstrap', { scenario: 'populated' });
  const lounge = (await self.rooms())[0]!;
  const again = await self.live();
  assert.equal((await self.call('/__mock/action', { type: 'remove-room', roomId: lounge.id })).status, 200);
  await settle();
  assert.deepEqual(again.access(), [{ type: 'room.access.ended', payload: { roomId: lounge.id, reason: 'room_removed' } }]);
  await self.call('/__mock/reset', {});
  await self.call('/__mock/bootstrap', {});
  assert.deepEqual((await self.rooms()).map((room) => room.name), ['Lounge', 'Games', 'Quiet']);
  again.close();
});
