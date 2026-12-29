import assert from 'node:assert/strict';
import { test } from 'node:test';
import { startMockServer } from './server.ts';

function browser(url: string) {
  let cookie = '';
  return async (path: string, method = 'GET', data?: unknown) => {
    const response = await fetch(url + path, { method, headers: { cookie, ...(data === undefined ? {} : { 'Content-Type': 'application/json' }) }, body: data === undefined ? undefined : JSON.stringify(data) });
    if (response.headers.get('set-cookie')) cookie = response.headers.get('set-cookie')!.split(';')[0]!;
    return response;
  };
}
const code = async (response: Response) => [response.status, response.status === 204 ? '' : (await response.json()).code ?? ''];

test('guards the admin API in the contract order and reports the grant with the session', async () => {
  const server = await startMockServer({ scenario: 'admin' });
  try {
    const nobody = browser(server.url);
    assert.deepEqual(await code(await nobody('/api/admin/accounts')), [401, 'visitor_required']);
    const admin = browser(server.url);
    await admin('/__mock/bootstrap', 'POST', {});
    assert.equal((await (await admin('/api/accounts/session')).json()).admin, true);
    assert.equal((await admin('/api/admin/accounts')).status, 200);
    await admin('/__mock/action', 'POST', { type: 'expire-proof' });
    assert.deepEqual(await code(await admin('/api/admin/accounts')), [403, 'recent_proof_required']);
    assert.deepEqual(await code(await admin('/api/admin/link/rotate', 'POST')), [403, 'recent_proof_required']);
    await admin('/__mock/bootstrap', 'POST', { scenario: 'account' });
    assert.equal((await (await admin('/api/accounts/session')).json()).admin, false);
    await admin('/__mock/action', 'POST', { type: 'expire-proof' });
    assert.deepEqual(await code(await admin('/api/admin/accounts')), [403, 'admin_required']);
    await admin('/__mock/bootstrap', 'POST', { scenario: 'populated' });
    assert.equal((await (await admin('/api/accounts/session')).json()).admin, false);
    assert.deepEqual(await code(await admin('/api/admin/link')), [403, 'admin_required']);
  } finally { await server.close(); }
});

test('creates and renames only ordinary rooms, with the name rules', async () => {
  const server = await startMockServer({ scenario: 'admin' });
  try {
    const admin = browser(server.url);
    await admin('/__mock/bootstrap', 'POST', {});
    const rooms = (await (await admin('/api/rooms')).json()).rooms as { id: string; name: string; private?: boolean }[];
    const hideout = rooms.find((room) => room.private)!;
    assert.equal(hideout.name, 'Hideout');
    assert.deepEqual(await code(await admin('/api/admin/rooms', 'POST', { name: 'lounge' })), [409, 'name_taken']);
    assert.deepEqual(await code(await admin('/api/admin/rooms', 'POST', { name: '  ' })), [400, 'invalid_name']);
    const studio = await admin('/api/admin/rooms', 'POST', { name: 'Studio' });
    assert.equal(studio.status, 201);
    const created = await studio.json();
    assert.equal(created.name, 'Studio');
    assert.deepEqual(await code(await admin(`/api/admin/rooms/${created.id}`, 'PATCH', { name: 'Games' })), [409, 'name_taken']);
    assert.deepEqual(await code(await admin(`/api/admin/rooms/${hideout.id}`, 'PATCH', { name: 'Den' })), [404, 'room_not_found']);
    assert.deepEqual(await (await admin(`/api/admin/rooms/${created.id}`, 'PATCH', { name: 'Den' })).json(), { id: created.id, name: 'Den' });
    assert.ok(((await (await admin('/api/rooms')).json()).rooms as { name: string }[]).some((room) => room.name === 'Den'));
  } finally { await server.close(); }
});

test('replacing the access link ends guests at once while accounts keep theirs', async () => {
  const server = await startMockServer({ scenario: 'admin' });
  try {
    const admin = browser(server.url);
    await admin('/__mock/bootstrap', 'POST', {});
    const before = (await (await admin('/api/admin/link')).json()).link as string;
    const guest = browser(server.url);
    assert.equal((await guest('/api/enter', 'POST', { secret: new URL(before).hash.slice(3), name: 'Pat' })).status, 201);
    assert.equal((await guest('/api/me')).status, 200);
    const after = (await (await admin('/api/admin/link/rotate', 'POST')).json()).link as string;
    assert.notEqual(after, before);
    assert.equal((await guest('/api/me')).status, 401);
    assert.equal((await admin('/api/me')).status, 200);
    assert.equal((await (await admin('/api/admin/link')).json()).link, after);
    assert.deepEqual(await code(await browser(server.url)('/api/enter', 'POST', { secret: new URL(before).hash.slice(3), name: 'Lee' })), [403, 'invalid_link']);
  } finally { await server.close(); }
});

