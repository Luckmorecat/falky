import { type FormEvent, type ReactNode, useEffect, useId, useLayoutEffect, useRef, useState } from 'react';
import type { Room, RoomAccessList } from '../api/client';
import { changeRoomAccess, createPrivateRoom, replaceRoomLink, roomAccess, roomGoneText, roomLink, wipeRoom } from '../app/roomAccess';
import type { RoomGone } from '../app/store';
import { t } from '../strings';
import { Button } from './Button';
import { copyLink } from './copyLink';
import { Icon } from './Icon';
import './Dialog.css';
import './Forms.css';
import './PrivateRoom.css';

/** The day a private room is wiped if it stays unused, with the year when it is not this one. */
export function wipeDate(iso: string, withYear = false): string {
  const date = new Date(iso);
  const year = withYear || date.getFullYear() !== new Date().getFullYear();
  return new Intl.DateTimeFormat(t.locale, { day: 'numeric', month: 'long', ...(year ? { year: 'numeric' } : {}) }).format(date);
}

function RoomDialog({ open, label, onClose, children }: { open: boolean; label: string; onClose(): void; children: ReactNode }) {
  const dialog = useRef<HTMLDialogElement>(null);
  useLayoutEffect(() => {
    const el = dialog.current;
    if (!el) return;
    if (open && !el.open) el.showModal();
    else if (!open && el.open) el.close();
  }, [open]);
  return (
    <dialog ref={dialog} className="room-dialog confirm-dialog" aria-label={label}
      onCancel={(e) => { e.preventDefault(); onClose(); }}
      onClick={(e) => { if (e.target === e.currentTarget) onClose(); }}>
      {open && children}
    </dialog>
  );
}

/** The room link with a way to copy it; a browser without clipboard access selects it to copy by hand. */
export function LinkPlate({ url, label = t.privateRooms.roomLink }: { url: string; label?: string }) {
  const [copied, setCopied] = useState<'no' | 'yes' | 'by-hand'>('no');
  const input = useRef<HTMLInputElement>(null);
  const field = useId();
  useEffect(() => setCopied('no'), [url]);
  const copy = () => {
    void copyLink(url).then((done) => {
      setCopied(done ? 'yes' : 'by-hand');
      if (!done) input.current?.select();
    });
  };
  return (
    <div className="room-link">
      <label htmlFor={field}>{copied === 'by-hand' ? t.device.copyFallback : label}</label>
      <div className="room-link-plate">
        <input id={field} ref={input} readOnly value={url} onFocus={(e) => e.target.select()} />
        <Button onClick={copy}><Icon name={copied === 'yes' ? 'check' : 'copy'} />{copied === 'yes' ? t.device.copied : t.device.copy}</Button>
      </div>
    </div>
  );
}

/** For an account the operator allows: name a private room, then share its room link. */
export function CreatePrivateRoom({ open, onClose }: { open: boolean; onClose(): void }) {
  const [name, setName] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const [created, setCreated] = useState<{ name: string; link: string } | null>(null);
  useEffect(() => {
    if (open) return;
    setName(''); setError(''); setCreated(null); setBusy(false);
  }, [open]);

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    const chosen = name.trim();
    if (!chosen || busy) return;
    setBusy(true); setError('');
    const result = await createPrivateRoom(chosen);
    setBusy(false);
    if ('error' in result) setError(result.error);
    else setCreated({ name: chosen, link: result.link });
  };

  return (
    <RoomDialog open={open} label={created ? t.privateRooms.createdTitle : t.privateRooms.create} onClose={onClose}>
      {created ? <>
        <h2>{t.privateRooms.createdTitle}</h2>
        <p>{t.privateRooms.createdHint(created.name)}</p>
        <LinkPlate url={created.link} />
        <div className="room-dialog-actions">
          <Button autoFocus onClick={onClose}>{t.privateRooms.done}</Button>
        </div>
      </> : <form noValidate onSubmit={(e) => void submit(e)}>
        <h2>{t.privateRooms.create}</h2>
        <p>{t.privateRooms.createHint}</p>
        <label className="room-dialog-field">
          <span>{t.privateRooms.roomName}</span>
          <input autoFocus maxLength={32} autoComplete="off" value={name} onChange={(e) => { setName(e.target.value); setError(''); }} />
        </label>
        {error && <p className="field-err" role="alert">{error}</p>}
        <div className="room-dialog-actions">
          <Button onClick={onClose}>{t.account.cancel}</Button>
          <Button type="submit" className="room-dialog-go" disabled={busy || !name.trim()}>{t.privateRooms.createAction}</Button>
        </div>
      </form>}
    </RoomDialog>
  );
}

