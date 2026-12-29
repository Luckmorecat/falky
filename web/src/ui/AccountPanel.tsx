import { useEffect, useRef, useState } from 'react';
import type { AccountDeviceSession, AccountPasskey, SignInHistoryEntry } from '../api/client';
import { accountOverview, addPasskey, endAccountSession, endOtherAccountSessions, regenerateRecovery, removePasskey, renamePasskey } from '../app/accounts';
import { logout } from '../app/controller';
import { useApp } from '../app/store';
import { t } from '../strings';
import { accountError, useAccountUI } from './AccountFlow';
import { DeviceIssuer } from './DeviceSignIn';
import { Button } from './Button';
import { deviceName } from './deviceName';
import { Icon } from './Icon';
import { IconButton } from './IconButton';
import { Orb } from './Orb';
import { SettingsGroup } from './SettingsParts';
import { ProviderTile } from './ProviderTile';
import { SwipeAction } from './SwipeAction';
import { type RowAction, SwipeRow } from './SwipeRow';
import { paletteStyle } from '../fx/palette';
import './AccountFlow.css';
import './AccountPanel.css';
import './Forms.css';

const NUDGE_KEY = 'falky.backup-nudge-dismissed';
const nudgeDismissed = () => { try { return sessionStorage.getItem(NUDGE_KEY) === '1'; } catch { return false; } };

const when = (at: string) => new Date(at).toLocaleString(t.locale, { day: 'numeric', month: 'short', hour: '2-digit', minute: '2-digit' });

type Overview = Awaited<ReturnType<typeof accountOverview>>;

