import { type FormEvent, useCallback, useEffect, useId, useRef, useState } from 'react';
import { api, ApiError, type AdminAccount, type AdminInvitation, type AdminInvitationRedemption, type AdminNewInvitation, type AdminPrivateRoom, type AdminRemovedRoomList, type Room } from '../api/client';
import { reauthenticate } from '../app/accounts';
import { adminRequest, invitationStatus, isOverseer, loadAdmin, proofRequired, setPrivateRooms, type AdminData, type Oversight } from '../app/admin';
import { gainRoom } from '../app/roomAccess';
import { useApp } from '../app/store';
import { t } from '../strings';
import { accountError, useAccountUI } from './AccountFlow';
import { Button } from './Button';
import { Icon } from './Icon';
import { LinkPlate } from './PrivateRoom';
import { SettingsGroup } from './SettingsParts';
import { ApproximateLocation, locationName } from './SignInRequestDetails';
import { Toggle } from './Toggle';
import './AccountFlow.css';
import './AccountPanel.css';
import './AdminPanel.css';
import './Forms.css';

function adminError(error: unknown): string {
  const code = error && typeof error === 'object' && 'code' in error ? String(error.code) : '';
  switch (code) {
    case 'invalid_name': return t.privateRooms.invalidName;
    case 'name_taken': return t.admin.nameTaken;
    case 'room_not_found': return t.admin.roomGone;
    case 'invitation_not_found': return t.admin.invitationGone;
    case 'account_not_found': return t.admin.accountGone;
    case 'account_is_admin': return t.admin.accountIsAdmin;
    case 'admin_required': return t.admin.notAdmin;
    case 'overseer_required': return t.admin.notOverseer;
    case 'identity_is_room_creator': return t.privateRooms.creatorKept;
    case 'room_access_not_found': return t.privateRooms.accessGone;
    default: return accountError(error);
  }
}

const day = (at: string) => new Date(at).toLocaleDateString(t.locale, { day: 'numeric', month: 'long', year: 'numeric' });

/** Runs one admin change; answers whether it was made. A proof refusal is the panel's to handle. */
type Act = (action: () => Promise<unknown>, onError: (message: string) => void) => Promise<boolean>;

/**
 * Admin settings behind a recent passkey proof. When the server asks for one,
 * the content stays mounted but hidden behind the verify step, so a draft or a
 * once-shown invitation link survives verification; the refused change is
 * never repeated on the admin's behalf.
 */
export function AdminPanel({ active }: { active: boolean }) {
  const ui = useAccountUI();
  const [data, setData] = useState<AdminData | null>(null);
  const [proof, setProof] = useState<'first' | 'again' | null>(null);
  const [loadError, setLoadError] = useState('');
  const [verifyError, setVerifyError] = useState('');
  const [notice, setNotice] = useState('');
  const [pending, setPending] = useState(false);
  const overseer = useApp(isOverseer);
  const alive = useRef(true);
  const generation = useRef(0);
  useEffect(() => { alive.current = true; return () => { alive.current = false; }; }, []);

  const load = useCallback(async (signal?: AbortSignal) => {
    const run = ++generation.current;
    try {
      const next = await loadAdmin(signal, overseer);
      if (!alive.current || run !== generation.current) return;
      setData(next); setProof(null); setLoadError('');
    } catch (err) {
      if (!alive.current || run !== generation.current || signal?.aborted) return;
      if (proofRequired(err)) { setProof(current => current ?? 'first'); setLoadError(''); }
      else setLoadError(`${t.admin.loadFailed} ${adminError(err)}`);
    }
  }, [overseer]);

  useEffect(() => {
    if (!active || ui.entryOpen) return;
    const abort = new AbortController();
    void load(abort.signal);
    return () => abort.abort();
  }, [active, ui.entryOpen, load]);

  const act: Act = async (action, onError) => {
    setNotice(''); setPending(true);
    try {
      await adminRequest(action);
      if (alive.current) await load();
      return true;
    } catch (err) {
      if (!alive.current) return false;
      if (proofRequired(err)) setProof('again');
      else { onError(adminError(err)); await load(); }
      return false;
    } finally { if (alive.current) setPending(false); }
  };

  const verify = () => {
    const again = proof === 'again';
    setVerifyError('');
    void ui.run(() => reauthenticate()).then(async () => {
      if (!alive.current) return;
      setProof(null);
      if (again) setNotice(t.admin.notMade);
      await load();
    }, (err: unknown) => { if (alive.current) setVerifyError(accountError(err)); });
  };

  const disabled = pending || ui.locked;
  return <div className="set-stack admin-panel">
    {proof && <SettingsGroup title={t.admin.verifyTitle} note={t.admin.verifyHint}>
      <div className="account-row">
        <p className="set-note">{proof === 'again' ? t.admin.verifyAgain : t.admin.verifyBody}</p>
        <Button disabled={ui.locked} onClick={verify}><Icon name="key" /><span className="tx">{t.admin.verify}</span></Button>
      </div>
      {verifyError && <p className="auth-error admin-error" role="alert">{verifyError}</p>}
    </SettingsGroup>}
    {loadError && <div className="account-error"><p className="auth-error" role="alert">{loadError}</p><Button disabled={disabled} onClick={() => { setLoadError(''); void load(); }}>{t.admin.reload}</Button></div>}
    {data && <div className="set-stack" hidden={!!proof}>
      {notice && <p className="set-note" role="status">{notice}</p>}
      <RoomsGroup rooms={data.rooms} restoreDays={data.removed.restoreDays} disabled={disabled} act={act} />
      <RemovedRoomsGroup removed={data.removed} disabled={disabled} act={act} />
      <AccessLinkGroup link={data.link} disabled={disabled} act={act} />
      <InvitationsGroup active={active} invitations={data.invitations} disabled={disabled} act={act} />
      <AccountsGroup accounts={data.accounts} disabled={disabled} act={act} />
      {data.oversight && <OversightGroups oversight={data.oversight} disabled={disabled} act={act} />}
    </div>}
  </div>;
}

