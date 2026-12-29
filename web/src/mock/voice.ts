import { api, ApiError } from '../api/client';
import { JoinAttempt } from '../voice/join';
import { emitReaction, type ReactionId } from '../voice/reactions';
import { idleVoice, type VoiceHost, type VoiceSnapshot, type VoiceClient, type ShareTrack } from '../voice/types';
import { SyntheticShare } from './share';
import { MicTestMuting, type MicTestMute } from '../voice/micTestMute';
import { mockAction, mockState, refreshMockState, subscribeMockState } from './state';

/** Mock media needs no SDK download. */
export async function preloadVoice(): Promise<void> {}

/** Simulates media only. Joining and room moves still use the public HTTP API. */
export class VoiceSession implements VoiceClient {
  private grantId: string | null = null;
  private tracks = new Map<string, SyntheticShare>();
  private cameras = new Map<string, SyntheticShare>();
  private snap: VoiceSnapshot = idleVoice;
  private mutedBeforeDeaf = false;
  private readonly micTestMuting = new MicTestMuting();
  private operation = 0;
  private pendingJoin?: { attempt: JoinAttempt; previous: VoiceSnapshot['status']; previousGrant: string | null };
  private generation: number | null = null;
  private readonly unsubscribe: () => void;
  private readonly pagehide = () => this.end();

  constructor(private readonly host: VoiceHost) {
    this.unsubscribe = subscribeMockState(() => this.refresh());
    window.addEventListener('pagehide', this.pagehide);
  }
  get snapshot(): VoiceSnapshot { return this.snap; }

  async join(roomId: string): Promise<void> {
    if (this.snap.status === 'joining') return;
    const initial = mockState();
    if (!initial) { this.host.onProblem('join_failed'); return; }
    const attempt = new JoinAttempt();
    const pending = this.pendingJoin = { attempt, previous: this.snap.status, previousGrant: this.grantId };
    const work = this.joinRoom(roomId, initial, attempt);
    try {
      await attempt.waitFor(work);
    } catch {
      if (this.pendingJoin === pending) {
        this.cancelJoin();
        this.host.onProblem('join_failed');
      }
    } finally {
      if (this.pendingJoin === pending) this.pendingJoin = undefined;
    }
    // The mock also owns synthetic grants and releases them if HTTP wins the abort race.
    await work;
  }

  private async joinRoom(roomId: string, initial: NonNullable<ReturnType<typeof mockState>>, attempt: JoinAttempt): Promise<void> {
    const operation = ++this.operation;
    const generation = initial.generation;
    const previous = this.snap;
    this.set({ status: 'joining', joiningRoomId: roomId });
    const previousGrant = this.grantId;
    const previousGeneration = this.generation;
    let issuedGrant: string | null = null;
    try {
      const creds = await api.joinVoice(roomId, attempt.signal);
      issuedGrant = creds.grantId;
      if (operation === this.operation) {
        this.grantId = creds.grantId;
        this.generation = generation;
      }
      if (operation !== this.operation) {
        await this.release(generation, creds.grantId);
        return;
      }
      if (previousGrant && previousGeneration !== null) await this.release(previousGeneration, previousGrant);
      const state = await refreshMockState();
      if (operation !== this.operation) {
        await this.release(generation, creds.grantId);
        return;
      }
      if (state.instanceId !== initial.instanceId || state.generation !== generation) { await this.release(generation, creds.grantId); await this.close(); return; }
      this.generation = generation;
      const startMuted = this.host.pushToTalk() || (previous.status === 'idle' ? this.host.joinMuted() : this.snap.muted && !this.snap.listenOnly);
      const deafened = this.snap.deafened;
      const micDenied = !startMuted && !deafened && state.faults.micDenied;
      this.set({ status: 'connected', roomId, joiningRoomId: null, joinedAt: performance.now(), muted: startMuted || deafened || micDenied, listenOnly: micDenied, sharing: false, audioBlocked: state.faults.audioBlocked ?? false });
      this.host.onSound('join');
      if (micDenied) this.host.onProblem('mic_denied');
      this.refresh();
    } catch (error) {
      if (issuedGrant) await this.release(generation, issuedGrant);
      if (operation !== this.operation) return;
      if (issuedGrant) {
        this.close();
        this.host.onProblem('media_failed');
        return;
      }
      this.grantId = previousGrant;
      this.set({ status: previous.status, joiningRoomId: null });
      const code = error instanceof ApiError ? error.code : 'network';
      this.host.onProblem(code === 'room_full' || code === 'voice_unavailable' || code === 'name_taken' || code === 'visitor_required' ? code : 'join_failed');
    }
  }

