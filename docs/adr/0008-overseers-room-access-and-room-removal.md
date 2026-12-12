# Overseers manage private rooms without reading them, and removed rooms can be restored

The circle wanted more room management inside the app without widening what an
ordinary admin can see: someone trusted must be able to deal with a private
room that has gone wrong, a room creator must be able to keep one person out,
and a room removed by mistake must come back. We add an Overseer tier above
Admin, access management for private rooms, and removing rooms with a restore
period before their wipe. This reverses parts of
[ADR-0006](0006-private-rooms-by-room-link.md) and
[ADR-0007](0007-admin-accounts-public-admin-api.md), listed below.

What an account may do beyond its own rooms is now one table of grants, a row
per account and grant name with when it was granted, instead of a column per
power on the account. Roles are bundles of permissions defined in code: `admin`
gives managing the server, `overseer` gives that and overseeing private rooms,
and `private_rooms` gives creating private rooms. Handlers and services ask
whether an account has a permission, never which grants it holds, and a name
the code does not know gives nothing. Migration `0022_account_grants.sql`
copies every admin flag and private room mark into grants, disabled accounts'
included, and drops the two columns. ADR-0007's rules now hold for every grant:
only the operator grants or revokes admin and overseer, admins can still set
the private room mark, grants are read on every request so a revoke applies to
the next one without signing the account out, and a disabled account has no
permissions whatever it holds.

An overseer can do everything an admin can, and more. Only the operator makes
one, with `falky overseer grant <account-id>` and `falky overseer revoke
<account-id>`, refused for a disabled account as admin is; no app endpoint
grants or revokes either tier, and the app never disables an overseer, as it
never disables an admin. The overseer API lives under `/api/admin/` with the
same recent passkey proof for every request. Its checks run admin, then
overseer, then proof: a guest or non-admin gets 403 `admin_required`, an admin
that is not an overseer gets 403 `overseer_required` and is never asked to
verify, and an overseer without a recent proof gets 403
`recent_proof_required`.

An overseer sees every private room's name, room creator, last use, wipe date,
who has room access (with kind and when granted) and who is blocked, and has
its room creator's powers there: show, copy and replace its room link, remove
and allow room access, and remove the room. It reads the room's messages or
attachments, joins its voice or receives its live events only after taking
room access, an explicit and logged action after which it appears in the
room's access list like anyone else, so the room creator sees it. Every private
room's details panel tells everyone with room access that overseers of this
server can see the room and who has access. An admin that is not an overseer
keeps ADR-0007's scope: ordinary rooms only, learning nothing of a private room
it has no room access to.

The room creator of a private room, and an overseer for any of them, can remove
one identity's room access. It ends at once, with the room leaving their room
list and their voice in it ending, and it blocks that identity: opening the
room link as that identity is refused with 403 `room_access_blocked` until the
room creator or an overseer allows it again, which lifts the block without
giving room access back. The room creator's own room access cannot be removed.
Blocks belong to the room: they outlast a replaced room link, come back with a
restored room and go with its wipe. A block names an identity, and a room guest
is only an identity remembered by one browser, so a room guest whose room
access was removed can still come back as a new room guest from a fresh
browser while the link stays the same; replacing the room link is what shuts
that door, and we accept the limit.
A block never binds an overseer: a room creator may remove an overseer's room
access like anyone's, but the overseer can take it again, which ends its own
block, because oversight the overseen can switch off is not oversight.

Removing a room takes it away from everyone at once: it leaves every room list,
room-scoped requests answer as for a room that does not exist, a private room's
link admits no one, and voice in it ends. Everything in it is kept, for a
private room its room access, room link, blocks and room guests too, until it is
restored or, once the operator's restore period has passed
(`FALKY_ROOM_RESTORE_DAYS`, 7 days by default), wiped by the recurring pass as
completely as any wipe. An admin removes and restores ordinary rooms; a removed
ordinary room's name is free at once, and restoring into a clash takes a new
name. An overseer removes any private room, and only overseers restore one: its
room creator neither sees nor restores it while it is removed. A restore brings
back everything under the same ID, a private room's same room link and room
access, room guests included. Only the operator cuts the period short, with
`falky room wipe`. A room creator's wipe of their own room and the wipe of a
room gone unused stay immediate: those are a person's decision about their own
room or the room's own disuse, while a removal is someone else's decision about
it and may be a mistake.

