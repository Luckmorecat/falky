import { afterEach, expect, it, vi } from 'vitest';
import { createCredential, getCredential } from './webauthn';

afterEach(() => vi.unstubAllGlobals());

it('decodes registration bytes for the native browser and serializes its attestation', async () => {
  const create = vi.fn(async (input: CredentialCreationOptions) => {
    expect(Array.from(new Uint8Array(input.publicKey!.challenge as ArrayBuffer))).toEqual([0, 255, 128]);
    expect(Array.from(new Uint8Array(input.publicKey!.user.id as ArrayBuffer))).toEqual([1, 2]);
    expect(Array.from(new Uint8Array(input.publicKey!.excludeCredentials![0]!.id as ArrayBuffer))).toEqual([255]);
    return { id: 'key', rawId: new Uint8Array([255]).buffer, type: 'public-key', authenticatorAttachment: 'platform',
      response: { clientDataJSON: new Uint8Array([1]).buffer, attestationObject: new Uint8Array([2, 255]).buffer, getTransports: () => ['internal'] },
      getClientExtensionResults: () => ({ credProps: { rk: true } }) };
  });
  vi.stubGlobal('navigator', { credentials: { create } });
  const result = await createCredential({ publicKey: { challenge: 'AP-A', user: { id: 'AQI', name: 'Alex', displayName: 'Alex' }, rp: { name: 'Falky' }, pubKeyCredParams: [{ type: 'public-key', alg: -7 }], excludeCredentials: [{ type: 'public-key', id: '_w' }] } });
  expect(result).toEqual({ id: 'key', rawId: '_w', type: 'public-key', authenticatorAttachment: 'platform', response: { clientDataJSON: 'AQ', attestationObject: 'Av8', transports: ['internal'] }, clientExtensionResults: { credProps: { rk: true } } });
});

it('sends discoverable assertions and nullable user handles without fabricated verification', async () => {
  const get = vi.fn(async (input: CredentialRequestOptions) => {
    expect(Array.from(new Uint8Array(input.publicKey!.challenge as ArrayBuffer))).toEqual([0, 255, 128]);
    expect(input.publicKey!.allowCredentials).toBeUndefined();
    return { id: 'key', rawId: new Uint8Array([255]).buffer, type: 'public-key', response: { clientDataJSON: new Uint8Array([1]).buffer, authenticatorData: new Uint8Array([2]).buffer, signature: new Uint8Array([3]).buffer, userHandle: null }, getClientExtensionResults: () => ({}) };
  });
  vi.stubGlobal('navigator', { credentials: { get } });
  expect(await getCredential({ publicKey: { challenge: 'AP-A', userVerification: 'required' } })).toEqual({ id: 'key', rawId: '_w', type: 'public-key', authenticatorAttachment: null, response: { clientDataJSON: 'AQ', authenticatorData: 'Ag', signature: 'Aw', userHandle: null }, clientExtensionResults: {} });
});

it('reports cancellation and unsupported browsers as distinct retryable errors', async () => {
  vi.stubGlobal('navigator', { credentials: { get: async () => { throw new DOMException('cancel', 'NotAllowedError'); } } });
  await expect(getCredential({ publicKey: { challenge: 'AQ' } })).rejects.toMatchObject({ code: 'cancelled' });
  vi.stubGlobal('navigator', {});
  await expect(getCredential({ publicKey: { challenge: 'AQ' } })).rejects.toMatchObject({ code: 'unsupported' });
});

it('reports a passkey this authenticator already holds for the account as credential_exists', async () => {
  vi.stubGlobal('navigator', { credentials: { create: async () => { throw new DOMException('exists', 'InvalidStateError'); } } });
  await expect(createCredential({ publicKey: { challenge: 'AQ', user: { id: 'AQI', name: 'Alex', displayName: 'Alex' }, rp: { name: 'Falky' }, pubKeyCredParams: [], excludeCredentials: [{ type: 'public-key', id: '_w' }] } })).rejects.toMatchObject({ code: 'credential_exists' });
});

