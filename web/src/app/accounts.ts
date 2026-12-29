import { api, ApiError, type AccountCeremony, type AccountEnrollment, type AccountSession } from '../api/client';
import { createCredential, getCredential, CredentialError } from '../api/webauthn';
import { adoptSession, beginSessionChange, currentSessionEpoch, handleAccountError, reconcileSession, resumeSession } from './controller';
import { clearEntryLinks } from './entryLinks';
import { getState } from './store';

export class AccountFlowError extends Error {
  constructor(readonly code: 'busy' | 'stale' | 'invalid_response' | 'outcome_unknown' | 'passkey_not_accepted', readonly cause?: unknown) {
    super(code);
    this.name = 'AccountFlowError';
  }
}

export type PendingEnrollment = AccountEnrollment & { sessionEpoch: number };

export interface AccountFlowContext {
  signal: AbortSignal;
  epoch: number;
  owner: string | undefined;
  expiresAt: string | undefined;
  check(): void;
}
let active: AbortController | null = null;

/** Abort on flow exit/unmount. Once finish was sent, reconcile a possible committed result. */
export function cancelAccountFlow(): void { active?.abort(); }

async function flow<T>(signal: AbortSignal | undefined, action: (context: AccountFlowContext) => Promise<T>): Promise<T> {
  if (active) throw new AccountFlowError('busy');
  const control = new AbortController();
  active = control;
  const context: AccountFlowContext = {
    signal: signal ? AbortSignal.any([signal, control.signal]) : control.signal,
    epoch: currentSessionEpoch(),
    owner: getState().accountSession?.visitor.id,
    expiresAt: getState().accountSession?.expiresAt,
    check() {
      if (this.epoch !== currentSessionEpoch()) throw new AccountFlowError('stale');
      if (this.signal.aborted) throw new CredentialError('cancelled');
    },
  };
  try { context.check(); return await action(context); }
  catch (error) { handleAccountError(error, context.epoch); throw error; }
  finally { if (active === control) active = null; }
}

function unknownOutcome(error: unknown): boolean {
  return !(error instanceof ApiError) || error.status === 0 || error.status >= 500 || error.code === 'invalid_response';
}

export function recoveryPhrase(codes: unknown): string {
  if (!Array.isArray(codes) || codes.length !== 1 || typeof codes[0] !== 'string' || !/^\S+(?: \S+){11}$/.test(codes[0])) throw new AccountFlowError('invalid_response');
  return codes[0];
}

function validateEnrollment(value: AccountEnrollment, hasPhrase: boolean): AccountEnrollment {
  if (!value?.session?.visitor?.id || value.session.kind !== 'account' || !Array.isArray(value.recoveryCodes)) throw new AccountFlowError('invalid_response');
  if (hasPhrase) recoveryPhrase(value.recoveryCodes);
  else if (value.recoveryCodes.length !== 0) throw new AccountFlowError('invalid_response');
  return value;
}

export type SignInOptions = {
  /** Offer only passkeys on this device, where the browser can; fails as `not_here` with no dialog otherwise. */
  immediate?: boolean;
  /** Runs once the server accepted the passkey, before the new session is adopted: a moment to show it worked. */
  beforeAdopt?: () => Promise<void>;
};

async function enroll(context: AccountFlowContext, begin: () => Promise<AccountCeremony>, finish: (body: { ceremonyId: string; credential: Record<string, unknown>; label?: string }) => Promise<AccountEnrollment>, create: boolean, label?: string, signIn: SignInOptions = {}): Promise<PendingEnrollment> {
  const ceremony = await begin();
  context.check();
  const credential = create ? await createCredential(ceremony.options, context.signal) : await getCredential(ceremony.options, context.signal, { immediate: signIn.immediate });
  context.check();
  context.epoch = beginSessionChange();
  let result: AccountEnrollment;
  try {
    // Do not abort finish in flight: a lost once-only response can contain the only recovery phrase.
    result = validateEnrollment(await finish({ ceremonyId: ceremony.id, credential, ...(label ? { label } : {}) }), create);
  } catch (error) {
    if (unknownOutcome(error)) throw new AccountFlowError('outcome_unknown', error);
    resumeSession(context.epoch);
    throw error;
  }
  if (signIn.beforeAdopt) await signIn.beforeAdopt().catch(() => {});
  if (context.epoch !== currentSessionEpoch()) throw new AccountFlowError('stale');
  if (context.signal.aborted) throw new AccountFlowError('outcome_unknown');
  if (!create) await adoptSession(result.session, context.epoch);
  return { ...result, sessionEpoch: context.epoch };
}

