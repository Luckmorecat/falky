import type { components } from './schema.gen';

type Schemas = components['schemas'];
export type SignInRequest = Schemas['SignInRequest'];
export type SignInLink = Schemas['SignInLink'];
export type SignInBegin = Schemas['SignInBegin'];
export type SignInPreview = Schemas['SignInPreview'];
export type SignInLinkResult = Schemas['SignInLinkResult'];
export type AccountSession = Schemas['AccountSession'];
export type AccountEnrollment = Schemas['AccountEnrollment'];
export type AccountCeremony = Schemas['AccountCeremony'];
export type AccountPasskey = Schemas['AccountPasskey'];
export type Visitor = Schemas['Visitor'];
export type VisitorColour = Schemas['VisitorColour'];
export type Room = Schemas['Room'];
export type Participant = Schemas['Participant'];
export type Message = Schemas['Message'];
export type VoiceCredentials = Schemas['VoiceCredentials'];
export type RoomChange = Schemas['RoomChange'];
export type OccupancyChange = Schemas['OccupancyChange'];
export type AccessRevoked = Schemas['AccessRevoked'];
export type Attachment = Schemas['Attachment'];
export type AttachmentsExpired = Schemas['AttachmentsExpired'];
export type Knock = Schemas['Knock'];
export type MessageReply = Schemas['MessageReply'];
export type MessageReaction = Schemas['MessageReaction'];
export type DeviceDescription = Schemas['DeviceDescription'];
export type AccountDeviceSession = Schemas['AccountDeviceSession'];
export type SignInHistoryEntry = Schemas['SignInHistoryEntry'];
export type Preferences = Schemas['Preferences'];
export type PreferenceValues = Schemas['PreferenceValues'];
export type VoiceConnection = Schemas['VoiceConnection'];
export type RoomAccessEnded = Schemas['RoomAccessEnded'];
export type RoomLink = Schemas['RoomLink'];
export type CreatedPrivateRoom = Schemas['CreatedPrivateRoom'];
export type RoomEntry = Schemas['RoomEntry'];
export type AdminRoom = Schemas['AdminRoom'];
export type AdminInvitation = Schemas['AdminInvitation'];
export type AdminInvitationRedemption = Schemas['AdminInvitationRedemption'];
export type AdminNewInvitation = Schemas['AdminNewInvitation'];
export type AdminAccount = Schemas['AdminAccount'];
export type AdminRemovedRoomList = Schemas['AdminRemovedRoomList'];
export type AdminPrivateRoom = Schemas['AdminPrivateRoom'];
export type AdminRemovedPrivateRoomList = Schemas['AdminRemovedPrivateRoomList'];
export type IdentityKind = Schemas['IdentityKind'];
export type RoomAccessHolder = Schemas['RoomAccessHolder'];
export type BlockedIdentity = Schemas['BlockedIdentity'];
export type RoomAccessList = Schemas['RoomAccessList'];

/** A live update, narrowed by its type. Unknown types are ignored by callers. */
export type LiveEvent = { eventId: string; timestamp: string; roomId?: string } & (
  | { type: 'account.signin.requested' | 'account.signin.state_changed'; payload: SignInRequest }
  | { type: 'message.created' | 'message.updated'; payload: Message }
  | { type: 'attachments.expired'; payload: AttachmentsExpired }
  | { type: 'room.changed'; payload: RoomChange }
  | { type: 'occupancy.changed'; payload: OccupancyChange }
  | { type: 'access.revoked'; payload: AccessRevoked }
  | { type: 'visitor.colour.changed'; payload: VisitorColour }
  | { type: 'knock'; payload: Knock }
  | { type: 'preferences.changed'; payload: Preferences }
  | { type: 'room.access.gained'; payload: Room }
  | { type: 'room.access.ended'; payload: RoomAccessEnded }
);