const assertion = { id: 'key', rawId: new Uint8Array([255]).buffer, type: 'public-key', response: { clientDataJSON: new Uint8Array([1]).buffer, authenticatorData: new Uint8Array([2]).buffer, signature: new Uint8Array([3]).buffer, userHandle: null }, getClientExtensionResults: () => ({}) };
async function withCapabilities(capabilities: Record<string, boolean> | Error | undefined) {
  const { loadClientCapabilities } = await import('./webauthn');
  vi.stubGlobal('PublicKeyCredential', capabilities === undefined ? {} : { getClientCapabilities: async () => { if (capabilities instanceof Error) throw capabilities; return capabilities; } });
  return loadClientCapabilities();
}

it('caches whether the browser can sign in immediately, and reads it without awaiting', async () => {
  const { canSignInImmediately } = await import('./webauthn');
  expect(await withCapabilities({ immediateGet: true })).toBe(true);
  expect(canSignInImmediately()).toBe(true);
  expect(await withCapabilities({ immediateGet: false, conditionalGet: true })).toBe(false);
  expect(await withCapabilities(undefined)).toBe(false);
  expect(await withCapabilities(new Error('nope'))).toBe(false);
  expect(canSignInImmediately()).toBe(false);
});

it('asks for immediate mode only where it was wanted and supported, and calls its quiet refusal not_here', async () => {
  await withCapabilities({ immediateGet: true });
  const get = vi.fn(async (_input: CredentialRequestOptions): Promise<unknown> => { throw new DOMException('none', 'NotAllowedError'); });
  vi.stubGlobal('navigator', { credentials: { get } });
  await expect(getCredential({ publicKey: { challenge: 'AQ' } }, undefined, { immediate: true })).rejects.toMatchObject({ code: 'not_here' });
  expect(get.mock.calls[0]![0]).toMatchObject({ uiMode: 'immediate' });
  await expect(getCredential({ publicKey: { challenge: 'AQ' } })).rejects.toMatchObject({ code: 'cancelled' });
  expect(get.mock.calls[1]![0]).not.toHaveProperty('uiMode');
  get.mockResolvedValueOnce(assertion);
  await expect(getCredential({ publicKey: { challenge: 'AQ' } }, undefined, { immediate: true })).resolves.toMatchObject({ id: 'key' });
});

it('keeps the full prompt and the usual errors where immediate mode cannot apply', async () => {
  const get = vi.fn(async (_input: CredentialRequestOptions): Promise<unknown> => { throw new DOMException('cancel', 'NotAllowedError'); });
  vi.stubGlobal('navigator', { credentials: { get } });
  await withCapabilities({ immediateGet: true });
  // Named credentials are refused by immediate mode, so it would always look like "no key here".
  await expect(getCredential({ publicKey: { challenge: 'AQ', allowCredentials: [{ type: 'public-key', id: '_w' }] } }, undefined, { immediate: true })).rejects.toMatchObject({ code: 'cancelled' });
  expect(get.mock.calls[0]![0]).not.toHaveProperty('uiMode');
  const control = new AbortController();
  get.mockImplementationOnce(async () => { control.abort(); throw new DOMException('aborted', 'NotAllowedError'); });
  await expect(getCredential({ publicKey: { challenge: 'AQ' } }, control.signal, { immediate: true })).rejects.toMatchObject({ code: 'cancelled' });
  get.mockImplementationOnce(async () => { throw new DOMException('bad', 'SecurityError'); });
  await expect(getCredential({ publicKey: { challenge: 'AQ' } }, undefined, { immediate: true })).rejects.toMatchObject({ code: 'rejected' });
  await withCapabilities(undefined);
  await expect(getCredential({ publicKey: { challenge: 'AQ' } }, undefined, { immediate: true })).rejects.toMatchObject({ code: 'cancelled' });
  expect(get.mock.calls.at(-1)![0]).not.toHaveProperty('uiMode');
});