export function authenticate(signal?: AbortSignal, options: SignInOptions = {}): Promise<AccountEnrollment> {
  return flow(signal, async (context) => {
    try { return await enroll(context, () => api.beginAuthentication(context.signal), (body) => api.finishAuthentication(body), false, undefined, options); }
    catch (error) {
      // At sign-in the server's invalid_proof means a removed passkey or an expired prompt, not an invitation or recovery kit.
      if (error && typeof error === 'object' && 'code' in error && error.code === 'invalid_proof') throw new AccountFlowError('passkey_not_accepted', error);
      throw error;
    }
  });
}
export function register(invitation: string, name: string, label?: string, signal?: AbortSignal): Promise<PendingEnrollment> {
  return flow(signal, async (context) => {
    const result = await enroll(context, () => api.beginRegistration(invitation, name, context.signal), (body) => api.finishRegistration(body), true, label);
    clearEntryLinks('invitation');
    return result;
  });
}
export function recover(accountId: string, proof: string, label?: string, signal?: AbortSignal): Promise<PendingEnrollment> {
  return flow(signal, async (context) => {
    const result = await enroll(context, () => api.beginRecovery(accountId, proof, context.signal), (body) => api.finishRecovery(body), true, label);
    clearEntryLinks('recovery');
    return result;
  });
}

async function verify(context: AccountFlowContext): Promise<AccountSession> {
  if (getState().sessionPaused) throw new AccountFlowError('busy');
  const ceremony = await api.beginReauthentication(context.signal);
  context.check();
  const credential = await getCredential(ceremony.options, context.signal);
  context.check();
  const result = await api.finishReauthentication({ ceremonyId: ceremony.id, credential }, context.signal);
  context.check();
  return result;
}
/** Call only after the person acknowledges saving both permanent ID and phrase. */
export async function completeEnrollment(result: PendingEnrollment): Promise<void> {
  if (result.sessionEpoch !== currentSessionEpoch()) { await reconcileSession(); return; }
  let confirmed: AccountSession;
  try { confirmed = await api.accountSession(); }
  catch (error) {
    if (error instanceof ApiError && error.status === 401) { await reconcileSession(); return; }
    throw error;
  }
  if (result.sessionEpoch !== currentSessionEpoch() || confirmed.kind !== result.session.kind || confirmed.visitor.id !== result.session.visitor.id) {
    await reconcileSession();
    return;
  }
  await adoptSession(confirmed, result.sessionEpoch);
}

export function reauthenticate(signal?: AbortSignal): Promise<AccountSession> { return flow(signal, verify); }

async function confirmAccount(context: AccountFlowContext): Promise<void> {
  context.check();
  let confirmed: AccountSession;
  try { confirmed = await api.accountSession(context.signal); }
  catch (error) {
    if (error instanceof ApiError && error.status === 401) { await reconcileSession(); throw new AccountFlowError('stale'); }
    throw error;
  }
  context.check();
  if (confirmed.kind !== 'account' || confirmed.visitor.id !== context.owner || confirmed.expiresAt !== context.expiresAt) {
    await reconcileSession();
    throw new AccountFlowError('stale');
  }
}

