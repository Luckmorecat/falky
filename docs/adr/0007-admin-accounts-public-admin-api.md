# Admin accounts manage the server through the public API

[ADR-0008](0008-overseers-room-access-and-room-removal.md) reverses three parts
of this decision: admin is a grant rather than a flag on the account, an
overseer above admin manages every private room from the app, and admins and
overseers remove rooms, which are wiped once a restore period ends. The scope
below still holds for an admin that is not an overseer.

An account can hold an admin flag that lets it manage ordinary rooms (not the
private rooms of [ADR-0006](0006-private-rooms-by-room-link.md)), the guest
access link, account invitations and accounts from inside the app, through
`/api/admin/*` on the public server. Until now these actions existed only as
`falky` commands on the owner-only Unix admin socket, and the
[runbook](../runbook.md) stated they expose no public administration API. We
reverse that stance so that people trusted to run the circle can do this routine
work without shell access to the host, which would give them far more than the
work needs. This is the "command line first and HTTP later" step that
[ADR-0003](0003-access-link-instead-of-accounts.md) parked.

Admin is a flag on the account (migration `0021_account_admins.sql`), not a
separate secret, listener or role: the admin API reuses the account's passkeys,
sessions, recovery and disablement. Only the operator grants and revokes it,
with `falky admin grant <account-id>` and `falky admin revoke <account-id>`; no
app endpoint can, so a stolen admin session cannot create admins or entrench
itself. The flag is read on every admin request, so a revoke applies to the
next request without signing the account out. A disabled account has no admin
powers even if it still carries the flag.

Every admin request, reads included, needs a passkey proof in the same session
within the last five minutes: the existing recent-authentication rule for
passkey management, unchanged. Reads are included because the access link
admits guests and the account list is private. Device approval never supplies
this proof ([ADR-0005](0005-device-approval-authentication.md)), so a
device-approved browser verifies with one of the account's passkeys first. The
admin check comes before the proof check, so a guest or non-admin gets 403
`admin_required` and is never asked to verify; a missing proof is 403
`recent_proof_required`.

The app offers a subset of the CLI and nothing beyond it: it creates and
renames ordinary rooms, shows and rotates the access link, creates, lists and
revokes invitations, lists and disables accounts, and allows and disallows an
account creating private rooms. Each change has the same effects as the
matching command, and rotation and disablement take the same lifecycle lock.
Issuing recovery links, granting or revoking admin, re-enabling accounts,
deleting rooms, listing and wiping private rooms, snapshots, restore and health
stay CLI-only. Recovery stays with the host because a recovery link replaces an
account's passkeys and needs out-of-band human verification; in the app, one
compromised admin session could take over any account. Listing and wiping
private rooms stay with the operator because identities without room access
learn nothing of a private room
([ADR-0006](0006-private-rooms-by-room-link.md)), and a wipe is a hard delete:
an admin decides who may create private rooms, not what happens to them. The
app never disables an admin, the caller included, so admins cannot lock each
other or themselves out; the operator's `falky account disable` still can. Each
change writes one server log line naming the action, its target and the acting
account, never a bearer link or token; there is no stored history.

## Considered Options

- Keep administration CLI-only: every routine change needs someone with shell
  access to the host.
- A separate admin secret or a private listener: a second credential to hand
  out, rotate and protect beside passkeys, with its own revocation.
- Granting admin from the app: an admin session could promote others and
  survive its own revoke through them.
- Proof only for changes: reads reveal the access link and the account list.
- Listing and wiping private rooms from the app too, for parity with
  `falky room list-private` and `room wipe`: it would show admins the names and
  creators of rooms they have no room access to and let a compromised admin
  session wipe any of them.
- Answering non-admins with 404 to hide the API: the contract is public in
  [OpenAPI](../../api/openapi.yaml), so it hides nothing and makes refusals
  harder for clients to tell apart.
