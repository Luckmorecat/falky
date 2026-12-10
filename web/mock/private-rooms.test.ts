import assert from 'node:assert/strict';
import { afterEach, test } from 'node:test';
import { WebSocket } from 'ws';
import { startMockServer } from './server.ts';

const running: Awaited<ReturnType<typeof startMockServer>>[] = [];
afterEach(async () => { await Promise.all(running.splice(0).map((server) => server.close())); });

interface Room { id: string; name: string; private?: boolean; isCreator?: boolean; wipesAt?: string }
interface LiveEvent { type: string; payload: Record<string, unknown> }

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
      const closed = new Promise<number>((resolve) => ws.once('close', (code) => resolve(code)));
      ws.on('message', (raw) => events.push(JSON.parse(String(raw))));
      await new Promise<void>((resolve, reject) => { ws.once('open', resolve); ws.once('error', reject); });
      return { events, closed, close: () => ws.close() };
    };
    const rooms = async () => ((await (await call('/api/rooms')).json()) as { rooms: Room[] }).rooms;
    return { call, live, rooms };
  };
  const creator = browser();
  const state = await (await creator.call('/__mock/bootstrap', { scenario })).json();
  const action = (body: unknown) => creator.call('/__mock/action', body);
  return { server, browser, creator, state, action };
}
const settle = () => new Promise((resolve) => setTimeout(resolve, 50));
const secretOf = (url: string) => new URL(url).hash.slice('#room='.length);

