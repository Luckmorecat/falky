import { createContext, lazy, Suspense, type ReactNode, type RefObject, useContext, useEffect, useLayoutEffect, useRef, useState, useSyncExternalStore } from 'react';
import { canSignInImmediately, loadClientCapabilities } from '../api/webauthn';
import { effectsReduced } from '../fx/ticker';
import { authenticate, cancelAccountFlow, completeEnrollment, recover, recoveryPhrase, register, type PendingEnrollment } from '../app/accounts';
import { enter, reconcileSession } from '../app/controller';
import { enterRoom, previewRoomLink, roomGoneText, type RoomLinkPreviewResult } from '../app/roomAccess';
import { clearEntryLinks, clearDeviceEntry, getDeviceEntry, getEntryLinks, subscribeEntryLinks, takeDeviceEntry } from '../app/entryLinks';
import { useApp } from '../app/store';
import { t } from '../strings';
import { Button } from './Button';
import { Icon } from './Icon';
import { Orb } from './Orb';
import { SwipeAction } from './SwipeAction';
import { DeviceLoading } from './DeviceLoading';
const DeviceReceiver = lazy(() => import('./DeviceSignIn').then(module => ({ default: module.DeviceReceiver })));
const DeviceScanner = lazy(() => import('./DeviceSignIn').then(module => ({ default: module.DeviceScanner })));
import { RecoveryWords, SaveRecoveryKit } from './RecoveryKit';
import './AccountFlow.css';
import './DeviceSignIn.css';

function DeviceDialogSurface({ dialog, delay = 0, children }: { dialog: RefObject<HTMLDialogElement | null>; delay?: number; children: ReactNode }) {
  useLayoutEffect(() => {
    const show = () => {
      const el = dialog.current;
      if (!el) return;
      if (!el.open) el.showModal();
      el.querySelector<HTMLElement>('h1, [role="status"]')?.focus();
    };
    if (!delay) { show(); return; }
    const timer = setTimeout(show, delay);
    return () => clearTimeout(timer);
  }, [dialog, delay]);
  return children;
}

type Step = 'welcome' | 'guest' | 'room' | 'register' | 'recover';
type Kit = { accountId: string; phrase: string; enrollment?: PendingEnrollment };
type AccountUI = {
  locked: boolean;
  deviceOpen: boolean;
  openDevice(): void;
  openScanner(): void;
  completeEntry(): void;
  entryOpen: boolean;
  openEntry(): void;
  run<T>(action: () => Promise<T>): Promise<T>;
  presentKit(accountId: string, phrase: string): void;
  step: Step;
  navigate(step: Step): void;
  exit(): void;
  error: string;
  attempt(action: () => Promise<void>): void;
  restore(): void;
  unknown: boolean;
  reportError(message: string): void;
  /** An immediate sign-in found no passkey on this device: a calm note, not an error. */
  notHere: boolean;
  /** Counts failed attempts, so the welcome orb can flinch at each one. */
  misses: number;
  signIn(immediate: boolean): void;
};
const Context = createContext<AccountUI | null>(null);
export function useAccountUI(): AccountUI { const value = useContext(Context); if (!value) throw new Error('AccountFlowProvider required'); return value; }

function errorCode(error: unknown): string | undefined {
  return error && typeof error === 'object' && 'code' in error ? String(error.code) : undefined;
}

/** Plays a short effect on an orb and settles when it ends; nothing to wait for where animations are missing. */
function play(el: Element | null | undefined, frames: Keyframe[], duration: number): Promise<void> {
  if (!el || typeof el.animate !== 'function') return Promise.resolve();
  const animation = el.animate(frames, { duration, easing: 'cubic-bezier(.2,.7,.2,1)' });
  return Promise.race([animation.finished.then(() => {}, () => {}), new Promise<void>(resolve => setTimeout(resolve, duration + 120))]);
}

/** The bright pulse when the passkey is accepted; a glow alone, without growth, for fewer effects. */
function pulse(el: Element | null | undefined): Promise<void> {
  return effectsReduced()
    ? play(el, [{ filter: 'brightness(1)' }, { filter: 'brightness(1.45)' }, { filter: 'brightness(1)' }], 420)
    : play(el, [
      { transform: 'scale(1)', filter: 'brightness(1)' },
      { transform: 'scale(1.16)', filter: 'brightness(1.6) saturate(1.15)', offset: .35 },
      { transform: 'scale(.98)', filter: 'brightness(1.1)', offset: .75 },
      { transform: 'scale(1)', filter: 'brightness(1)' },
    ], 560);
}