ADR-0007's rule that the app offers a subset of the CLI holds: every new app
action has a `falky` command (`room access`, `room remove-access`,
`room allow-access`, `room link`, `room replace-link`, `room remove`,
`room restore`, `room list-removed`), with one exception. An overseer taking
room access has none, because the operator is not an identity and cannot hold
room access, and a command handing room access to some account would be a new
operator power nobody needs. Each change still writes one server log line
naming the action, its target and the acting account, never a room link,
access link or token.

From ADR-0006 this reverses two things. Removing one identity's room access,
left out there, now exists, with a block. Identities without room access still
learn nothing of a private room, except overseers, who learn that it exists and
who has access, never what is inside. From ADR-0007 it reverses three things.
Admin is a grant, not a flag on the account. An admin still holds no powers over
private rooms, but an overseer, a tier above it, holds their room creators'
powers in all of them, so listing private rooms, which stayed with the
operator, is now in the app for overseers; wiping a private room someone else
created still is not, since an overseer removes it and the wipe waits out the
restore period. And deleting rooms, which ADR-0007 kept CLI-only although no
command deleted an ordinary room, is now removal in the app by admins and
overseers, which only the operator can turn into an immediate wipe.

## Considered Options

- Bit flags or a column per power on the account: each new power is a schema
  change, and the meaning of a bit is easy to misread in the database and in
  `account list`. One table of named grants is cheap to extend, and an unknown
  name gives nothing.
- Roles editable at runtime, stored as sets of permissions: a stolen session or
  an operator's slip could redefine what a role gives without a code review,
  and two tiers and three permissions do not need it.
- Letting every admin see private rooms, with no new tier: every admin would
  learn about rooms it has no room access to, while the circle wants to trust
  fewer people with that.
- Silent reading by overseers: content read without leaving room access in the
  access list would make every private room's notice misleading, and the room
  creator could not tell.
- A room creator's block that keeps overseers out: the overseen party could
  switch oversight off.
- Switching a room between ordinary and private: left out. It would change who
  can read the room's history after the fact.
- Per-person invitations replacing the shared room link: left out. The room
  link stays the one way in; a block covers the one person who must not return.
- Removed rooms kept until someone wipes them, a soft delete forever: content
  nobody restores would never really go, and disk and backups would keep it
  indefinitely.
- An immediate wipe for every removal: a mistaken or hostile removal by one
  admin or overseer would be beyond repair for everyone else.
- Counting a removed private room toward its room creator's five: a creator
  would be kept from creating rooms for days by a removal they did not make.
- A `falky` command giving an account room access, for parity with an
  overseer taking it: a new operator power outside the request.

## Consequences

- An overseer who reads a room link can enter through it like anyone holding
  the link. Reading the link writes no log line; taking room access does, and
  either way the overseer appears in the room's access list.
- Taking room access is the one app action without a `falky` command.
- A block never binds an overseer: a room creator can remove an overseer's
  room access but cannot keep it out.
- A removed private room does not count toward its room creator's limit of five
  private rooms, and restoring it may take the room creator past the limit.
- Restoring a private room marks it used, so the wipe for going unused does not
  take it at once.
- Room guests keep their identity and session through a removal, even if the
  access link is replaced meanwhile, so a restore can bring them back. If the
  room is wiped instead, a room guest it leaves with nothing is deleted as by
  any wipe.
- A removed room's wipe date is its removal time plus the current setting, so
  changing `FALKY_ROOM_RESTORE_DAYS` moves every pending date, and shortening
  it can wipe removed rooms at the next pass.
- A removed room's files stay on disk and count toward the attachment quotas
  until its wipe.
- Backups and snapshots keep removed and wiped content until they rotate out.
- Migration `0022_account_grants.sql` drops `accounts.admin` and
  `accounts.private_rooms` after copying them. Rolling back means restoring a
  pre-upgrade snapshot with the older binary; an older binary started by hand on
  the migrated database fails wherever it reads either column instead of
  trusting stale flags.
