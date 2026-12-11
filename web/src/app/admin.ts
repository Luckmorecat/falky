import { api, ApiError, type AdminAccount, type AdminInvitation, type Room } from '../api/client';
import { AccountFlowError } from './accounts';
import { accessEnded, currentSessionEpoch, refreshMe } from './controller';
import { getState, type AppState } from './store';

export interface AdminData {
  rooms: Room[];
  link: string;
  invitations: AdminInvitation[];
  accounts: AdminAccount[];
}

export function isAdmin(s: Pick<AppState, 'accountSession'>): boolean {
  return s.accountSession?.kind === 'account' && s.accountSession.admin === true;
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
    if (!accessEnded(error) && error instanceof ApiError && error.code === 'admin_required') void refreshMe();
    throw error;
  }
}

/** Private rooms are their creators' own: the admin API answers 404 for them. */
export function loadAdmin(signal?: AbortSignal): Promise<AdminData> {
  return adminRequest(async () => {
    const [link, invitations, accounts, rooms] = await Promise.all([
      api.adminAccessLink(signal), api.adminInvitations(signal), api.adminAccounts(signal), api.rooms(),
    ]);
    return { link, invitations, accounts, rooms: rooms.filter((room) => !room.private) };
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