export function AccountPanel({ active, onScan, scanFocusRequested, onScanFocused }: { active: boolean; onScan(): void; scanFocusRequested: boolean; onScanFocused(): void }) {
  const session = useApp(s => s.accountSession);
  const ui = useAccountUI();
  const [keys, setKeys] = useState<AccountPasskey[] | null>(null);
  const [sessions, setSessions] = useState<AccountDeviceSession[]>([]);
  const [signIns, setSignIns] = useState<SignInHistoryEntry[] | null>(null);
  const [renaming, setRenaming] = useState<{ id: string; label: string } | null>(null);
  const [notice, setNotice] = useState('');
  const show = (overview: Overview) => { setKeys(overview.passkeys); setSessions(overview.sessions); setSignIns(overview.signIns); };
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState('');
  const [label, setLabel] = useState('');
  const [confirm, setConfirm] = useState(false);
  const [removing, setRemoving] = useState<string | null>(null);
  const [openRow, setOpenRow] = useState<string | null>(null);
  const [nudgeOff, setNudgeOff] = useState(nudgeDismissed);
  const alive = useRef(true);
  const opener = useRef<HTMLButtonElement | null>(null);
  const removeTitle = useRef<HTMLHeadingElement>(null);
  /** Closes the removal tile and hands focus back to the button that opened it. */
  const closeRemove = () => { setRemoving(null); opener.current?.focus(); };
  useEffect(() => { if (removing) removeTitle.current?.focus(); }, [removing]);
  useEffect(() => { alive.current = true; return () => { alive.current = false; }; }, []);
  const refresh = async () => {
    setLoading(true);
    try { const result = await accountOverview(); if (alive.current) show(result); }
    catch (err) { if (alive.current) setError(accountError(err)); }
    finally { if (alive.current) setLoading(false); }
  };
  useEffect(() => {
    if (!active || ui.locked || ui.entryOpen || session?.kind !== 'account') return;
    let cancelled = false;
    const abort = new AbortController();
    setLoading(true);
    void accountOverview(abort.signal).then(result => { if (!cancelled) show(result); }, err => { if (!cancelled) setError(accountError(err)); }).finally(() => { if (!cancelled) setLoading(false); });
    return () => { cancelled = true; abort.abort(); };
  }, [active, ui.locked, ui.entryOpen, session?.kind, session?.visitor.id]);
  const mutate = async (action: () => Promise<unknown>) => {
    setError('');
    setNotice('');
    try { await ui.run(action); }
    catch (err) {
      if (alive.current) setError(err && typeof err === 'object' && 'code' in err && err.code === 'outcome_unknown' ? t.account.mutationUnknown : accountError(err));
      return false;
    }
    return true;
  };
  /** Runs a change, then lists everything again so every group shows its result. */
  const change = async (action: () => Promise<unknown>, done?: string) => {
    if (await mutate(action) && alive.current) {
      if (done) setNotice(done);
      await refresh();
    }
  };
  const disabled = loading || ui.locked;
  const [adding, setAdding] = useState(false);
  const [idCopied, setIdCopied] = useState(false);
  const palette = useApp(s => (session ? s.colours[session.visitor.id]?.palette : undefined));
  const day = (at: string) => new Date(at).toLocaleDateString(t.locale, { day: 'numeric', month: 'long', year: 'numeric' });
  const startRename = (key: AccountPasskey) => { setError(''); setRemoving(null); setOpenRow(null); setRenaming({ id: key.id, label: key.label }); };
  const startAdd = () => { setError(''); setRemoving(null); setOpenRow(null); setAdding(true); };
  const dismissNudge = () => { setNudgeOff(true); try { sessionStorage.setItem(NUDGE_KEY, '1'); } catch { /* the card still goes for now */ } };
  const nudge = keys?.length === 1 && !nudgeOff && !adding;
  const rowActions = (key: AccountPasskey, count: number): RowAction[] => [
    { id: 'rename', label: t.account.renameKey, tone: 'neutral', icon: <Icon name="edit" />, onAction: () => startRename(key) },
    ...(count > 1 ? [{ id: 'remove', label: t.account.removeKey, tone: 'danger' as const, icon: <Icon name="trash" />, onAction: () => { setError(''); opener.current = null; setRemoving(key.id); } }] : []),
  ];
  const copyId = (id: string) => void navigator.clipboard?.writeText(id).then(() => { setIdCopied(true); setTimeout(() => { if (alive.current) setIdCopied(false); }, 2000); }, () => {});
  return <div className="set-stack account-panel">
    {session && <SettingsGroup title={t.account.you}>
      <div className="account-card">
        <Orb seed={session.visitor.id} palette={palette} still />
        <div><strong>{session.visitor.name}</strong><p className="set-note">{session.kind === 'account' ? t.account.kindAccount : session.visitor.roomGuest ? t.privateRooms.roomGuestKind : t.account.kindGuest}</p></div>
      </div>
      {session.kind === 'account' && <div className="account-row">
        <dl className="auth-account-id"><dt>{t.account.accountId}</dt><dd>{session.visitor.id}</dd></dl>
        <Button onClick={() => copyId(session.visitor.id)}>{idCopied ? t.account.idCopied : t.account.copyId}</Button>
      </div>}
      {session.expiresAt && <div className="account-row"><span>{t.account.expires}</span><time className="set-note" dateTime={session.expiresAt}>{day(session.expiresAt)}</time></div>}
    </SettingsGroup>}
    {session?.kind === 'guest' && <SettingsGroup title={t.account.guestState}>
      <div className="account-row"><p className="set-note">{t.account.upgradeHint}</p><Button disabled={disabled} onClick={() => ui.openEntry()}>{t.account.upgrade}</Button></div>
    </SettingsGroup>}
    {session?.kind === 'account' && <>
      <SettingsGroup title={t.account.passkeys} note={keys?.length === 1 && !nudge ? `${t.account.lastKey} ${t.account.verifyHint}` : t.account.verifyHint}>
        {keys?.map(key => renaming?.id === key.id
          ? <form className="account-add" key={key.id} onSubmit={e => { e.preventDefault(); if (disabled) return; void change(async () => { await renamePasskey(key.id, renaming.label.trim()); if (alive.current) setRenaming(null); }); }}>
              <label htmlFor="account-key-rename">{t.account.keyLabel}</label>
              <input id="account-key-rename" autoComplete="off" autoFocus maxLength={128} value={renaming.label} onChange={e => setRenaming({ id: key.id, label: e.target.value })} />
              <div className="account-actions"><Button variant="primary" type="submit" disabled={disabled}>{t.account.save}</Button><Button disabled={disabled} onClick={() => setRenaming(null)}>{t.account.cancel}</Button></div>
            </form>
          : <div className="account-key-item" key={key.id}>
            <SwipeRow open={openRow === key.id} disabled={disabled} actions={rowActions(key, keys.length)}
              onOpenChange={open => setOpenRow(current => (open ? key.id : current === key.id ? null : current))}>
            <div className="passkey-row">
              <ProviderTile provider={key.provider} />
              <div className="key-text">
                <strong className="key-name">{key.label}</strong>
                <p className="set-note">{key.provider && <>{key.provider}{' · '}</>}{key.lastUsedAt ? <>{t.account.lastUsed} <time dateTime={key.lastUsedAt}>{when(key.lastUsedAt)}</time></> : t.account.neverUsed}<span className="key-created">{' · '}{t.account.created} <time dateTime={key.createdAt}>{day(key.createdAt)}</time></span></p>
              </div>
              <span className="key-actions">
                <IconButton size="small" className="key-rename" disabled={disabled} aria-label={`${t.account.renameKey}: ${key.label}`} onClick={() => startRename(key)}><Icon name="edit" /></IconButton>
                <IconButton size="small" className="key-remove-open" disabled={disabled || keys.length < 2} title={keys.length < 2 ? t.account.lastKey : undefined} aria-label={`${t.account.removeKey}: ${key.label}`} aria-expanded={removing === key.id} onClick={e => { setError(''); opener.current = e.currentTarget; setRemoving(removing === key.id ? null : key.id); }}><Icon name="trash" /></IconButton>
              </span>
              <span className="key-more" aria-hidden="true"><Icon name="dots" /></span>
            </div>
            </SwipeRow>
            {removing === key.id && <div className="key-remove" role="group" aria-labelledby={`key-remove-${key.id}`} onKeyDown={e => { if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); closeRemove(); } }}>
              <p className="key-remove-of">{key.provider ? `${key.label} · ${key.provider}` : key.label}</p>
              <h4 id={`key-remove-${key.id}`} ref={removeTitle} tabIndex={-1}>{t.account.removeKeyNote}</h4>
              <p className="key-remove-detail">{t.account.removeKeyDetail}</p>
              <SwipeAction tone="danger" label={t.account.swipeRemove} buttonLabel={t.account.removeKey} disabled={disabled} onAction={() => void change(async () => { await removePasskey(key.id); if (alive.current) setRemoving(null); })} />
              <Button className="key-remove-cancel" disabled={disabled} onClick={closeRemove}>{t.account.cancel}</Button>
            </div>}
            </div>)}
        {adding
          ? <form className="account-add" onSubmit={e => { e.preventDefault(); if (disabled) return; void mutate(async () => { await addPasskey(label || undefined); if (alive.current) { setLabel(''); setAdding(false); } }); }}>
              <label htmlFor="account-key-label">{t.account.keyLabel}</label>
              <input id="account-key-label" autoComplete="off" autoFocus value={label} onChange={e => setLabel(e.target.value)} />
              <p className="set-note">{t.account.keyLabelHint}</p>
              <div className="account-actions"><Button variant="primary" type="submit" disabled={disabled}>{t.account.createKey}</Button><Button disabled={disabled} onClick={() => { setAdding(false); setLabel(''); }}>{t.account.cancel}</Button></div>
            </form>
          : nudge
          ? <div className="key-backup" role="group" aria-labelledby="key-backup-title">
              <span className="key-backup-art" aria-hidden="true"><span className="key-tile" style={paletteStyle('sky')}><Icon name="key" /></span><span className="key-backup-plus"><Icon name="plus" /></span></span>
              <div className="key-backup-text">
                <h4 id="key-backup-title">{t.account.backupTitle}</h4>
                <p>{t.account.backupText}</p>
              </div>
              <IconButton size="small" className="key-backup-close" aria-label={t.account.backupLater} onClick={dismissNudge}><Icon name="x" /></IconButton>
              <Button variant="primary" className="key-backup-add" disabled={disabled} onClick={startAdd}>{t.account.backupAdd}</Button>
            </div>
          : <button type="button" className="key-add" disabled={disabled} onClick={startAdd}><span className="key-tile" aria-hidden="true"><Icon name="plus" /></span><span className="tx">{t.account.addKey}</span></button>}
      </SettingsGroup>
      <SettingsGroup title={t.account.sessions} note={t.account.sessionsHint}>
        {sessions.map(device => <div className="account-row" key={device.id}>
          <div>
            <strong>{deviceName(device.device)}</strong>
            <p className="set-note">{device.current ? `${t.account.thisBrowser} · ` : ''}{t.account.signedIn} <time dateTime={device.createdAt}>{when(device.createdAt)}</time>{device.lastActiveAt && !device.current && <>{' · '}{t.account.lastActive} <time dateTime={device.lastActiveAt}>{when(device.lastActiveAt)}</time></>}</p>
          </div>
          {!device.current && <Button disabled={disabled} aria-label={`${t.account.signOutDevice}: ${deviceName(device.device)}`} onClick={() => void change(() => endAccountSession(device.id))}>{t.account.signOutDevice}</Button>}
        </div>)}
        {sessions.some(device => !device.current) && <div className="account-row"><span /><Button disabled={disabled} onClick={() => void change(() => endOtherAccountSessions(), t.account.signedOutOthers)}>{t.account.signOutOthers}</Button></div>}
      </SettingsGroup>
      <SettingsGroup title={t.account.signIns} note={t.account.signInsHint}>
        {signIns?.length === 0 && <div className="account-row"><p className="set-note">{t.account.signInsEmpty}</p></div>}
        {signIns?.map(entry => <div className="account-row" key={entry.id}>
          <div>
            <strong>{deviceName(entry.device)}</strong>
            <p className="set-note"><time dateTime={entry.createdAt}>{when(entry.createdAt)}</time>{' · '}{entry.type === 'qr' ? t.account.viaQR : t.account.viaLink}</p>
          </div>
          <span className={`account-outcome ${entry.outcome}`}>{t.account.outcomes[entry.outcome]}</span>
        </div>)}
      </SettingsGroup>
      <DeviceIssuer active={active} disabled={disabled} onScan={onScan} scanFocusRequested={scanFocusRequested} onScanFocused={onScanFocused} />
      <SettingsGroup title={t.account.phrase}>
        <div className="account-row">
          <p className="set-note">{t.account.regenerateWarning}</p>
          {!confirm ? <Button disabled={disabled} onClick={() => setConfirm(true)}>{t.account.regenerate}</Button> : <span className="account-actions">
            <Button variant="primary" disabled={disabled} onClick={() => {
              setError(''); void ui.run(async () => { const phrase = await regenerateRecovery(); ui.presentKit(session.visitor.id, phrase); setConfirm(false); }).catch(err => setError(err && typeof err === 'object' && 'code' in err && err.code === 'outcome_unknown' ? t.account.mutationUnknown : accountError(err)));
            }}>{t.account.regenerateConfirm}</Button><Button disabled={disabled} onClick={() => setConfirm(false)}>{t.account.cancel}</Button>
          </span>}
        </div>
      </SettingsGroup>
    </>}
    {notice && <p className="set-note" role="status">{notice}</p>}
    {error && <div className="account-error"><p className="auth-error" role="alert">{error}</p>{session?.kind === 'account' && <Button disabled={disabled} onClick={() => { setError(''); void refresh(); }}>{t.account.refresh}</Button>}</div>}
    <div className="account-signout">
      <Button variant="danger" disabled={disabled} onClick={() => {
        setError(''); void ui.run(logout).catch(() => { ui.reportError(t.account.signOutUnknown); });
      }}>{t.account.signOut}</Button>
    </div>
  </div>;
}