test('an allowed account creates private rooms up to five, and only the room creator reads the link', async () => {
  const { creator } = await mock('private-room');
  assert.equal((await (await creator.call('/api/me')).json()).mayCreatePrivateRooms, true);
  const [bookClub] = (await creator.rooms()).filter((room) => room.private);
  assert.equal(bookClub!.name, 'Book club');
  assert.equal(bookClub!.isCreator, true);
  assert.ok(Date.parse(bookClub!.wipesAt!) > Date.now());
  assert.equal((await creator.call('/api/rooms', { name: ' ‮ ' })).status, 400);
  const created = await creator.call('/api/rooms', { name: ' Book club ' });
  assert.equal(created.status, 201);
  const { room, link } = await created.json();
  assert.deepEqual([room.name, room.private, room.isCreator], ['Book club', true, true]);
  assert.match(link.url, /\/#room=[\w-]+$/);
  assert.deepEqual(await (await creator.call(`/api/rooms/${room.id}/link`)).json(), link);
  for (const name of ['Three', 'Four', 'Five']) assert.equal((await creator.call('/api/rooms', { name })).status, 201);
  const sixth = await creator.call('/api/rooms', { name: 'Six' });
  assert.deepEqual([sixth.status, (await sixth.json()).code], [409, 'private_room_limit']);
  const lounge = (await creator.rooms()).find((r) => r.name === 'Lounge')!;
  assert.equal((await (await creator.call(`/api/rooms/${lounge.id}/link`)).json()).code, 'not_room_creator');
  assert.equal((await creator.call(`/api/rooms/${lounge.id}`, undefined, 'DELETE')).status, 403);

  const { creator: account } = await mock('account');
  const refused = await account.call('/api/rooms', { name: 'Mine' });
  assert.deepEqual([refused.status, (await refused.json()).code], [403, 'private_rooms_not_allowed']);
});

test('a room guest enters by room link under a free name and sees only its private room', async () => {
  const { browser, state } = await mock('room-link');
  const guest = browser();
  const secret = secretOf(state.privateRooms[0].link);
  assert.equal((await guest.call('/api/me')).status, 401);
  assert.equal((await guest.call('/api/room-links/preview', { secret: 'nope' })).status, 403);
  assert.deepEqual(await (await guest.call('/api/room-links/preview', { secret })).json(), { name: 'Book club' });
  assert.equal((await guest.call('/api/room-links/enter', { secret, name: '' })).status, 400);
  const entered = await guest.call('/api/room-links/enter', { secret, name: 'sam' });
  assert.equal(entered.status, 201);
  const entry = await entered.json();
  assert.deepEqual([entry.visitor.name, entry.visitor.roomGuest, entry.room.name, entry.room.isCreator], ['sam 2', true, 'Book club', false]);
  assert.deepEqual((await guest.rooms()).map((room) => room.name), ['Book club']);
  assert.equal((await (await guest.call(`/api/rooms/${entry.room.id}/link`)).json()).code, 'not_room_creator');
  const lounge = state.rooms.find((room: Room) => room.name === 'Lounge');
  for (const path of [`/api/rooms/${lounge.id}/messages`, `/api/rooms/${lounge.id}/voice`]) {
    const refused = await guest.call(path, path.endsWith('voice') ? {} : undefined);
    assert.deepEqual([refused.status, (await refused.json()).code], [404, 'room_not_found']);
  }
  const posted = await guest.call(`/api/rooms/${entry.room.id}/messages`, { requestKey: 'hello', body: 'Hello' });
  assert.equal(posted.status, 201);
});

test('room events reach only room access; a replaced link ends room guests\' room access, and opening the new one gains it back', async () => {
  const { browser, creator, state, action } = await mock('private-room');
  const bookClub = state.rooms.find((room: Room) => room.private);
  const guest = browser();
  const { visitor: rhea } = await (await guest.call('/api/room-links/enter', { secret: secretOf(state.privateRooms[0].link), name: 'Rhea' })).json();
  const creatorLive = await creator.live();
  const guestLive = await guest.live();
  const lounge = state.rooms.find((room: Room) => room.name === 'Lounge');
  await action({ type: 'message', roomId: lounge.id, body: 'Ordinary room news' });
  await action({ type: 'message', roomId: bookClub.id, authorName: 'Jo', body: 'Private room news' });
  await settle();
  assert.deepEqual(guestLive.events.filter((e) => e.type === 'message.created').map((e) => e.payload.body), ['Private room news']);
  assert.deepEqual(creatorLive.events.filter((e) => e.type === 'message.created').map((e) => e.payload.body), ['Ordinary room news', 'Private room news']);

  const replaced = await (await creator.call(`/api/rooms/${bookClub.id}/link`, {})).json();
  assert.notEqual(replaced.url, state.privateRooms[0].link);
  await settle();
  assert.deepEqual(guestLive.events.filter((e) => e.type.startsWith('room.access')).map(strip), [{ type: 'room.access.ended', payload: { roomId: bookClub.id, reason: 'link_replaced' } }]);
  assert.equal(creatorLive.events.some((e) => e.type === 'room.access.ended'), false);
  assert.deepEqual(await guest.rooms(), []);
  assert.equal((await guest.call('/api/me')).status, 200);
  assert.equal((await guest.call('/api/room-links/open', { secret: secretOf(state.privateRooms[0].link) })).status, 403);
  const reopened = await guest.call('/api/room-links/open', { secret: secretOf(replaced.url) });
  assert.equal((await reopened.json()).id, bookClub.id);
  await settle();
  assert.equal(guestLive.events.filter((e) => e.type === 'room.access.gained').length, 1);
  assert.equal((await (await guest.call('/api/me')).json()).id, rhea.id);
  creatorLive.close();
  guestLive.close();
});

test('a colour change reaches only identities that can see the one who changed it', async () => {
  const { browser, creator, state, action } = await mock('private-room');
  const rhea = browser();
  const jo = state.privateRooms[0].access.find((id: string) => id !== state.visitor.id);
  await rhea.call('/api/room-links/enter', { secret: secretOf(state.privateRooms[0].link), name: 'Rhea' });
  const film = await (await creator.call('/api/rooms', { name: 'Film night' })).json();
  const kim = browser();
  await kim.call('/api/room-links/enter', { secret: secretOf(film.link.url), name: 'Kim' });
  const [alexLive, rheaLive, kimLive] = await Promise.all([creator.live(), rhea.live(), kim.live()]);
  const robin = state.rooms[0].occupancy.find((p: { name: string }) => p.name === 'Robin').visitorId;
  await action({ type: 'colour', visitorId: robin, palette: 'moss' });
  await action({ type: 'colour', visitorId: jo, palette: 'rose' });
  assert.equal((await kim.call('/api/me/colour', { palette: 'lime' }, 'PUT')).status, 200);
  await settle();
  const seen = (live: { events: LiveEvent[] }) => live.events.filter((e) => e.type === 'visitor.colour.changed').map((e) => e.payload.palette);
  assert.deepEqual(seen(alexLive), ['moss', 'rose', 'lime']);
  assert.deepEqual(seen(rheaLive), ['rose']);
  assert.deepEqual(seen(kimLive), ['lime']);
  for (const live of [alexLive, rheaLive, kimLive]) live.close();
});

test('wiping ends room access, then closes a room guest left with nothing with 4001 and ends its session', async () => {
  const { browser, creator, state } = await mock('private-room');
  const bookClub = state.rooms.find((room: Room) => room.private);
  const secret = secretOf(state.privateRooms[0].link);
  const guest = browser();
  await guest.call('/api/room-links/enter', { secret, name: 'Rhea' });
  const guestLive = await guest.live();
  const creatorLive = await creator.live();
  assert.equal((await creator.call(`/api/rooms/${bookClub.id}`, undefined, 'DELETE')).status, 204);
  assert.equal(await guestLive.closed, 4001);
  assert.deepEqual(guestLive.events.filter((e) => e.type.startsWith('room.access')).map(strip), [{ type: 'room.access.ended', payload: { roomId: bookClub.id, reason: 'wiped' } }]);
  assert.equal((await (await guest.call('/api/me')).json()).code, 'visitor_required');
  await settle();
  assert.equal(creatorLive.events.find((e) => e.type === 'room.access.ended')?.payload.reason, 'wiped');
  assert.equal((await creator.rooms()).some((room) => room.id === bookClub.id), false);
  assert.equal((await creator.call(`/api/rooms/${bookClub.id}/messages`)).status, 404);
  assert.equal((await browser().call('/api/room-links/preview', { secret })).status, 403);
  creatorLive.close();
});

test('a room guest who opens the access link gains server access and reconnects; replacing the access link keeps it a room guest', async () => {
  const { creator: alex, state, action } = await mock('room-guest');
  const me = await (await alex.call('/api/me')).json();
  assert.equal(me.roomGuest, true);
  assert.deepEqual((await alex.rooms()).map((room) => [room.name, room.isCreator]), [['Book club', false]]);
  assert.equal((await alex.call('/api/access-link/open', { secret: 'nope' })).status, 403);
  const live = await alex.live();
  const opened = await (await alex.call('/api/access-link/open', { secret: state.accessLink.split('#k=')[1] })).json();
  assert.equal(opened.roomGuest, false);
  assert.equal(await live.closed, 1001);
  assert.deepEqual((await alex.rooms()).map((room) => room.name), ['Lounge', 'Games', 'Quiet', 'Book club']);

  const again = await alex.live();
  await action({ type: 'revoke' });
  assert.equal(await again.closed, 1001);
  assert.equal(again.events.some((e) => e.type === 'access.revoked'), false);
  assert.equal((await (await alex.call('/api/me')).json()).roomGuest, true);
  assert.deepEqual((await alex.rooms()).map((room) => room.name), ['Book club']);
});

test('mock actions give room access from elsewhere and end it as the room creator would', async () => {
  const { creator: alex, action, state } = await mock('room-guest');
  const live = await alex.live();
  const gained = await (await action({ type: 'private-room', name: 'Film night' })).json();
  const film = gained.rooms.find((room: Room) => room.name === 'Film night');
  await settle();
  assert.deepEqual(live.events.filter((e) => e.type === 'room.access.gained').map((e) => e.payload.name), ['Film night']);
  await action({ type: 'replace-room-link', roomId: film.id });
  await settle();
  assert.equal(live.events.find((e) => e.type === 'room.access.ended')?.payload.reason, 'link_replaced');
  await action({ type: 'wipe-room', roomId: state.rooms.find((room: Room) => room.name === 'Book club').id });
  assert.equal(await live.closed, 4001);
  assert.equal((await alex.call('/api/me')).status, 401);
});

function strip(event: LiveEvent): LiveEvent { return { type: event.type, payload: event.payload }; }