function RoomsGroup({ rooms, restoreDays, disabled, act }: { rooms: Room[]; restoreDays: number; disabled: boolean; act: Act }) {
  const [name, setName] = useState('');
  const [error, setError] = useState('');
  const field = useId();
  const create = (e: FormEvent) => {
    e.preventDefault();
    if (disabled) return;
    setError('');
    void act(() => api.adminCreateRoom(name), setError).then(done => { if (done) setName(''); });
  };
  return <SettingsGroup title={t.admin.rooms} note={t.admin.roomsNote}>
    {rooms.length === 0 && <div className="account-row"><p className="set-note">{t.admin.noRooms}</p></div>}
    {rooms.map(room => <RoomRow key={room.id} room={room} restoreDays={restoreDays} disabled={disabled} act={act} />)}
    <form className="account-add" onSubmit={create}>
      <label htmlFor={field}>{t.admin.newRoom}</label>
      <input id={field} autoComplete="off" value={name} aria-invalid={!!error} aria-describedby={error ? `${field}-error` : undefined} onChange={e => { setName(e.target.value); setError(''); }} />
      {error && <p id={`${field}-error`} className="field-err" role="alert">{error}</p>}
      <div className="account-actions"><Button type="submit" disabled={disabled || !name.trim()}><Icon name="plus" /><span className="tx">{t.admin.createRoom}</span></Button></div>
    </form>
  </SettingsGroup>;
}

function RoomRow({ room, restoreDays, disabled, act }: { room: Room; restoreDays: number; disabled: boolean; act: Act }) {
  const [editing, setEditing] = useState(false);
  const [name, setName] = useState(room.name);
  const [removing, setRemoving] = useState(false);
  const [error, setError] = useState('');
  const field = useId();
  if (!editing) return <>
    <div className="account-row">
      <strong>{room.name}</strong>
      {!removing && <span className="account-actions">
        <Button disabled={disabled} aria-label={`${t.admin.rename}: ${room.name}`} onClick={() => { setName(room.name); setError(''); setEditing(true); }}><Icon name="edit" /><span className="tx">{t.admin.rename}</span></Button>
        <Button disabled={disabled} aria-label={`${t.admin.remove}: ${room.name}`} onClick={() => setRemoving(true)}>{t.admin.remove}</Button>
      </span>}
    </div>
    {removing && <RemoveRoom name={room.name} body={t.admin.removeBody(restoreDays)} disabled={disabled} act={act} remove={() => api.adminRemoveRoom(room.id)} onCancel={() => setRemoving(false)} />}
  </>;
  const save = (e: FormEvent) => {
    e.preventDefault();
    if (disabled) return;
    setError('');
    void act(() => api.adminRenameRoom(room.id, name), setError).then(done => { if (done) setEditing(false); });
  };
  return <form className="account-add" onSubmit={save}>
    <label htmlFor={field}>{t.admin.renameLabel(room.name)}</label>
    <input id={field} autoComplete="off" autoFocus value={name} aria-invalid={!!error} aria-describedby={error ? `${field}-error` : undefined} onChange={e => { setName(e.target.value); setError(''); }} />
    {error && <p id={`${field}-error`} className="field-err" role="alert">{error}</p>}
    <div className="account-actions"><Button type="submit" disabled={disabled || !name.trim()}>{t.admin.save}</Button><Button disabled={disabled} onClick={() => setEditing(false)}>{t.admin.cancel}</Button></div>
  </form>;
}

