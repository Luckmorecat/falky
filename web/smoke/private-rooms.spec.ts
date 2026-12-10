import { test, expect, type Browser, type Page } from '@playwright/test';
import type { MockState } from '../mock/protocol';
import { launchMock } from './launcher';
import { authPreferences } from './account-browser';

let app: Awaited<ReturnType<typeof launchMock>>;
test.beforeAll(async () => { app = await launchMock(); });
test.afterAll(async () => { await app?.close(); });

/** Another browser on the same fixture, in English, whose earlier session has ended. */
async function signedOutBrowser(browser: Browser, state: MockState): Promise<Page> {
  const context = await browser.newContext({ locale: 'en-GB' });
  await context.addCookies([{ name: `falky_mock_${state.instanceId}`, value: 'ended', url: app.url }]);
  await context.addInitScript((state) => {
    localStorage.setItem(`falky.mock-generation.${state.instanceId}`, String(state.generation));
    localStorage.setItem(`falky.mock.${state.instanceId}.language`, 'en');
  }, state);
  return context.newPage();
}
async function roomList(page: Page) {
  await page.getByRole('button', { name: /^Rooms:/ }).hover();
  return page.getByRole('navigation', { name: 'Rooms', exact: true });
}
async function createRoom(page: Page, name: string): Promise<string> {
  await (await roomList(page)).getByRole('button', { name: 'New private room', exact: true }).click();
  const dialog = page.getByRole('dialog', { name: 'New private room' });
  await dialog.getByRole('textbox', { name: 'Room name', exact: true }).fill(name);
  await dialog.getByRole('button', { name: 'Create room', exact: true }).click();
  const link = await page.getByRole('dialog', { name: 'Share the room link' }).getByRole('textbox', { name: 'Room link', exact: true }).inputValue();
  await page.getByRole('button', { name: 'Done', exact: true }).click();
  return link;
}