/** A small shake and dim when sign-in did not happen; only the dim for fewer effects. */
function flinch(el: Element | null | undefined): void {
  void (effectsReduced()
    ? play(el, [{ opacity: 1 }, { opacity: .55 }, { opacity: 1 }], 520)
    : play(el, [
      { transform: 'translateX(0)', opacity: 1 },
      { transform: 'translateX(-7px) rotate(-2deg)', opacity: .7, offset: .18 },
      { transform: 'translateX(6px) rotate(1.5deg)', offset: .4 },
      { transform: 'translateX(-3px)', offset: .62 },
      { transform: 'translateX(0)', opacity: 1 },
    ], 480));
}

export function accountError(error: unknown): string {
  const code = error && typeof error === 'object' && 'code' in error ? String(error.code) : 'other';
  if (code in t.account.errors) return t.account.errors[code as keyof typeof t.account.errors];
  if (code in t.errors) return t.errors[code as keyof typeof t.errors];
  return t.errors.other;
}

/** Owns once-only server material above both the entrance and lazy Settings. */
export function AccountFlowProvider({ children }: { children: ReactNode }) {
  const links = useSyncExternalStore(subscribeEntryLinks, getEntryLinks);
  const deviceEntry = useSyncExternalStore(subscribeEntryLinks, getDeviceEntry);
  const session = useApp(s => s.accountSession);
  const [device, setDevice] = useState<{ type: 'receiver' | 'scanner'; token?: string } | null>(null);
  const deviceDialog = useRef<HTMLDialogElement>(null);
  const phase = useApp(s => s.phase);
  const ready = phase === 'ready';
  // A room guest's session opens the access link itself, keeping its identity.
  const roomGuest = useApp(s => !!s.visitor?.roomGuest);
  useApp(s => s.settings.language);
  const [opened, setOpened] = useState(false);
  const [chosen, setChosen] = useState<Step | null>(null);
  const [busy, setBusy] = useState(false);
  const running = useRef(false);
  const [kit, setKit] = useState<Kit | null>(null);
  const [error, setError] = useState('');
  const [unknown, setUnknown] = useState(false);
  const [notHere, setNotHere] = useState(false);
  const [misses, setMisses] = useState(0);
  const busyOrb = useRef<HTMLSpanElement>(null);
  const dialog = useRef<HTMLDialogElement>(null);
  useEffect(() => { void loadClientCapabilities(); }, []);
  const locked = busy || !!kit;
  // With a session, a room link opens in place; only the entry screen asks for a name.
  const step = chosen ?? (links.recovery ? 'recover' : links.invitation ? 'register' : links.room && !ready ? 'room' : links.guest ? 'guest' : 'welcome');
  useEffect(() => {
    if (locked || unknown) return;
    const overlay = links.invitation || links.recovery || (links.guest && !roomGuest);
    if (overlay || (links.room && !ready)) setChosen(null);
    if (overlay && ready) setOpened(true);
  }, [links, ready, locked, unknown, roomGuest]);
  useEffect(() => () => { cancelAccountFlow(); clearEntryLinks(); clearDeviceEntry(); }, []);
  useEffect(() => {
    if (!deviceEntry || phase === 'loading' || busy || kit || unknown) return;
    if (deviceEntry.type === 'qr' && session?.kind !== 'account') {
      if (ready) setOpened(true);
      return;
    }
    const entry = takeDeviceEntry();
    if (entry) { setOpened(false); setDevice({ type: entry.type === 'link' ? 'receiver' : 'scanner', token: entry.token }); }
  }, [deviceEntry, session?.kind, phase, ready, busy, kit, unknown]);
  useLayoutEffect(() => {
    const el = deviceDialog.current;
    if (!el) return;
    if (!device && el.open) el.close();
  }, [device]);
  const modal = locked || (opened && ready);
  useLayoutEffect(() => {
    const el = dialog.current;
    if (!el) return;
    if (modal && !el.open) el.showModal();
    else if (!modal && el.open) el.close();
  }, [modal]);
  const run = async <T,>(action: () => Promise<T>): Promise<T> => {
    if (running.current) throw new Error('busy');
    running.current = true; setBusy(true);
    try { return await action(); }
    finally { running.current = false; setBusy(false); }
  };
  const finishEntry = (preserveDevice: boolean) => {
    if (locked || unknown) return;
    cancelAccountFlow(); clearEntryLinks(); if (!preserveDevice) clearDeviceEntry(); setChosen('welcome'); setOpened(false); setError(''); setUnknown(false); setNotHere(false);
  };
  const exit = () => finishEntry(false);
  const completeEntry = () => finishEntry(true);
  const closeDevice = () => { setDevice(null); clearDeviceEntry(); };
  const attempt = (action: () => Promise<void>) => {
    if (locked || unknown) return;
    setError('');
    void run(action).catch((err: unknown) => {
      setMisses(count => count + 1);
      const code = errorCode(err);
      if (code === 'outcome_unknown') { setUnknown(true); setError(t.account.unknown); }
      else if (code === 'not_here') setNotHere(true);
      else setError(accountError(err));
    });
  };
  // Synchronous from the gesture to the browser's prompt: the capability was read ahead of time.
  const signIn = (immediate: boolean) => {
    if (locked || unknown) return;
    const quick = immediate && canSignInImmediately();
    setNotHere(false);
    attempt(async () => {
      await authenticate(undefined, { immediate: quick, beforeAdopt: () => pulse(busyOrb.current?.querySelector('.orb')) });
      completeEntry();
    });
  };
  const ui: AccountUI = {
    locked: locked || !!device, deviceOpen: !!device, openDevice: () => { if (!locked) { clearDeviceEntry(); setDevice({ type: 'receiver' }); } }, openScanner: () => { if (!locked) setDevice({ type: 'scanner' }); }, completeEntry, entryOpen: opened, step, error, unknown, run, exit, reportError: setError, notHere, misses, signIn,
    openEntry: () => { if (!locked && !unknown) { setChosen(null); setOpened(true); setError(''); } },
    navigate: next => { if (!locked && !unknown) { setChosen(next); setError(''); setNotHere(false); } },
    presentKit: (accountId, phrase) => { setKit({ accountId, phrase }); },
    attempt,
    restore: () => {
      if (locked) return;
      setError('');
      void run(async () => { await reconcileSession(); clearEntryLinks(); setUnknown(false); setOpened(false); setChosen('welcome'); }).catch(err => setError(accountError(err)));
    },
  };
  const enroll = (value: PendingEnrollment) => setKit({ accountId: value.session.visitor.id, phrase: recoveryPhrase(value.recoveryCodes), enrollment: value });
  return <Context.Provider value={ui}>
    <EnrollmentContext.Provider value={enroll}>{children}
      <dialog ref={deviceDialog} className={`device-dialog${device?.type === 'scanner' ? ' device-dialog-scanner' : ''}`} aria-label={device?.type === 'scanner' ? t.device.scan : t.device.another} onCancel={e => { e.preventDefault(); closeDevice(); }}>
        {device && <Suspense key={`${device.type}:${device.token ?? ''}`} fallback={<DeviceDialogSurface dialog={deviceDialog} delay={150}><DeviceLoading scanner={device.type === 'scanner'} onClose={closeDevice} /></DeviceDialogSurface>}>
          <DeviceDialogSurface dialog={deviceDialog}>{device.type === 'scanner' ? <DeviceScanner token={device.token} onClose={closeDevice} /> : <DeviceReceiver token={device.token} onClose={closeDevice} />}</DeviceDialogSurface>
        </Suspense>}
      </dialog>
      <dialog ref={dialog} className="auth-dialog" aria-label={kit ? t.account.saveTitle : t.account.account}
        onCancel={e => { e.preventDefault(); if (!locked) exit(); }}
        onPointerDown={e => { if (e.target === e.currentTarget && !locked) exit(); }}>
        {opened && ready && <div hidden={locked}><AccountEntrance overlay /></div>}
        {kit ? <div className="auth-centre"><SaveRecoveryKit key={kit.phrase} accountId={kit.accountId} phrase={kit.phrase} busy={busy} onContinue={() => {
          if (!kit || running.current) return;
          void run(async () => { if (kit.enrollment) await completeEnrollment(kit.enrollment); setKit(null); setOpened(false); setChosen('welcome'); setError(''); }).catch(err => setError(accountError(err)));
        }} />{error && <p className="auth-error" role="alert">{error}</p>}</div>
          : busy ? <div className="auth-busy" role="status"><span ref={busyOrb} className="auth-orb-live"><Orb seed="entry" palette="sky" /></span><p>{t.account.busy}</p><p className="auth-field-note">{t.account.working}</p></div>
            : null}
      </dialog>
    </EnrollmentContext.Provider>
  </Context.Provider>;
}
const EnrollmentContext = createContext<(result: PendingEnrollment) => void>(() => {});