/** Server errors, never client clocks, decide whether verification is required. */
async function withProof<T>(context: AccountFlowContext, action: () => Promise<T>): Promise<T> {
  if (getState().sessionPaused) throw new AccountFlowError('busy');
  await confirmAccount(context);
  let result: T;
  try { result = await action(); }
  catch (error) {
    context.check();
    if (!(error instanceof ApiError && error.code === 'recent_proof_required')) throw error;
    await verify(context);
    await confirmAccount(context);
    result = await action();
  }
  try { await confirmAccount(context); }
  catch (error) {
    if (error instanceof AccountFlowError && error.code === 'stale') throw error;
    throw new AccountFlowError('outcome_unknown', error);
  }
  return result;
}

export function addPasskey(label?: string, signal?: AbortSignal) {
  return flow(signal, (context) => withProof(context, async () => {
    context.check();
    const ceremony = await api.beginAddPasskey(context.signal);
    context.check();
    const credential = await createCredential(ceremony.options, context.signal);
    context.check();
    try {
      const result = await api.finishAddPasskey({ ceremonyId: ceremony.id, credential, ...(label ? { label } : {}) });
      context.check();
      return result;
    } catch (error) {
      if (unknownOutcome(error)) throw new AccountFlowError('outcome_unknown', error);
      throw error;
    }
  }));
}
export function removePasskey(id: string, signal?: AbortSignal): Promise<void> {
  return flow(signal, (context) => withProof(context, async () => {
    context.check();
    try { await api.removePasskey(id); }
    catch (error) { if (unknownOutcome(error)) throw new AccountFlowError('outcome_unknown', error); throw error; }
    context.check();
  }));
}
export function renamePasskey(id: string, label: string, signal?: AbortSignal) {
  return runAccountSessionAction((abort) => api.renamePasskey(id, label, abort), signal);
}
/** Everything Settings → Account lists, read in one flow so it never finds another flow busy. */
export function accountOverview(signal?: AbortSignal) {
  if (getState().sessionPaused) return Promise.reject(new AccountFlowError('busy'));
  return runAccountSessionAction(async (abort) => {
    const [passkeys, sessions, signIns] = await Promise.all([api.passkeys(abort), api.accountSessions(abort), api.signInHistory(abort)]);
    return { passkeys, sessions, signIns };
  }, signal);
}
/** Signs another browser out; the server asks for a fresh passkey check first. */
export function endAccountSession(id: string, signal?: AbortSignal): Promise<void> {
  return flow(signal, (context) => withProof(context, async () => {
    context.check();
    try { await api.endAccountSession(id); }
    catch (error) { if (unknownOutcome(error)) throw new AccountFlowError('outcome_unknown', error); throw error; }
    context.check();
  }));
}
export function endOtherAccountSessions(signal?: AbortSignal): Promise<number> {
  return flow(signal, (context) => withProof(context, async () => {
    context.check();
    try { return (await api.endOtherAccountSessions()).ended; }
    catch (error) { if (unknownOutcome(error)) throw new AccountFlowError('outcome_unknown', error); throw error; }
  }));
}
export function regenerateRecovery(signal?: AbortSignal): Promise<string> {
  return flow(signal, (context) => withProof(context, async () => {
    context.check();
    try {
      const result = await api.regenerateRecovery();
      if (context.epoch !== currentSessionEpoch()) throw new AccountFlowError('stale');
      return recoveryPhrase(result.recoveryCodes);
    } catch (error) {
      if (unknownOutcome(error)) throw new AccountFlowError('outcome_unknown', error);
      throw error;
    }
  }));
}


/** Shares exclusion with passkey/recovery flows; device approval grants no sensitive proof. */
export function runAccountSessionAction<T>(action: (signal: AbortSignal) => Promise<T>, signal?: AbortSignal): Promise<T> {
  return flow(signal, async (context) => {
    if (getState().sessionPaused) throw new AccountFlowError('busy');
    await confirmAccount(context);
    const result = await action(context.signal);
    await confirmAccount(context);
    return result;
  });
}

export function runSessionAction<T>(action: (context: AccountFlowContext) => Promise<T>, signal?: AbortSignal): Promise<T> {
  return flow(signal, action);
}