function AccessLinkGroup({ link, disabled, act }: { link: string; disabled: boolean; act: Act }) {
  const [confirm, setConfirm] = useState(false);
  const [rotated, setRotated] = useState<string | null>(null);
  const [error, setError] = useState('');
  const rotate = () => {
    setError('');
    let fresh: string | undefined;
    void act(async () => { fresh = await api.adminRotateAccessLink(); }, setError).then(done => { setConfirm(false); setRotated(done && fresh ? fresh : null); });
  };
  return <SettingsGroup title={t.admin.accessLink} note={t.admin.accessLinkNote}>
    <div className="admin-plate"><LinkPlate url={rotated ?? link} label={t.admin.accessLink} /></div>
    {rotated && <p className="set-note admin-status" role="status">{t.admin.rotated}</p>}
    {!confirm
      ? <div className="account-row"><span /><Button disabled={disabled} onClick={() => { setRotated(null); setConfirm(true); }}><Icon name="retry" /><span className="tx">{t.admin.rotate}</span></Button></div>
      : <div className="account-row admin-confirm">
          <div><strong>{t.admin.rotateAsk}</strong><p className="set-note">{t.admin.rotateBody}</p></div>
          <span className="account-actions"><Button variant="primary" disabled={disabled} onClick={rotate}>{t.admin.rotateConfirm}</Button><Button disabled={disabled} onClick={() => setConfirm(false)}>{t.admin.cancel}</Button></span>
        </div>}
    {error && <p className="field-err admin-status" role="alert">{error}</p>}
  </SettingsGroup>;
}

function InvitationsGroup({ active, invitations, disabled, act }: { active: boolean; invitations: AdminInvitation[]; disabled: boolean; act: Act }) {
  const [created, setCreated] = useState<AdminNewInvitation | null>(null);
  const [error, setError] = useState('');
  const listed = created && invitations.find(invitation => invitation.id === created.id);
  // Only the server's word drops the once-shown link: a fast browser clock could otherwise call a new invitation expired.
  const createdGone = !active || (!!listed && (listed.redeemed || listed.revoked));
  useEffect(() => { if (createdGone) setCreated(null); }, [createdGone]);
  const create = () => {
    setError('');
    let invitation: AdminNewInvitation | undefined;
    void act(async () => { invitation = await api.adminCreateInvitation(); }, setError).then(done => { if (done && invitation) setCreated(invitation); });
  };
  const sorted = [...invitations].sort((a, b) => b.createdAt.localeCompare(a.createdAt));
  return <SettingsGroup title={t.admin.invitations} note={t.admin.invitationsNote}>
    {created && !createdGone && <div className="admin-plate">
      <LinkPlate url={created.link} label={t.admin.invitationLink} />
      <p className="set-note" role="status">{t.admin.invitationOnce}</p>
    </div>}
    {sorted.length === 0 && <div className="account-row"><p className="set-note">{t.admin.noInvitations}</p></div>}
    {sorted.map(invitation => {
      const status = invitationStatus(invitation);
      const by = invitation.redemption;
      return <div className="account-row" key={invitation.id}>
        <div>
          <strong>{by?.accountName ? t.admin.redeemedBy(by.accountName) : t.admin.status[status]}</strong>
          <p className="set-note">{by ? t.admin.invitationRedeemed(day(invitation.createdAt), day(by.at)) : t.admin.invitationDates(day(invitation.createdAt), day(invitation.expiresAt))}</p>
          {by && <Redeemer by={by} />}
        </div>
        {status === 'pending' && <Button disabled={disabled} aria-label={t.admin.revokeLabel(day(invitation.createdAt))} onClick={() => { setError(''); void act(() => api.adminRevokeInvitation(invitation.id), setError); }}>{t.admin.revoke}</Button>}
      </div>;
    })}
    <div className="account-row"><span /><Button disabled={disabled} onClick={create}><Icon name="plus" /><span className="tx">{t.admin.createInvitation}</span></Button></div>
    {error && <p className="field-err admin-status" role="alert">{error}</p>}
  </SettingsGroup>;
}