/** A refused or failed request. `code` is the contract's error code, or `network`. */
export class ApiError extends Error {
  constructor(
    readonly status: number,
    readonly code: string,
    message: string,
    readonly retryAfterMs?: number,
  ) {
    super(message);
    this.name = 'ApiError';
  }
}

async function call<T>(method: string, path: string, body?: unknown, signal?: AbortSignal): Promise<T> {
  let res: Response;
  try {
    res = await fetch(path, {
      method,
      headers: body === undefined ? undefined : { 'Content-Type': 'application/json' },
      body: body === undefined ? undefined : JSON.stringify(body),
      signal,
    });
  } catch {
    if (signal?.aborted) throw new ApiError(0, 'aborted', 'Request cancelled');
    throw new ApiError(0, 'network', 'the server cannot be reached');
  }
  if (res.status === 204) return undefined as T;
  if (res.ok) {
    try { return (await res.json()) as T; }
    catch { throw new ApiError(res.status, 'invalid_response', 'Invalid server response'); }
  }
  let code = 'internal';
  let message = res.statusText;
  try {
    const err = (await res.json()) as Schemas['Error'];
    code = err.code;
    message = err.message;
  } catch {
    // A proxy's error page instead of the contract's body.
  }
  const retryAfter = res.headers.get('Retry-After');
  const seconds = retryAfter !== null && /^\d+$/.test(retryAfter) ? Number(retryAfter) : undefined;
  throw new ApiError(res.status, code, message, seconds !== undefined && Number.isFinite(seconds) ? seconds * 1000 : undefined);
}

async function failure(status: number, statusText: string, text: string): Promise<ApiError> {
  try {
    const err = JSON.parse(text) as Schemas['Error'];
    return new ApiError(status, err.code, err.message);
  } catch {
    return new ApiError(status, 'internal', statusText);
  }
}

/**
 * Sends one file as a private draft. XHR rather than fetch, because only XHR
 * tells how much of the body has gone; `onProgress` gets 0..1.
 */
function uploadAttachment(roomId: string, file: File, onProgress: (sent: number) => void, signal?: AbortSignal, serverTimeoutSeconds = 60): Promise<Attachment> {
  return new Promise((resolve, reject) => {
    if (signal?.aborted) { reject(new ApiError(0, 'aborted', 'Upload cancelled')); return; }
    const xhr = new XMLHttpRequest();
    const form = new FormData();
    form.append('file', file, file.name);
    xhr.open('POST', `/api/rooms/${encodeURIComponent(roomId)}/attachments`);
    xhr.responseType = 'text';
    // Allow the server to deliver its own timeout response after its upload deadline.
    xhr.timeout = (serverTimeoutSeconds + 10) * 1000;
    xhr.upload.onprogress = (e) => { if (e.lengthComputable) onProgress(e.loaded / e.total); };
    xhr.onload = () => {
      if (xhr.status >= 200 && xhr.status < 300) {
        try { resolve(JSON.parse(xhr.responseText) as Attachment); } catch { reject(new ApiError(xhr.status, 'internal', 'Bad upload response')); }
      } else void failure(xhr.status, xhr.statusText, xhr.responseText).then(reject);
    };
    xhr.onerror = () => reject(new ApiError(0, 'network', 'the server cannot be reached'));
    xhr.ontimeout = () => reject(new ApiError(408, 'upload_timeout', 'Upload took too long'));
    xhr.onabort = () => reject(new ApiError(0, 'aborted', 'Upload cancelled'));
    const abort = () => xhr.abort();
    xhr.onloadend = () => signal?.removeEventListener('abort', abort);
    signal?.addEventListener('abort', abort, { once: true });
    try { xhr.send(form); }
    catch (err) {
      signal?.removeEventListener('abort', abort);
      reject(err);
    }
  });
}