test('lists invitations by status without links, shows a new link once and revokes only a pending one', async () => {
  const server = await startMockServer({ scenario: 'admin' });
  try {
    const admin = browser(server.url);
    await admin('/__mock/bootstrap', 'POST', {});
    const list = async () => (await (await admin('/api/admin/invitations')).json()).invitations as { id: string; redeemed: boolean; revoked: boolean; link?: string; redemption?: { accountName?: string; ip?: string } }[];
    const seeded = await list();
    assert.deepEqual(seeded.map(({ redeemed, revoked }) => [redeemed, revoked]), [[false, false], [true, false], [false, true]]);
    assert.ok(seeded.every((invitation) => !('link' in invitation)));
    assert.deepEqual(seeded.map(({ redemption }) => redemption?.accountName), [undefined, 'Sam', undefined]);
    const created = await admin('/api/admin/invitations', 'POST');
    assert.equal(created.status, 201);
    const invitation = await created.json();
    assert.match(invitation.link, /#invite=/);
    const stranger = browser(server.url);
    assert.equal((await stranger('/api/accounts/registration/begin', 'POST', { invitation: new URL(invitation.link).hash.slice(8), name: 'Lee' })).status, 200);
    assert.equal((await admin(`/api/admin/invitations/${invitation.id}`, 'DELETE')).status, 204);
    assert.deepEqual(await code(await admin(`/api/admin/invitations/${invitation.id}`, 'DELETE')), [404, 'invitation_not_found']);
    assert.deepEqual(await code(await admin(`/api/admin/invitations/${seeded[1]!.id}`, 'DELETE')), [404, 'invitation_not_found']);
    assert.deepEqual(await code(await stranger('/api/accounts/registration/begin', 'POST', { invitation: new URL(invitation.link).hash.slice(8), name: 'Lee' })), [403, 'invalid_proof']);
  } finally { await server.close(); }
});

test('disables only accounts that are not admins and marks private rooms per account', async () => {
  const server = await startMockServer({ scenario: 'admin' });
  try {
    const admin = browser(server.url);
    await admin('/__mock/bootstrap', 'POST', {});
    const list = async () => (await (await admin('/api/admin/accounts')).json()).accounts as { id: string; name: string; admin: boolean; overseer?: boolean; disabled: boolean; privateRooms: boolean }[];
    const accounts = await list();
    assert.deepEqual(accounts.map(({ name, admin, overseer, disabled, privateRooms }) => [name, admin, overseer === true, disabled, privateRooms]).sort(), [
      ['Alex', true, false, false, true], ['Kim', false, false, true, true], ['Olena', true, true, false, false], ['Robin', true, false, false, false], ['Sam', false, false, false, false],
    ]);
    const byName = (name: string) => accounts.find((account) => account.name === name)!.id;
    assert.deepEqual(await code(await admin(`/api/admin/accounts/${byName('Robin')}/disable`, 'POST')), [409, 'account_is_admin']);
    assert.deepEqual(await code(await admin(`/api/admin/accounts/${byName('Olena')}/disable`, 'POST')), [409, 'account_is_admin']);
    assert.deepEqual(await code(await admin('/api/admin/accounts/nobody/disable', 'POST')), [404, 'account_not_found']);
    assert.equal((await admin(`/api/admin/accounts/${byName('Sam')}/private-rooms`, 'PUT')).status, 204);
    assert.equal((await list()).find((account) => account.name === 'Sam')!.privateRooms, true);
    assert.equal((await admin(`/api/admin/accounts/${byName('Sam')}/disable`, 'POST')).status, 204);
    assert.equal((await admin(`/api/admin/accounts/${byName('Sam')}/private-rooms`, 'DELETE')).status, 204);
    assert.deepEqual((await list()).find((account) => account.name === 'Sam'), { id: byName('Sam'), name: 'Sam', admin: false, disabled: true, privateRooms: false });
  } finally { await server.close(); }
});