/** The account an invitation registered and where it registered from, as far as the server knows them. */
function Redeemer({ by }: { by: AdminInvitationRedemption }) {
  const place = locationName(by.location, t.locale);
  return <>
    {by.accountId && <p className="set-note admin-redeemer-id">{t.account.accountId} <bdi>{by.accountId}</bdi></p>}
    {(place || by.ip) && <p className="set-note admin-redeemer-from">
      {place && <ApproximateLocation place={place} />}
      {place && by.ip && ' · '}
      {by.ip && <bdi>{by.ip}</bdi>}
    </p>}
  </>;
}

function AccountsGroup({ accounts, disabled, act }: { accounts: AdminAccount[]; disabled: boolean; act: Act }) {
  return <SettingsGroup title={t.admin.accounts}>
    {accounts.length === 0 && <div className="account-row"><p className="set-note">{t.admin.noAccounts}</p></div>}
    {accounts.map(account => <AccountRow key={account.id} account={account} disabled={disabled} act={act} />)}
  </SettingsGroup>;
}

function AccountRow({ account, disabled, act }: { account: AdminAccount; disabled: boolean; act: Act }) {
  const [confirm, setConfirm] = useState(false);
  const [error, setError] = useState('');
  const marks = [
    account.overseer === true ? t.admin.overseerMark : account.admin && t.admin.adminMark,
    account.disabled && t.admin.disabledMark,
    account.disabled && account.privateRooms && t.admin.privateRooms,
  ].filter(Boolean).join(' · ');
  const mayDisable = !account.admin && !account.disabled;
  return <div className="admin-account">
    <div className="account-row">
      <div><strong>{account.name}</strong>{marks && <p className="set-note">{marks}</p>}</div>
      {mayDisable && !confirm && <Button disabled={disabled} onClick={() => { setError(''); setConfirm(true); }}>{t.admin.disable}</Button>}
    </div>
    {mayDisable && confirm && <div className="account-row admin-confirm">
      <div><strong>{t.admin.disableAsk(account.name)}</strong><p className="set-note">{t.admin.disableBody}</p></div>
      <span className="account-actions">
        <Button variant="primary" disabled={disabled} onClick={() => { setError(''); void act(() => api.adminDisableAccount(account.id), setError).then(() => setConfirm(false)); }}>{t.admin.disableConfirm}</Button>
        <Button disabled={disabled} onClick={() => setConfirm(false)}>{t.admin.cancel}</Button>
      </span>
    </div>}
    {!account.disabled && <div className="admin-toggle">
      <Toggle label={t.admin.privateRooms} aria-label={t.admin.privateRoomsFor(account.name)} checked={account.privateRooms} disabled={disabled} onChange={allowed => { setError(''); void act(() => setPrivateRooms(account.id, allowed), setError); }} />
    </div>}
    {error && <p className="field-err admin-status" role="alert">{error}</p>}
  </div>;
}

/** The confirmation before removing a room, saying how long it stays restorable before it is wiped for good. */
function RemoveRoom({ name, body, disabled, act, remove, onCancel }: { name: string; body: string; disabled: boolean; act: Act; remove(): Promise<unknown>; onCancel(): void }) {
  const [error, setError] = useState('');
  return <>
    <div className="account-row admin-confirm">
      <div><strong>{t.admin.removeAsk(name)}</strong><p className="set-note">{body}</p></div>
      <span className="account-actions">
        <Button variant="danger" disabled={disabled} onClick={() => { setError(''); void act(remove, setError); }}>{t.admin.removeConfirm}</Button>
        <Button disabled={disabled} onClick={onCancel}>{t.admin.cancel}</Button>
      </span>
    </div>
    {error && <p className="field-err admin-status" role="alert">{error}</p>}
  </>;
}