export function AccountEntrance({ overlay = false }: { overlay?: boolean }) {
  const ui = useAccountUI();
  const enroll = useContext(EnrollmentContext);
  const links = useSyncExternalStore(subscribeEntryLinks, getEntryLinks);
  const visitorName = useApp(s => s.visitor?.name ?? '');
  const phase = useApp(s => s.phase);
  const roomGone = useApp(s => s.roomGone);
  const [preview, setPreview] = useState<{ secret: string; result?: RoomLinkPreviewResult } | null>(null);
  const [previewTry, setPreviewTry] = useState(0);
  const [name, setName] = useState(visitorName);
  const [accountId, setAccountId] = useState('');
  const [words, setWords] = useState(Array<string>(12).fill(''));
  const [wordError, setWordError] = useState('');
  const heading = useRef<HTMLHeadingElement>(null);
  const voice = useRef<HTMLDivElement>(null);
  const seenMisses = useRef(ui.misses);
  useEffect(() => {
    if (ui.misses === seenMisses.current) return;
    seenMisses.current = ui.misses;
    flinch(voice.current?.querySelector('.orb'));
  }, [ui.misses]);
  useEffect(() => { heading.current?.focus(); if (ui.step !== 'recover') { setWords(Array<string>(12).fill('')); setAccountId(''); setWordError(''); } }, [ui.step]);
  const roomSecret = ui.step === 'room' ? links.room : undefined;
  useEffect(() => {
    if (!roomSecret) return;
    const reading = new AbortController();
    setPreview({ secret: roomSecret });
    void previewRoomLink(reading.signal).then(result => { if (!reading.signal.aborted) setPreview({ secret: roomSecret, result }); });
    return () => reading.abort();
  }, [roomSecret, previewTry]);
  // Only a link the server refused is shown as not working; any other failure keeps the link to try again.
  const room = preview && preview.secret === roomSecret ? preview.result : undefined;
  const roomName = room && 'name' in room ? room.name : undefined;
  const roomInvalid = !!room && 'invalid' in room;
  const roomProblem = room && 'problem' in room ? room.problem : undefined;
  const title = ui.step === 'guest' ? t.enterTitle : ui.step === 'room' ? roomName ?? (roomInvalid ? t.privateRooms.entryInvalidTitle : roomProblem ? t.privateRooms.linkFailed : t.privateRooms.privateRoom) : ui.step === 'register' ? t.account.invitation : ui.step === 'recover' ? t.account.recoveryTitle : t.account.welcome;
  const hint = ui.step === 'guest' ? t.account.guestHint : ui.step === 'room' ? roomInvalid ? t.privateRooms.invalidLink : roomProblem ? t.errors[roomProblem] : roomName ? t.privateRooms.entryHint : t.privateRooms.entryChecking : ui.step === 'register' ? t.account.registerHint : ui.step === 'recover' ? links.recovery ? t.account.operatorHint : t.account.recoveryHint : t.account.welcomeHint;
  // A room guest whose last private room went is told so where they land: the entry screen.
  const gone = roomGone && ui.step === 'welcome' && (phase === 'revoked' || phase === 'entry') ? roomGoneText(roomGone) : null;
  return <div className={overlay ? 'auth-layout' : 'screen auth-screen'}><div className={`auth-centre auth-step-${ui.step}`}>
    {!overlay && <div className="auth-topbar"><span className="mark">falky</span></div>}
    <div ref={voice} className="auth-voice"><Orb seed="entry" palette="sky" /></div>
    <section className="auth-content">
      {(overlay || ui.step !== 'welcome' || getDeviceEntry()?.type === 'qr') && <button type="button" className="auth-back" disabled={ui.locked || ui.unknown} onClick={ui.exit}>{overlay ? t.account.returnApp : getDeviceEntry()?.type === 'qr' ? t.account.cancel : t.account.chooseAccess}</button>}
      <div className="auth-heading">{ui.step === 'room' && roomName && <p className="auth-kicker"><Icon name="lock" />{t.privateRooms.privateRoom}</p>}<h1 ref={heading} tabIndex={-1}>{title}</h1><p>{hint}</p></div>
      {getDeviceEntry()?.type === 'qr' && <p className="device-note" role="status">{t.device.authResume}</p>}
      {gone ? <p className="auth-field-note auth-room-gone" role="status"><strong>{gone.title}</strong> {gone.body}</p>
        : (phase === 'revoked' || phase === 'noaccess') && <p className="auth-field-note">{t.account.ended}</p>}
      {ui.step === 'welcome' ? <div className="auth-actions">
        <SwipeAction label={t.account.signIn} tap disabled={ui.locked || ui.unknown} onAction={() => ui.signIn(!ui.notHere)} />
        {ui.notHere
          ? <div className="auth-note" role="status"><p>{t.account.notHere}</p><Button disabled={ui.locked || ui.unknown} onClick={() => ui.signIn(false)}>{t.account.otherKey}</Button></div>
          : <p className="auth-field-note">{t.account.passkeyHint}</p>}
        <button className={`device-choice${ui.notHere ? ' device-choice-lead' : ''}`} disabled={ui.locked || ui.unknown} onClick={ui.openDevice}><span><strong>{t.device.another}</strong><small>{t.device.anotherHint}</small></span><span className="device-choice-go" aria-hidden="true"><svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.2" strokeLinecap="round" strokeLinejoin="round"><path d="M5 12h13M13 6l6 6-6 6" /></svg></span></button>
        <button className="auth-text" disabled={ui.locked || ui.unknown} onClick={() => ui.navigate('recover')}>{t.account.recover}</button>
        <p className="auth-invite">{t.account.invitationHint}</p>
      </div> : ui.step === 'room' && !roomName ? roomProblem ? <div className="auth-actions">
        <Button variant="primary" disabled={ui.locked || ui.unknown} onClick={() => setPreviewTry(n => n + 1)}>{t.retry}</Button>
      </div> : null : <form className="auth-fields" noValidate onSubmit={e => {
        e.preventDefault();
        if (ui.step === 'guest' && name.trim()) ui.attempt(async () => { const error = await enter(name.trim()); if (error) { setWordError(error); return; } ui.exit(); });
        if (ui.step === 'room' && name.trim() && roomSecret) ui.attempt(async () => {
          const result = await enterRoom(name.trim());
          if (result && 'invalid' in result) { setPreview({ secret: roomSecret, result }); return; }
          if (result) { setWordError(result.error); return; }
          ui.exit();
        });
        if (ui.step === 'register' && name.trim() && links.invitation) ui.attempt(async () => enroll(await register(links.invitation!, name.trim())));
        if (ui.step === 'recover') {
          if (!links.recovery && (!accountId.trim() || words.some(word => !word || /\s/.test(word)))) { setWordError(t.account.wordsError); return; }
          ui.attempt(async () => enroll(await recover(links.recovery?.accountId ?? accountId.trim(), links.recovery?.proof ?? words.join(' '))));
        }
      }}>
        {(ui.step === 'register' || ui.step === 'guest' || ui.step === 'room') && <label>{t.name}<input maxLength={32} autoComplete="off" value={name} onChange={e => { setName(e.target.value); setWordError(''); }} /></label>}
        {ui.step === 'recover' && <>
          {!links.recovery && <><label>{t.account.accountId}<input autoComplete="off" autoCapitalize="none" spellCheck={false} value={accountId} onChange={e => setAccountId(e.target.value)} /></label><RecoveryWords words={words} onChange={next => { setWords(next); setWordError(''); }} onError={setWordError} /></>}
          <p className="auth-field-note">{t.account.replacementWarning}</p>
        </>}
        <Button variant="primary" type="submit" disabled={ui.locked || ui.unknown || ((ui.step === 'guest' || ui.step === 'register' || ui.step === 'room') && !name.trim()) || (ui.step === 'recover' && !links.recovery && (!accountId.trim() || words.some(word => !word)))}>{ui.step === 'guest' ? t.account.guestEnter : ui.step === 'room' ? t.privateRooms.enterRoom : ui.step === 'register' ? t.account.register : t.account.replace}</Button>
        {ui.step === 'room' && <button type="button" className="auth-text" disabled={ui.locked || ui.unknown} onClick={() => ui.attempt(async () => { await authenticate(); ui.completeEntry(); })}>{t.account.signIn}</button>}
      </form>}
      {(ui.error || wordError) && <p className="auth-error" role="alert">{ui.error || wordError}</p>}
      {ui.unknown && <Button onClick={ui.restore} disabled={ui.locked}>{t.account.restore}</Button>}
    </section>
  </div></div>;
}