export const api = {
  createSignInLink: (signal?: AbortSignal) => call<SignInLinkResult>('POST', '/api/accounts/signin-links', {}, signal),
  signInLink: (id: string, signal?: AbortSignal) => call<SignInLink>('GET', `/api/accounts/signin-links/${encodeURIComponent(id)}`, undefined, signal),
  revokeSignInLink: (id: string, signal?: AbortSignal) => call<Schemas['AccountEmpty']>('DELETE', `/api/accounts/signin-links/${encodeURIComponent(id)}`, undefined, signal),
  approveSignInLink: (id: string, code: string, signal?: AbortSignal) => call<SignInRequest>('POST', `/api/accounts/signin-links/${encodeURIComponent(id)}/approve`, { code }, signal),
  denySignInRequest: (linkId: string, requestId: string, signal?: AbortSignal) => call<Schemas['AccountEmpty']>('POST', `/api/accounts/signin-links/${encodeURIComponent(linkId)}/requests/${encodeURIComponent(requestId)}/deny`, {}, signal),
  beginSignInRequest: (token: string, signal?: AbortSignal) => call<SignInBegin>('POST', '/api/accounts/signin-requests', { token }, signal),
  beginQRSignIn: (replace = false, signal?: AbortSignal) => call<SignInBegin>('POST', '/api/accounts/qr-signins', { replace }, signal),
  previewQRSignIn: (token: string, signal?: AbortSignal) => call<SignInPreview>('POST', '/api/accounts/qr-signins/preview', { token }, signal),
  approveQRSignIn: (token: string, signal?: AbortSignal) => call<SignInRequest>('POST', '/api/accounts/qr-signins/approve', { token }, signal),
  denyQRSignIn: (token: string, signal?: AbortSignal) => call<Schemas['AccountEmpty']>('POST', '/api/accounts/qr-signins/deny', { token }, signal),
  cancelQRSignIn: (id: string, signal?: AbortSignal) => call<Schemas['AccountEmpty']>('DELETE', `/api/accounts/qr-signins/${encodeURIComponent(id)}`, undefined, signal),
  signInRequest: (id: string, signal?: AbortSignal) => call<SignInRequest>('GET', `/api/accounts/signin-requests/${encodeURIComponent(id)}`, undefined, signal),
  resendSignInRequest: (id: string, token: string, signal?: AbortSignal) => call<Schemas['AccountEmpty']>('POST', `/api/accounts/signin-requests/${encodeURIComponent(id)}/resend`, { token }, signal),
  finishSignInRequest: (id: string, token?: string) => call<AccountSession>('POST', `/api/accounts/signin-requests/${encodeURIComponent(id)}/finish`, token === undefined ? {} : { token }),

  accountSession: (signal?: AbortSignal) => call<AccountSession>('GET', '/api/accounts/session', undefined, signal),
  beginRegistration: (invitation: string, name: string, signal?: AbortSignal) => call<AccountCeremony>('POST', '/api/accounts/registration/begin', { invitation, name }, signal),
  finishRegistration: (body: Schemas['AccountFinish'], signal?: AbortSignal) => call<AccountEnrollment>('POST', '/api/accounts/registration/finish', body, signal),
  beginAuthentication: (signal?: AbortSignal) => call<AccountCeremony>('POST', '/api/accounts/authentication/begin', {}, signal),
  finishAuthentication: (body: Schemas['AccountFinish'], signal?: AbortSignal) => call<AccountEnrollment>('POST', '/api/accounts/authentication/finish', body, signal),
  beginRecovery: (accountId: string, proof: string, signal?: AbortSignal) => call<AccountCeremony>('POST', '/api/accounts/recovery/begin', { accountId, proof }, signal),
  finishRecovery: (body: Schemas['AccountFinish'], signal?: AbortSignal) => call<AccountEnrollment>('POST', '/api/accounts/recovery/finish', body, signal),
  beginReauthentication: (signal?: AbortSignal) => call<AccountCeremony>('POST', '/api/accounts/reauthentication/begin', {}, signal),
  finishReauthentication: (body: Schemas['AccountFinish'], signal?: AbortSignal) => call<AccountSession>('POST', '/api/accounts/reauthentication/finish', body, signal),
  passkeys: (signal?: AbortSignal) => call<Schemas['AccountPasskeys']>('GET', '/api/accounts/passkeys', undefined, signal).then((r) => r.passkeys),
  beginAddPasskey: (signal?: AbortSignal) => call<AccountCeremony>('POST', '/api/accounts/passkeys/begin', {}, signal),
  finishAddPasskey: (body: Schemas['AccountFinish'], signal?: AbortSignal) => call<AccountPasskey>('POST', '/api/accounts/passkeys/finish', body, signal),
  removePasskey: (id: string, signal?: AbortSignal) => call<Schemas['AccountEmpty']>('DELETE', `/api/accounts/passkeys/${encodeURIComponent(id)}`, undefined, signal),
  renamePasskey: (id: string, label: string, signal?: AbortSignal) => call<AccountPasskey>('PATCH', `/api/accounts/passkeys/${encodeURIComponent(id)}`, { label }, signal),
  accountSessions: (signal?: AbortSignal) => call<Schemas['AccountDeviceSessions']>('GET', '/api/accounts/sessions', undefined, signal).then((r) => r.sessions),
  endAccountSession: (id: string, signal?: AbortSignal) => call<Schemas['AccountEmpty']>('DELETE', `/api/accounts/sessions/${encodeURIComponent(id)}`, undefined, signal),
  endOtherAccountSessions: (signal?: AbortSignal) => call<Schemas['EndedSessions']>('POST', '/api/accounts/sessions/end-others', {}, signal),
  signInHistory: (signal?: AbortSignal) => call<Schemas['SignInHistory']>('GET', '/api/accounts/signin-history', undefined, signal).then((r) => r.signIns),
  regenerateRecovery: (signal?: AbortSignal) => call<Schemas['RecoveryCodes']>('POST', '/api/accounts/recovery-codes', {}, signal),
  logout: () => call<Schemas['AccountEmpty']>('POST', '/api/accounts/logout', {}),
  enter: (secret: string, name: string) => call<Visitor>('POST', '/api/enter', { secret, name }),
  openAccessLink: (secret: string) => call<Visitor>('POST', '/api/access-link/open', { secret }),
  previewRoomLink: (secret: string, signal?: AbortSignal) => call<Schemas['RoomLinkPreview']>('POST', '/api/room-links/preview', { secret }, signal),
  enterByRoomLink: (secret: string, name: string) => call<RoomEntry>('POST', '/api/room-links/enter', { secret, name }),
  openRoomLink: (secret: string) => call<Room>('POST', '/api/room-links/open', { secret }),
  me: () => call<Visitor>('GET', '/api/me'),
  rename: (name: string) => call<Visitor>('PATCH', '/api/me', { name }),
  preferences: () => call<Preferences>('GET', '/api/me/preferences'),
  setPreferences: (values: PreferenceValues) => call<Preferences>('PUT', '/api/me/preferences', values),
  voiceConnections: (signal?: AbortSignal) => call<Schemas['VoiceConnections']>('GET', '/api/me/voice-connections', undefined, signal).then((r) => r.connections),
  endVoiceConnection: (connectionId: string) => call<void>('DELETE', `/api/me/voice-connections/${encodeURIComponent(connectionId)}`),
  setColour: (palette: Schemas['PaletteName']) => call<VisitorColour>('PUT', '/api/me/colour', { palette }),
  colours: (visitorIds: string[]) => call<Schemas['VisitorColourList']>('POST', '/api/visitor-colours', { visitorIds }).then((r) => r.colours),
  rooms: () => call<Schemas['RoomList']>('GET', '/api/rooms').then((r) => r.rooms),
  createPrivateRoom: (name: string) => call<CreatedPrivateRoom>('POST', '/api/rooms', { name }),
  roomLink: (roomId: string, signal?: AbortSignal) => call<RoomLink>('GET', `/api/rooms/${encodeURIComponent(roomId)}/link`, undefined, signal),
  replaceRoomLink: (roomId: string) => call<RoomLink>('POST', `/api/rooms/${encodeURIComponent(roomId)}/link`),
  wipeRoom: (roomId: string) => call<void>('DELETE', `/api/rooms/${encodeURIComponent(roomId)}`),
  roomAccess: (roomId: string, signal?: AbortSignal) => call<RoomAccessList>('GET', `/api/rooms/${encodeURIComponent(roomId)}/access`, undefined, signal),
  removeRoomAccess: (roomId: string, visitorId: string) => call<void>('DELETE', `/api/rooms/${encodeURIComponent(roomId)}/access/${encodeURIComponent(visitorId)}`),
  allowRoomAccess: (roomId: string, visitorId: string) => call<void>('DELETE', `/api/rooms/${encodeURIComponent(roomId)}/blocked/${encodeURIComponent(visitorId)}`),
  /** Newest first with `before` or neither; oldest first with `after`. */
  messages: (roomId: string, q: { before?: string; after?: string; limit?: number } = {}) => {
    const params = new URLSearchParams();
    if (q.before) params.set('before', q.before);
    if (q.after) params.set('after', q.after);
    if (q.limit) params.set('limit', String(q.limit));
    const qs = params.size ? `?${params}` : '';
    return call<Schemas['MessageList']>('GET', `/api/rooms/${encodeURIComponent(roomId)}/messages${qs}`).then((r) => r.messages);
  },
  post: (roomId: string, requestKey: string, body: string, attachmentIds: string[] = [], replyTo?: string) =>
    call<Message>('POST', `/api/rooms/${encodeURIComponent(roomId)}/messages`, { requestKey, body, ...(attachmentIds.length ? { attachmentIds } : {}), ...(replyTo ? { replyTo } : {}) }),
  editMessage: (roomId: string, messageId: string, body: string) =>
    call<Message>('PATCH', `/api/rooms/${encodeURIComponent(roomId)}/messages/${encodeURIComponent(messageId)}`, { body }),
  deleteMessage: (roomId: string, messageId: string) =>
    call<Message>('DELETE', `/api/rooms/${encodeURIComponent(roomId)}/messages/${encodeURIComponent(messageId)}`),
  react: (roomId: string, messageId: string, reaction: MessageReaction, on: boolean) =>
    call<Message>(on ? 'PUT' : 'DELETE', `/api/rooms/${encodeURIComponent(roomId)}/messages/${encodeURIComponent(messageId)}/reactions/${reaction}`),
  attachmentLimits: () => call<Schemas['AttachmentLimits']>('GET', '/api/attachments/limits'),
  attachment: (id: string) => call<Attachment>('GET', `/api/attachments/${encodeURIComponent(id)}`),
  cancelAttachment: (id: string) => call<void>('DELETE', `/api/attachments/${encodeURIComponent(id)}`),
  upload: uploadAttachment,
  joinVoice: (roomId: string, signal?: AbortSignal) => call<VoiceCredentials>('POST', `/api/rooms/${encodeURIComponent(roomId)}/voice`, undefined, signal),
  knock: (roomId: string, visitorId: string) => call<void>('POST', `/api/rooms/${encodeURIComponent(roomId)}/knock`, { visitorId }),
  adminCreateRoom: (name: string, signal?: AbortSignal) => call<AdminRoom>('POST', '/api/admin/rooms', { name }, signal),
  adminRenameRoom: (id: string, name: string, signal?: AbortSignal) => call<AdminRoom>('PATCH', `/api/admin/rooms/${encodeURIComponent(id)}`, { name }, signal),
  adminRemoveRoom: (id: string, signal?: AbortSignal) => call<void>('DELETE', `/api/admin/rooms/${encodeURIComponent(id)}`, undefined, signal),
  adminRemovedRooms: (signal?: AbortSignal) => call<AdminRemovedRoomList>('GET', '/api/admin/removed-rooms', undefined, signal),
  /** Restores under its own name unless given another. */
  adminRestoreRoom: (id: string, name?: string, signal?: AbortSignal) => call<AdminRoom>('POST', `/api/admin/removed-rooms/${encodeURIComponent(id)}/restore`, name === undefined ? {} : { name }, signal),
  adminAccessLink: (signal?: AbortSignal) => call<Schemas['AdminAccessLink']>('GET', '/api/admin/link', undefined, signal).then((r) => r.link),
  adminRotateAccessLink: (signal?: AbortSignal) => call<Schemas['AdminAccessLink']>('POST', '/api/admin/link/rotate', undefined, signal).then((r) => r.link),
  adminInvitations: (signal?: AbortSignal) => call<Schemas['AdminInvitationList']>('GET', '/api/admin/invitations', undefined, signal).then((r) => r.invitations),
  adminCreateInvitation: (signal?: AbortSignal) => call<AdminNewInvitation>('POST', '/api/admin/invitations', undefined, signal),
  adminRevokeInvitation: (id: string, signal?: AbortSignal) => call<void>('DELETE', `/api/admin/invitations/${encodeURIComponent(id)}`, undefined, signal),
  adminAccounts: (signal?: AbortSignal) => call<Schemas['AdminAccountList']>('GET', '/api/admin/accounts', undefined, signal).then((r) => r.accounts),
  adminDisableAccount: (id: string, signal?: AbortSignal) => call<void>('POST', `/api/admin/accounts/${encodeURIComponent(id)}/disable`, undefined, signal),
  adminSetPrivateRooms: (id: string, allowed: boolean, signal?: AbortSignal) => call<void>(allowed ? 'PUT' : 'DELETE', `/api/admin/accounts/${encodeURIComponent(id)}/private-rooms`, undefined, signal),
  overseerPrivateRooms: (signal?: AbortSignal) => call<Schemas['AdminPrivateRoomList']>('GET', '/api/admin/private-rooms', undefined, signal).then((r) => r.rooms),
  overseerRemovePrivateRoom: (id: string, signal?: AbortSignal) => call<void>('DELETE', `/api/admin/private-rooms/${encodeURIComponent(id)}`, undefined, signal),
  overseerRoomLink: (id: string, signal?: AbortSignal) => call<RoomLink>('GET', `/api/admin/private-rooms/${encodeURIComponent(id)}/link`, undefined, signal),
  overseerReplaceRoomLink: (id: string, signal?: AbortSignal) => call<RoomLink>('POST', `/api/admin/private-rooms/${encodeURIComponent(id)}/link`, undefined, signal),
  overseerTakeRoomAccess: (id: string, signal?: AbortSignal) => call<Room>('POST', `/api/admin/private-rooms/${encodeURIComponent(id)}/access`, undefined, signal),
  overseerRemoveRoomAccess: (id: string, visitorId: string, signal?: AbortSignal) => call<void>('DELETE', `/api/admin/private-rooms/${encodeURIComponent(id)}/access/${encodeURIComponent(visitorId)}`, undefined, signal),
  overseerAllowRoomAccess: (id: string, visitorId: string, signal?: AbortSignal) => call<void>('DELETE', `/api/admin/private-rooms/${encodeURIComponent(id)}/blocked/${encodeURIComponent(visitorId)}`, undefined, signal),
  overseerRemovedPrivateRooms: (signal?: AbortSignal) => call<AdminRemovedPrivateRoomList>('GET', '/api/admin/removed-private-rooms', undefined, signal),
  overseerRestorePrivateRoom: (id: string, signal?: AbortSignal) => call<void>('POST', `/api/admin/removed-private-rooms/${encodeURIComponent(id)}/restore`, undefined, signal),
};