type PanelStep = 'about' | 'replace' | 'wipe';

/** Who has room access and who is blocked, for the room creator to remove or allow again. */
function AccessLists({ list, busy, onChange }: { list: RoomAccessList; busy: boolean; onChange(visitorId: string, change: 'remove' | 'allow'): void }) {
  return (
    <div className="room-people">
      <h3>{t.privateRooms.accessTitle}</h3>
      <ul>
        {list.access.map((holder) => (
          <li key={holder.visitorId} className="room-person">
            <span><strong>{holder.name}</strong><small>{holder.roomCreator ? t.privateRooms.roomCreatorMark : t.privateRooms.kinds[holder.kind]} · {t.privateRooms.since(wipeDate(holder.grantedAt))}</small></span>
            {!holder.roomCreator && <Button disabled={busy} aria-label={t.privateRooms.removeAccessLabel(holder.name)} onClick={() => onChange(holder.visitorId, 'remove')}>{t.privateRooms.removeAccess}</Button>}
          </li>
        ))}
      </ul>
      {list.blocked.length > 0 && <>
        <h3>{t.privateRooms.blockedTitle}</h3>
        <p>{t.privateRooms.blockedNote}</p>
        <ul>
          {list.blocked.map((identity) => (
            <li key={identity.visitorId} className="room-person">
              <span><strong>{identity.name}</strong><small>{t.privateRooms.kinds[identity.kind]} · {t.privateRooms.blockedSince(wipeDate(identity.blockedAt))}</small></span>
              <Button disabled={busy} aria-label={t.privateRooms.allowAgainLabel(identity.name)} onClick={() => onChange(identity.visitorId, 'allow')}>{t.privateRooms.allowAgain}</Button>
            </li>
          ))}
        </ul>
      </>}
    </div>
  );
}

/**
 * A private room's details: when it is wiped if unused, that overseers can see
 * it and, for its room creator, its room link, who has room access, and the two
 * actions that cannot be undone, each behind a confirmation that says what
 * will happen.
 */