function RemovedRoomsGroup({ removed, disabled, act }: { removed: AdminRemovedRoomList; disabled: boolean; act: Act }) {
  return <SettingsGroup title={t.admin.removedRooms} note={t.admin.removedRoomsNote}>
    {removed.rooms.length === 0 && <div className="account-row"><p className="set-note">{t.admin.noRemovedRooms}</p></div>}
    {removed.rooms.map(room => <RemovedRoomRow key={room.id} room={room} disabled={disabled} act={act} />)}
  </SettingsGroup>;
}

/** Restore asks for a new name only when another room has taken this one meanwhile. */
function RemovedRoomRow({ room, disabled, act }: { room: AdminRemovedRoomList['rooms'][number]; disabled: boolean; act: Act }) {
  const [clash, setClash] = useState(false);
  const [name, setName] = useState(room.name);
  const [error, setError] = useState('');
  const field = useId();
  const restore = (as?: string) => {
    setError('');
    let taken = false;
    void act(async () => {
      try { await api.adminRestoreRoom(room.id, as); }
      catch (err) { taken = err instanceof ApiError && err.code === 'name_taken'; throw err; }
    }, setError).then(() => { if (taken) setClash(true); });
  };
  if (!clash) return <div className="account-row">
    <div><strong>{room.name}</strong><p className="set-note">{t.admin.wipesOn(day(room.wipesAt))}</p></div>
    <Button disabled={disabled} aria-label={`${t.admin.restore}: ${room.name}`} onClick={() => restore()}>{t.admin.restore}</Button>
  </div>;
  return <form className="account-add" onSubmit={(e: FormEvent) => { e.preventDefault(); if (!disabled) restore(name); }}>
    <label htmlFor={field}>{t.admin.restoreAs(room.name)}</label>
    <input id={field} autoComplete="off" autoFocus value={name} aria-invalid={!!error} aria-describedby={error ? `${field}-error` : undefined} onChange={e => { setName(e.target.value); setError(''); }} />
    {error && <p id={`${field}-error`} className="field-err" role="alert">{error}</p>}
    <div className="account-actions"><Button type="submit" disabled={disabled || !name.trim()}>{t.admin.restore}</Button><Button disabled={disabled} onClick={() => { setClash(false); setError(''); }}>{t.admin.cancel}</Button></div>
  </form>;
}

/** An overseer's view of every private room: who has room access, the room link, and removal. */
function OversightGroups({ oversight, disabled, act }: { oversight: Oversight; disabled: boolean; act: Act }) {
  const [error, setError] = useState('');
  return <>
    <SettingsGroup title={t.admin.privateRoomsTitle} note={t.admin.privateRoomsNote}>
      {oversight.rooms.length === 0 && <div className="account-row"><p className="set-note">{t.admin.noPrivateRooms}</p></div>}
      {oversight.rooms.map(room => <OverseenRoom key={room.id} room={room} restoreDays={oversight.removed.restoreDays} disabled={disabled} act={act} />)}
    </SettingsGroup>
    <SettingsGroup title={t.admin.removedPrivateRooms} note={t.admin.removedPrivateNote}>
      {oversight.removed.rooms.length === 0 && <div className="account-row"><p className="set-note">{t.admin.noRemovedRooms}</p></div>}
      {oversight.removed.rooms.map(room => <div className="account-row" key={room.id}>
        <div><strong>{room.name}</strong><p className="set-note">{t.admin.removedPrivateDates(room.creator.name, day(room.wipesAt))}</p></div>
        <Button disabled={disabled} aria-label={`${t.admin.restore}: ${room.name}`} onClick={() => { setError(''); void act(() => api.overseerRestorePrivateRoom(room.id), setError); }}>{t.admin.restore}</Button>
      </div>)}
      {error && <p className="field-err admin-status" role="alert">{error}</p>}
    </SettingsGroup>
  </>;
}