  cancelJoin(): void {
    const pending = this.pendingJoin;
    if (!pending || this.snap.status !== 'joining') return;
    this.pendingJoin = undefined;
    pending.attempt.cancel();
    if (this.snap.roomId && this.grantId === pending.previousGrant) {
      this.operation++;
      this.set({ status: pending.previous, joiningRoomId: null });
      this.refresh();
    } else {
      void this.close();
    }
  }

  async leave(): Promise<void> {
    if (this.snap.roomId !== null) this.host.onSound('leave');
    await this.close();
  }
  end(): void { void this.close(); }
  dispose(): void { this.end(); this.unsubscribe(); window.removeEventListener('pagehide', this.pagehide); }

  async setMuted(muted: boolean): Promise<void> {
    if (this.micTestMuting.active) {
      if (muted) this.micTestMuting.keepMuted();
      return;
    }
    if (!this.snap.roomId || (!muted && (this.snap.status !== 'connected' || this.snap.deafened)) || muted === this.snap.muted) return;
    if (muted) this.set({ muted });
    else this.enableMic();
    this.refresh();
  }

  async toggleMute(): Promise<void> {
    if (this.micTestMuting.active) return;
    if (!this.snap.roomId) return;
    if (this.snap.deafened) await this.toggleDeafen();
    if (!this.snap.muted) this.set({ muted: true });
    else this.enableMic();
    this.refresh();
  }
  async toggleDeafen(): Promise<void> {
    if (!this.snap.roomId) return;
    if (!this.snap.deafened) {
      this.micTestMuting.keepMuted();
      this.mutedBeforeDeaf = this.snap.muted;
      this.set({ deafened: true, muted: true });
    } else {
      this.set({ deafened: false });
      if (!this.mutedBeforeDeaf && !this.host.pushToTalk()) this.enableMic();
    }
    this.refresh();
  }
  async toggleShare(): Promise<void> {
    if (!this.snap.roomId) return;
    if (!this.snap.sharing && mockState()?.faults.shareFailure) { this.host.onProblem('share_failed'); return; }
    this.set({ sharing: !this.snap.sharing });
    this.refresh();
  }
  shareTrack(visitorId: string): ShareTrack | null { return this.tracks.get(visitorId) ?? null; }
  async toggleCamera(): Promise<void> {
    if (!this.snap.roomId) return;
    this.set({ camera: !this.snap.camera });
    this.refresh();
  }
  async restartCamera(): Promise<void> {}
  async setCamera(_deviceId: string): Promise<void> {}
  cameraTrack(connectionId: string): ShareTrack | null { return this.cameras.get(connectionId) ?? null; }
  retryAudio(): void { if (this.snap.audioBlocked) this.set({ audioBlocked: false }); }
  applyVolumes(): void {}
  async setMic(_deviceId: string): Promise<void> {}
  async setSpeaker(_deviceId: string): Promise<void> {}
  async applyMicProcessing(): Promise<void> {}
  applyMicGain(): void {}
  suspendMicForTest(): MicTestMute {
    const grant = this.grantId;
    const restore = !!grant && !this.snap.muted;
    return this.micTestMuting.acquire(async () => {
      if (grant) { this.set({ muted: true }); this.refresh(); }
    }, restore ? async () => {
      if (this.grantId !== grant || this.snap.deafened) return;
      this.enableMic();
      this.refresh();
    } : undefined);
  }

  react(id: ReactionId): void {
    const self = this.snap.status === 'connected' && this.snap.people.find((p) => p.local);
    if (self) emitReaction(self.id, id);
  }

