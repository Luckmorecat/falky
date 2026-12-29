/** Dev-only simulator protocol. Public API responses retain the generated contract. */
import type { components } from '../src/api/schema.gen';
export type Schema = components['schemas'];
export const scenarios = ['populated', 'account', 'entry', 'quiet', 'remote-share', 'same-person', 'signed-out', 'private-room', 'room-guest', 'room-link', 'admin', 'overseer'] as const;
export type Scenario = (typeof scenarios)[number];
export interface MockPeer {
  connectionId: string;
  camera?: boolean;
  visitorId: string;
  name: string;
  muted: boolean;
  deafened: boolean;
  sharing: boolean;
}
export interface MockFaults {
  send: 'none' | 'fail' | 'lost-response';
  colourSave: 'none' | 'fail';
  colourDelayMs: number;
  colourResponseDelayMs: number;
  delayMs: number;
  liveDisconnected: boolean;
  roomFull: string | null;
  micDenied: boolean;
  scannerError?: 'NotAllowedError' | 'NotFoundError' | 'NotReadableError' | 'DecodeError' | '';
  scannerDelayMs?: number;
  shareFailure: boolean;
  voiceReconnecting: boolean;
  audioBlocked?: boolean;
}
/** A private room's side of the mock: who made it, its room link, and who has room access. */
export interface MockPrivateRoom {
  roomId: string;
  creatorId: string;
  secret: string;
  link: string;
  /** Identities with room access, the room creator included, in the order they gained it. */
  access: string[];
  createdAt: string;
  /** When each identity gained room access; one missing gained it when the room was created. */
  grantedAt: Record<string, string>;
  /** Identities whose room access was removed; the room link no longer lets them in. */
  blocked: { visitorId: string; at: string }[];
}
export interface MockState {
  instanceId: string;
  generation: number;
  revision: number;
  scenario: Scenario;
  scenarios: readonly Scenario[];
  visitor: Schema['Visitor'] | null;
  /** Connected mock media, independent of production grant authorization. */
  voiceConnections: Record<string, string>;
  /** Every room, ordinary and private; the API lists only those the caller may see. */
  rooms: Schema['Room'][];
  privateRooms: MockPrivateRoom[];
  peers: Record<string, MockPeer[]>;
  faults: MockFaults;
  accessLink: string;
}
/** Generation is required for asynchronous browser voice operations. */
export type MockAction =
  | { type: 'device-fault'; fault: 'none' | 'rate-limited' | 'finish-lost' }
  | { type: 'device-expire'; requestId?: string; linkId?: string }
  | { type: 'account-fault'; fault: 'none' | 'finish-expired' | 'finish-lost' | 'regenerate-lost' | 'last-passkey' | 'invalid-proof' }
  | { type: 'expire-proof' }
  | { type: 'colour'; visitorId: string; palette: Schema['PaletteName'] }
  | { type: 'message'; roomId: string; body?: string; authorName?: string; images?: number }
  | { type: 'expire-attachments'; roomId: string }
  | { type: 'participants'; roomId: string; participants: MockPeer[] }
  | { type: 'faults'; faults: Partial<MockFaults> }
  | { type: 'name-conflict'; active: boolean }
  | { type: 'revoke' }
  | { type: 'voice-disconnect'; generation: number; connectionId: string }
  | { type: 'knock'; roomId: string; name: string }
  /** Someone else's private room that this session's identity gains room access to, as if by a room link opened elsewhere. */
  | { type: 'private-room'; name: string }
  /** The room creator replaces the room link, or wipes the room, from elsewhere. */
  | { type: 'replace-room-link'; roomId: string }
  | { type: 'wipe-room'; roomId: string }
  /** An admin, or for a private room an overseer, removes the room from elsewhere. */
  | { type: 'remove-room'; roomId: string }
  /** The room creator removes this session's identity's room access from elsewhere. */
  | { type: 'remove-access'; roomId: string };