function PrivateRoomPanel({ room, open, onClose }: { room: Room; open: boolean; onClose(): void }) {
  const [step, setStep] = useState<PanelStep>('about');
  const [link, setLink] = useState<string | null>(null);
  const [access, setAccess] = useState<RoomAccessList | null>(null);
  const [replaced, setReplaced] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const creator = !!room.isCreator;

  useEffect(() => {
    if (!open) { setStep('about'); setLink(null); setAccess(null); setReplaced(false); setError(''); setBusy(false); return; }
    if (!creator) return;
    const reading = new AbortController();
    void roomLink(room.id, reading.signal).then((result) => {
      if (reading.signal.aborted) return;
      if ('error' in result) setError(result.error);
      else setLink(result.link);
    });
    void roomAccess(room.id, reading.signal).then((result) => {
      if (reading.signal.aborted) return;
      if ('error' in result) setError(result.error);
      else setAccess(result.list);
    });
    return () => reading.abort();
  }, [open, creator, room.id]);

  const change = async (visitorId: string, how: 'remove' | 'allow') => {
    setBusy(true); setError('');
    const failure = await changeRoomAccess(room.id, visitorId, how);
    const result = await roomAccess(room.id);
    setBusy(false);
    if (failure) setError(failure);
    if ('list' in result) setAccess(result.list);
    else if (!failure) setError(result.error);
  };

  const replace = async () => {
    setBusy(true); setError('');
    const result = await replaceRoomLink(room.id);
    if ('error' in result) { setBusy(false); setError(result.error); return; }
    // Replacing the link ended every room guest's room access, so the list read on opening is stale.
    const next = await roomAccess(room.id);
    setBusy(false);
    setLink(result.link); setReplaced(true); setStep('about');
    if ('list' in next) setAccess(next.list);
    else { setAccess(null); setError(next.error); }
  };
  const wipe = async () => {
    setBusy(true); setError('');
    const failure = await wipeRoom(room.id);
    setBusy(false);
    if (failure) setError(failure);
    else onClose();
  };
  const back = () => { setStep('about'); setError(''); };

  return (
    <RoomDialog open={open} label={step === 'replace' ? t.privateRooms.replaceAsk : step === 'wipe' ? t.privateRooms.wipeAsk(room.name) : room.name} onClose={step === 'about' ? onClose : back}>
      {step === 'about' ? <>
        <p className="room-dialog-kicker"><Icon name="lock" />{t.privateRooms.privateRoom}</p>
        <h2>{room.name}</h2>
        {room.wipesAt && <p>{t.privateRooms.wipesOnHint(wipeDate(room.wipesAt, true))}</p>}
        <p>{t.privateRooms.overseerNotice}</p>
        {creator && <>
          <p>{replaced ? t.privateRooms.replaced : t.privateRooms.creatorHint}</p>
          {link && <LinkPlate url={link} />}
          {access && <AccessLists list={access} busy={busy} onChange={(visitorId, how) => void change(visitorId, how)} />}
        </>}
        {error && <p className="field-err" role="alert">{error}</p>}
        <div className="room-dialog-actions">
          {creator && <>
            <Button onClick={() => { setStep('replace'); setError(''); }}>{t.privateRooms.replaceLink}</Button>
            <Button variant="danger" onClick={() => { setStep('wipe'); setError(''); }}>{t.privateRooms.wipe}</Button>
          </>}
          <Button autoFocus={!creator} onClick={onClose}>{t.close}</Button>
        </div>
      </> : <>
        <h2>{step === 'replace' ? t.privateRooms.replaceAsk : t.privateRooms.wipeAsk(room.name)}</h2>
        <p>{step === 'replace' ? t.privateRooms.replaceBody : t.privateRooms.wipeBody}</p>
        {error && <p className="field-err" role="alert">{error}</p>}
        <div className="room-dialog-actions">
          <Button autoFocus disabled={busy} onClick={back}>{t.account.cancel}</Button>
          <Button variant="danger" disabled={busy} onClick={() => void (step === 'replace' ? replace() : wipe())}>
            {step === 'replace' ? t.privateRooms.replaceLink : t.privateRooms.wipeConfirm}
          </Button>
        </div>
      </>}
    </RoomDialog>
  );
}

/** Under the room's name: marks a private room and says when it is wiped if unused; opens its details. */
export function PrivateRoomBar({ room }: { room: Room }) {
  const [open, setOpen] = useState(false);
  const label = room.wipesAt ? t.privateRooms.wipesOn(wipeDate(room.wipesAt)) : t.privateRooms.privateRoom;
  return (
    <>
      <button type="button" className="room-private" aria-haspopup="dialog" aria-label={room.wipesAt ? `${t.privateRooms.privateRoom}: ${label}` : label} onClick={() => setOpen(true)}>
        <Icon name="lock" /><span>{label}</span>
      </button>
      <PrivateRoomPanel key={room.id} room={room} open={open} onClose={() => setOpen(false)} />
    </>
  );
}

/** Where a room would be, for a room guest with none left. */
export function RoomGoneNotice({ gone }: { gone: RoomGone | null }) {
  const text: { title: string; body?: string } = gone ? roomGoneText(gone) : { title: t.privateRooms.noRoomsTitle };
  return (
    <div className="stage-empty room-gone" role="status">
      <h2>{text.title}</h2>
      {text.body && <p>{text.body}</p>}
      <p>{t.privateRooms.noRoomsBody}</p>
    </div>
  );
}