  level(visitorId: string): number {
    const person = this.snap.people.find((person) => person.id === visitorId);
    if (!person || person.muted || (!person.local && this.snap.deafened) || this.snap.status !== 'connected') return 0;
    const phase = [...visitorId].reduce((n, c) => n + c.charCodeAt(0), 0);
    return Math.max(0, Math.sin(performance.now() / 800 + phase)) * (0.4 + 0.2 * Math.sin(performance.now() / 90 + phase));
  }

  private enableMic(): void {
    if (this.micTestMuting.active) return;
    const denied = mockState()?.faults.micDenied ?? false;
    this.set({ muted: denied, listenOnly: denied });
    if (denied) this.host.onProblem('mic_denied');
  }
  private refresh(): void {
    const state = mockState();
    if (!state || !this.snap.roomId || this.snap.status === 'joining') return;
    if (state.generation !== this.generation || !state.visitor || state.voiceConnections[this.grantId ?? ''] !== this.snap.roomId) { this.close(); return; }
    const self = state.visitor;
    const people = [
      { id: this.grantId!, visitorId: self.id, name: self.name, local: true, muted: this.snap.muted, deafened: this.snap.deafened, sharing: this.snap.sharing, shareTrackId: '', shareAudio: false, camera: this.snap.camera, cameraTrackId: '' },
      ...[...(state.peers[this.snap.roomId] ?? []), ...Object.entries(state.voiceConnections).filter(([connectionId, roomId]) => connectionId !== this.grantId && roomId === this.snap.roomId).map(([connectionId]) => ({ connectionId, visitorId: self.id, name: self.name, muted: false, deafened: false, sharing: false, camera: false }))].map((p) => ({ id: p.connectionId, visitorId: p.visitorId, name: p.name, local: false, muted: p.muted, deafened: p.deafened, sharing: p.sharing, shareTrackId: '', shareAudio: p.sharing, camera: p.camera ?? false, cameraTrackId: '' })),
    ];
    const sharing = new Set(people.filter((p) => p.sharing).map((p) => p.id));
    for (const [id, track] of this.tracks) {
      if (!sharing.has(id)) { track.stop(); this.tracks.delete(id); }
    }
    for (const person of people) {
      if (!person.sharing) continue;
      let track = this.tracks.get(person.id);
      if (!track) {
        track = new SyntheticShare(person.name);
        this.tracks.set(person.id, track);
        if (!person.local) this.host.onSound('share');
      }
      person.shareTrackId = track.id;
    }
    const cameras = new Set(people.filter((p) => p.camera).map((p) => p.id));
    for (const [id, track] of this.cameras) if (!cameras.has(id)) { track.stop(); this.cameras.delete(id); }
    for (const person of people) if (person.camera) {
      let track = this.cameras.get(person.id);
      if (!track) { track = new SyntheticShare(person.name); this.cameras.set(person.id, track); }
      person.cameraTrackId = track.id;
    }
    this.set({ people, status: state.faults.voiceReconnecting ? 'reconnecting' : 'connected', quality: 'unknown' });
    this.set({ speakers: people.filter((p) => this.level(p.id) > 0.1).map((p) => p.id) });
  }
  private async release(generation: number, grantId: string): Promise<void> {
    await mockAction({ type: 'voice-disconnect', generation, connectionId: grantId }).catch(() => {});
  }
  private close(): Promise<void> {
    this.micTestMuting.reset();
    const pending = this.generation !== null && this.grantId ? this.release(this.generation, this.grantId) : Promise.resolve();
    this.pendingJoin?.attempt.cancel();
    this.pendingJoin = undefined;
    this.operation++;
    this.generation = null;
    this.grantId = null;
    for (const track of this.tracks.values()) track.stop();
    this.tracks.clear();
    this.stopCamera();
    this.snap = { ...idleVoice };
    this.host.onChange(this.snap);
    return pending;
  }
  private stopCamera(): void {
    for (const track of this.cameras.values()) track.stop();
    this.cameras.clear();
  }
  private set(patch: Partial<VoiceSnapshot>): void {
    this.snap = { ...this.snap, ...patch };
    this.host.onChange(this.snap);
  }
}