test('a room creator shares a room link, a room guest enters by it, and replacing the link then wiping end their room access', async ({ page, browser }) => {
  const state = await authPreferences(page, app.url, 'private-room');
  await page.goto(`${app.url}/?scenario=private-room`);
  const link = await createRoom(page, 'Film night');
  expect(link).toMatch(/\/#room=[\w-]+$/);
  await expect(page.getByRole('button', { name: 'Rooms: Film night, Private room', exact: true })).toBeVisible();
  await expect(page.getByRole('button', { name: /^Private room: Wiped on / })).toBeVisible();

  const guest = await signedOutBrowser(browser, state);
  await guest.goto(link);
  await expect(guest.getByRole('heading', { name: 'Film night', exact: true })).toBeVisible();
  await expect(guest.getByText('Private room', { exact: true })).toBeVisible();
  await guest.getByRole('textbox', { name: 'Name', exact: true }).fill('Sam');
  await guest.getByRole('button', { name: 'Enter the room', exact: true }).click();
  await expect(guest.getByText('You’re here as Sam 2', { exact: true })).toBeVisible();
  await expect(guest.getByRole('button', { name: 'Rooms: Film night, Private room', exact: true })).toBeVisible();
  await expect((await roomList(guest)).getByRole('button')).toHaveText([/^Film night/]);

  // Opening a second room link with a session adds that room to the room guest's list.
  const second = await createRoom(page, 'Board games');
  await guest.goto(second);
  await expect(guest.getByRole('button', { name: 'Rooms: Board games, Private room', exact: true })).toBeVisible();

  await page.getByRole('button', { name: /^Private room: Wiped on / }).click();
  const panel = page.getByRole('dialog', { name: 'Board games' });
  await expect(panel.getByRole('textbox', { name: 'Room link', exact: true })).toHaveValue(second);
  await panel.getByRole('button', { name: 'Replace link', exact: true }).click();
  const replace = page.getByRole('dialog', { name: 'Replace the room link?' });
  await expect(replace).toContainText('Room guests lose room access to this room until they open the new link.');
  await replace.getByRole('button', { name: 'Replace link', exact: true }).click();
  await expect(page.getByRole('textbox', { name: 'Room link', exact: true })).not.toHaveValue(second);
  await expect(guest.getByText('You no longer have room access to “Board games”', { exact: true })).toBeVisible();
  await expect(guest.getByRole('button', { name: 'Rooms: Film night, Private room', exact: true })).toBeVisible();

  await page.getByRole('button', { name: 'Wipe room', exact: true }).click();
  const wipe = page.getByRole('dialog', { name: 'Wipe “Board games”?' });
  await expect(wipe).toContainText('removed for good with all its messages and images');
  await wipe.getByRole('button', { name: 'Wipe for good', exact: true }).click();
  await expect(page.getByText('“Board games” was wiped', { exact: true })).toBeVisible();
  await expect((await roomList(page)).getByRole('button', { name: /^Board games/ })).toHaveCount(0);

  await page.getByRole('button', { name: /^Rooms:/ }).hover();
  await (await roomList(page)).getByRole('button', { name: /^Film night/ }).click();
  await page.getByRole('button', { name: /^Private room: Wiped on / }).click();
  await page.getByRole('button', { name: 'Wipe room', exact: true }).click();
  await page.getByRole('button', { name: 'Wipe for good', exact: true }).click();
  // Left with nothing, the room guest is removed and its browser returns to the entry screen.
  await expect(guest.getByText('“Film night” was wiped', { exact: true })).toBeVisible();
  await expect(guest.getByRole('button', { name: 'Sign in with a passkey', exact: true })).toBeVisible();
  await guest.context().close();
});

test('a room link that no longer works says so on the entry screen', async ({ page }) => {
  await authPreferences(page, app.url, 'signed-out');
  await page.goto(`${app.url}/?scenario=signed-out#room=gone`);
  await expect(page.getByRole('heading', { name: 'This room link doesn’t work', exact: true })).toBeVisible();
  await expect(page.getByText('The link was replaced, or the room was wiped.', { exact: false })).toBeVisible();
  await expect(page.getByRole('textbox', { name: 'Name', exact: true })).toHaveCount(0);
});

test('a room guest sees only its private room, and reads that it is gone when its link is replaced', async ({ page }) => {
  const state = await authPreferences(page, app.url, 'room-guest');
  await page.goto(`${app.url}/?scenario=room-guest`);
  await expect(page.getByRole('button', { name: 'Rooms: Book club, Private room', exact: true })).toBeVisible();
  await expect((await roomList(page)).getByRole('button')).toHaveText([/^Book club/]);
  await page.mouse.move(5, 500);
  const response = await page.request.post(`${app.url}/__mock/action`, { data: { type: 'replace-room-link', roomId: state.privateRooms[0]!.roomId } });
  expect(response.ok()).toBeTruthy();
  await expect(page.getByRole('status').filter({ hasText: 'You no longer have room access to “Book club”' })).toBeVisible();
  await expect(page.getByText('No rooms here', { exact: true })).toBeVisible();
});

test('a room link that cannot be checked for a passing reason is kept on the entry screen to try again', async ({ page }) => {
  await authPreferences(page, app.url, 'room-link');
  await page.route('**/api/room-links/preview', (route) => route.fulfill({ status: 429, json: { code: 'rate_limited', message: 'Slow down' } }), { times: 1 });
  await page.goto(`${app.url}/?scenario=room-link`);
  await expect(page.getByRole('heading', { name: 'Couldn’t open the room link', exact: true })).toBeVisible();
  await expect(page.getByText('Too many tries. Wait a little and try again.', { exact: true })).toBeVisible();
  await expect(page.getByRole('textbox', { name: 'Name', exact: true })).toHaveCount(0);
  await page.getByRole('button', { name: 'Retry', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Book club', exact: true })).toBeVisible();

  await page.route('**/api/room-links/enter', (route) => route.abort(), { times: 1 });
  await page.getByRole('textbox', { name: 'Name', exact: true }).fill('Rhea');
  await page.getByRole('button', { name: 'Enter the room', exact: true }).click();
  await expect(page.getByRole('alert').filter({ hasText: "Can't reach the server." })).toBeVisible();
  await page.getByRole('button', { name: 'Enter the room', exact: true }).click();
  await expect(page.getByRole('button', { name: 'Rooms: Book club, Private room', exact: true })).toBeVisible();
});

test('a room link opened with a session that fails for a passing reason offers to try it again', async ({ page }) => {
  await authPreferences(page, app.url, 'room-guest');
  const opened: (string | null)[] = [];
  page.on('request', (request) => { if (request.url().endsWith('/api/room-links/open')) opened.push(request.postData()); });
  await page.route('**/api/room-links/open', (route) => route.abort(), { times: 1 });
  await page.goto(`${app.url}/?scenario=room-guest#room=mock-room-link`);
  const problem = page.getByRole('status').filter({ hasText: 'Couldn’t open the room link' });
  await expect(problem).toContainText("Can't reach the server.");
  await problem.getByRole('button', { name: 'Retry', exact: true }).click();
  await expect(problem).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Rooms: Book club, Private room', exact: true })).toBeVisible();
  expect(opened).toEqual([JSON.stringify({ secret: 'mock-room-link' }), JSON.stringify({ secret: 'mock-room-link' })]);
});