function OverseenRoom({ room, restoreDays, disabled, act }: { room: AdminPrivateRoom; restoreDays: number; disabled: boolean; act: Act }) {
  const self = useApp(s => s.visitor?.id);
  const [open, setOpen] = useState(false);
  const [link, setLink] = useState<string | null>(null);
  const [replacing, setReplacing] = useState(false);
  const [removing, setRemoving] = useState(false);
  const [status, setStatus] = useState('');
  const [error, setError] = useState('');
  const panel = useId();
  const run = (action: () => Promise<unknown>, done?: () => void) => {
    setError(''); setStatus('');
    void act(action, setError).then(made => { if (made) done?.(); });
  };
  const show = () => {
    setOpen(!open);
    if (open || link) return;
    let url = '';
    run(async () => { url = (await api.overseerRoomLink(room.id)).url; }, () => setLink(url));
  };
  const replace = () => {
    let url = '';
    run(async () => { url = (await api.overseerReplaceRoomLink(room.id)).url; }, () => { setLink(url); setReplacing(false); setStatus(t.privateRooms.replaced); });
  };
  const take = () => {
    let taken: Room | undefined;
    run(async () => { taken = await api.overseerTakeRoomAccess(room.id); }, () => { if (taken) gainRoom(taken); setStatus(t.admin.tookAccess(room.name)); });
  };
  const holding = room.access.some(holder => holder.visitorId === self);
  return <div>
    <div className="account-row">
      <div><strong>{room.name}</strong><p className="set-note">{t.admin.privateRoomDates(room.creator.name, day(room.lastUsedAt))}</p></div>
      <Button disabled={disabled} aria-expanded={open} aria-controls={panel} aria-label={`${t.admin.manage}: ${room.name}`} onClick={show}>{t.admin.manage}</Button>
    </div>
    {open && <div id={panel}>
      {link && <div className="admin-plate"><LinkPlate url={link} /></div>}
      {!replacing
        ? <div className="account-row"><span />
            <span className="account-actions">
              {!holding && <Button disabled={disabled} onClick={take}>{t.admin.takeAccess}</Button>}
              <Button disabled={disabled || !link} onClick={() => { setStatus(''); setReplacing(true); }}><Icon name="retry" /><span className="tx">{t.privateRooms.replaceLink}</span></Button>
            </span>
          </div>
        : <div className="account-row admin-confirm">
            <div><strong>{t.privateRooms.replaceAsk}</strong><p className="set-note">{t.privateRooms.replaceBody}</p></div>
            <span className="account-actions"><Button variant="primary" disabled={disabled} onClick={replace}>{t.privateRooms.replaceLink}</Button><Button disabled={disabled} onClick={() => setReplacing(false)}>{t.admin.cancel}</Button></span>
          </div>}
      <h3 className="admin-subhead">{t.privateRooms.accessTitle}</h3>
      {room.access.map(holder => <div className="account-row" key={holder.visitorId}>
        <div><strong>{holder.name}</strong><p className="set-note">{holder.roomCreator ? t.privateRooms.roomCreatorMark : t.privateRooms.kinds[holder.kind]} · {t.privateRooms.since(day(holder.grantedAt))}</p></div>
        {!holder.roomCreator && <Button disabled={disabled} aria-label={t.privateRooms.removeAccessLabel(holder.name)} onClick={() => run(() => api.overseerRemoveRoomAccess(room.id, holder.visitorId))}>{t.privateRooms.removeAccess}</Button>}
      </div>)}
      {room.blocked.length > 0 && <>
        <h3 className="admin-subhead">{t.privateRooms.blockedTitle}</h3>
        {room.blocked.map(identity => <div className="account-row" key={identity.visitorId}>
          <div><strong>{identity.name}</strong><p className="set-note">{t.privateRooms.kinds[identity.kind]} · {t.privateRooms.blockedSince(day(identity.blockedAt))}</p></div>
          <Button disabled={disabled} aria-label={t.privateRooms.allowAgainLabel(identity.name)} onClick={() => run(() => api.overseerAllowRoomAccess(room.id, identity.visitorId))}>{t.privateRooms.allowAgain}</Button>
        </div>)}
      </>}
      {removing
        ? <RemoveRoom name={room.name} body={t.admin.removePrivateBody(restoreDays)} disabled={disabled} act={act} remove={() => api.overseerRemovePrivateRoom(room.id)} onCancel={() => setRemoving(false)} />
        : <div className="account-row"><span /><Button disabled={disabled} aria-label={`${t.admin.remove}: ${room.name}`} onClick={() => setRemoving(true)}>{t.admin.removeConfirm}</Button></div>}
      {status && <p className="set-note admin-status" role="status">{status}</p>}
      {error && <p className="field-err admin-status" role="alert">{error}</p>}
    </div>}
  </div>;
}
