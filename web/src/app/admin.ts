import { api, ApiError, type AdminAccount, type AdminInvitation, type AdminPrivateRoom, type AdminRemovedPrivateRoomList, type AdminRemovedRoomList, type Room } from '../api/client';
import { AccountFlowError } from './accounts';
import { accessEnded, currentSessionEpoch, refreshMe } from './controller';
import { getState, type AppState } from './store';

export interface AdminData {
  rooms: Room[];
  link: string;
  invitations: AdminInvitation[];
  accounts: AdminAccount[];
  removed: AdminRemovedRoomList;
  /** Only for an overseer. */
  oversight?: Oversight;
}

export interface Oversight {
  rooms: AdminPrivateRoom[];
  removed: AdminRemovedPrivateRoomList;
}

export function isAdmin(s: Pick<AppState, 'accountSession'>): boolean {
  return s.accountSession?.kind === 'account' && s.accountSession.admin === true;
}

/** An overseer is an admin too; older servers leave the field out. */
export function isOverseer(s: Pick<AppState, 'accountSession'>): boolean {
  return isAdmin(s) && s.accountSession?.overseer === true;
}

/** The server, never a client clock, says when an admin must verify again. */
export function proofRequired(error: unknown): boolean {
  return error instanceof ApiError && error.code === 'recent_proof_required';
}

/**
 * Runs one admin request for the session it started in. An ended session ends
 * access as everywhere else; a withdrawn grant re-reads the session, which
 * takes the Admin tab away.
 */
export async function adminRequest<T>(request: () => Promise<T>): Promise<T> {
  const epoch = currentSessionEpoch();
  try {
    const result = await request();
    if (epoch !== currentSessionEpoch()) throw new AccountFlowError('stale');
    return result;
  } catch (error) {
    if (epoch !== currentSessionEpoch()) throw error instanceof AccountFlowError ? error : new AccountFlowError('stale', error);
    if (!accessEnded(error) && error instanceof ApiError && (error.code === 'admin_required' || error.code === 'overseer_required')) void refreshMe();
    throw error;
  }
}

/** Private rooms are their creators' own: the admin API answers 404 for them, and only an overseer lists them. */
export function loadAdmin(signal?: AbortSignal, overseer = false): Promise<AdminData> {
  return adminRequest(async () => {
    const [link, invitations, accounts, rooms, removed, oversight] = await Promise.all([
      api.adminAccessLink(signal), api.adminInvitations(signal), api.adminAccounts(signal), api.rooms(), api.adminRemovedRooms(signal),
      overseer ? Promise.all([api.overseerPrivateRooms(signal), api.overseerRemovedPrivateRooms(signal)]) : undefined,
    ]);
    return {
      link, invitations, accounts, removed, rooms: rooms.filter((room) => !room.private),
      ...(oversight ? { oversight: { rooms: oversight[0], removed: oversight[1] } } : {}),
    };
  });
}

/** The room list offers a new private room from the admin's own visitor, so a change to its own mark re-reads that. */
export async function setPrivateRooms(accountId: string, allowed: boolean): Promise<void> {
  await api.adminSetPrivateRooms(accountId, allowed);
  if (accountId === getState().visitor?.id) await refreshMe();
}

export type InvitationStatus = 'pending' | 'redeemed' | 'revoked' | 'expired';

export function invitationStatus(invitation: AdminInvitation, now = Date.now()): InvitationStatus {
  if (invitation.redeemed) return 'redeemed';
  if (invitation.revoked) return 'revoked';
  return Date.parse(invitation.expiresAt) <= now ? 'expired' : 'pending';
}
