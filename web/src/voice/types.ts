import type { CameraSettings } from './camera';
import type { ReactionId } from './reactions';
import type { ShareSettings } from './share';
import type { ShareStatsTrack } from './shareStats';
import type { MicTestMute } from './micTestMute';

export interface VoicePerson {
  /** Immutable connection identity. */
  id: string;
  /** Permanent person identity for profiles and appearance. */
  visitorId: string;
  name: string;
  local: boolean;
  muted: boolean;
  deafened: boolean;
  sharing: boolean;
  /** The shared screen's track once it can be shown; it arrives after `sharing`. */
  shareTrackId: string;
  /** Their screen share carries sound that this client can hear. */
  shareAudio: boolean;
  camera: boolean;
  /** Their camera's track once it can be shown; it arrives after `camera`. */
  cameraTrackId: string;
}

export interface VoiceSnapshot {
  status: 'idle' | 'joining' | 'connected' | 'reconnecting';
  /** The room whose voice this is. While moving, still the previous one. */
  roomId: string | null;
  joiningRoomId: string | null;
  /** When this room's voice was joined, on the performance clock. */
  joinedAt: number;
  people: VoicePerson[];
  /** Connection IDs of who is talking now. */
  speakers: string[];
  muted: boolean;
  deafened: boolean;
  /** In voice without a microphone: refused, or none exists. */
  listenOnly: boolean;
  /** Native playback needs a gesture before the current call can be heard. */
  audioBlocked: boolean;
  sharing: boolean;
  camera: boolean;
  /** The call is acquiring or replacing its local camera track. */
  cameraStarting?: boolean;
  quality: 'good' | 'poor' | 'lost' | 'unknown';
}

export const idleVoice: VoiceSnapshot = {
  status: 'idle', roomId: null, joiningRoomId: null, joinedAt: 0, people: [], speakers: [],
  muted: false, deafened: false, listenOnly: false, audioBlocked: false, sharing: false, camera: false, quality: 'unknown',
};

export type VoiceProblem =
  | 'room_full' | 'voice_unavailable' | 'name_taken' | 'visitor_required' | 'join_failed' | 'media_failed'
  | 'tab_taken' | 'removed' | 'lost' | 'mic_denied' | 'mic_missing' | 'share_failed'
  | 'camera_denied' | 'camera_missing' | 'camera_failed';

export type VoiceSound = 'join' | 'leave' | 'share';

export interface VoiceHost {
  onChange(snapshot: VoiceSnapshot): void;
  onProblem(problem: VoiceProblem): void;
  onSound(sound: VoiceSound): void;
  micId(): string;
  speakerId(): string;
  micProcessing(): { echoCancellation: boolean; noiseSuppression: boolean; autoGainControl: boolean };
  micGain(): number;
  joinMuted(): boolean;
  pushToTalk(): boolean;
  shareSettings(): ShareSettings;
  cameraSettings(): CameraSettings;
  volumeOf(connectionId: string): number;
  shareVolumeOf(connectionId: string): number;
}

/** Only the presentation and diagnostics surface used by Stage. */
export interface ShareTrack extends ShareStatsTrack {
  attach(element: HTMLVideoElement): unknown;
  detach(element: HTMLVideoElement): unknown;
}

export interface VoiceClient {
  readonly snapshot: VoiceSnapshot;
  join(roomId: string): Promise<void>;
  cancelJoin(): void;
  leave(): Promise<void>;
  end(): void;
  setMuted(muted: boolean): Promise<void>;
  toggleMute(): Promise<void>;
  toggleDeafen(): Promise<void>;
  toggleShare(): Promise<void>;
  shareTrack(connectionId: string): ShareTrack | null;
  toggleCamera(): Promise<void>;
  restartCamera(): Promise<void>;
  setCamera(deviceId: string): Promise<void>;
  cameraTrack(connectionId: string): ShareTrack | null;
  level(connectionId: string): number;
  retryAudio(): void;
  applyVolumes(): void;
  setMic(deviceId: string): Promise<void>;
  setSpeaker(deviceId: string): Promise<void>;
  applyMicProcessing(): Promise<void>;
  applyMicGain(): void;
  suspendMicForTest(): MicTestMute;
  /** Sends a reaction to everyone in voice and shows it on this client's own orb. */
  react(id: ReactionId): void;
}
