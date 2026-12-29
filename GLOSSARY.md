# Falky

A private, self-hosted place for a small circle of friends to chat, talk by voice and share screens.

## People and access

**Access link**:
The reusable secret link that admits guests to this server. Replacing it ends the access it gave guests while accounts keep theirs and room guests keep their rooms.
_Avoid_: Account invitation, password, room link

**Identity**:
A lasting identity that owns messages and attachments, whether a guest or an account. Becoming an account preserves that identity.
_Avoid_: Visitor, user, member

**Guest**:
An identity admitted through the access link or a room link and remembered by one browser. Entering afresh in another browser creates a different guest.

**Room guest**:
A guest admitted only through room links, who sees nothing of this server beyond the private rooms they have room access to. Opening the access link makes them an ordinary guest with the same identity.
_Avoid_: Outsider, external guest

**Account**:
An identity with durable access established by accepting an account invitation and enrolling a passkey. The same account can use several browsers and keeps its name while away or disabled.

**Session**:
A browser's time-limited access to an identity, admitted as a guest or authenticated through an account. Several open tabs can share one session.

**Device approval**:
Signing another browser into an account with explicit consent from an existing account session, using a sign-in link and code or a QR code.

**Sign-in link**:
A temporary link whose issuer can approve one candidate using its confirmation code. It is separate from the guest access link and account invitation.
_Avoid_: Access link, account invitation

**Issuer**:
The account session that created a sign-in link and approves its candidate requests. A QR request has no issuer.

**Candidate**:
The browser asking to sign in through device approval.
_Avoid_: Target device

**Approver**:
The existing account session granting account access to a candidate. A sign-in link's issuer is its approver; a QR request selects its approver only on approval.
_Avoid_: Phone, owner

**Account invitation**:
A single-use invitation from the operator or an admin to become an account. It is separate from the shared access link.
_Avoid_: Access link, recovery link

**Recovery**:
Replacing an account's passkeys using a recovery code or an operator-issued recovery link. It preserves the account's identity, name and history while ending its previous access.

**Disabled account**:
An account whose access the operator or an admin has ended, with its identity, name and messages retained.

**Operator**:
The person with shell access to the host who runs the server and its `falky` commands. Not being an identity, the operator cannot take room access, but can otherwise do everything an overseer can and more, and alone makes and unmakes admins and overseers.
_Avoid_: Admin, overseer, owner

**Admin**:
An account the operator has allowed to manage ordinary rooms, removing and restoring them included, the access link, account invitations and accounts, including which accounts may create private rooms, from inside the app. Unless it is also an overseer, it learns nothing of private rooms it has no room access to. Only the operator grants or revokes it, and recovery stays with the operator.
_Avoid_: Operator, moderator, owner

**Overseer**:
An account the operator has allowed to do everything an admin can and to oversee every private room from inside the app: to see each one and who has room access to it, and to manage it as its room creator can. It reads a private room's messages or joins its voice only after taking room access, which shows like anyone's.
_Avoid_: Moderator, superadmin, owner

**Grant**:
A lasting power the operator gives an account beyond its own rooms: admin, overseer or the mark that lets it create private rooms, which admins can also give and take. Unlike a voice grant it belongs to the account rather than a session, and a disabled account can use none of its grants.
_Avoid_: Role, flag, permission

**Connected**:
Someone is connected while they have the app open. This is never shown to others.
_Avoid_: Online, present, active

**Name**:
What an identity is called, unique among connected identities. Accounts reserve their names even while away; a guest using a newly claimed account name receives another name. A room guest's name never keeps anyone else from theirs: on a clash the room guest receives another name.
_Avoid_: Handle, username, nickname

**Profile**:
An identity's visual appearance and personal decoration, separate from their name and access.

## Rooms and chat

**Room**:
A named place where people talk by voice and chat. Every room has both.
_Avoid_: Channel, voice channel, server, lobby

**Private room**:
A room that only identities with room access to it can see or enter, created by an account the operator or an admin allows to; overseers also see that it exists and who has room access, but not what is inside unless they take room access. It is wiped once it has gone unused for long enough.
_Avoid_: Hidden room, temporary room, secret room

**Ordinary room**:
A room that is not private, open to every account and every guest admitted through the access link, which the operator and admins create, rename, remove and restore. Room guests never see it.
_Avoid_: Public room, normal room

**Room link**:
The reusable secret link that gives whoever opens it room access to one private room, admitting them as a room guest if they are not on this server, unless they are blocked there. Its room creator and overseers can show and replace it; replacing it ends room guests' room access to that room while other identities keep theirs.
_Avoid_: Access link, invite

**Room access**:
An identity's lasting permission to see and enter one private room, gained by opening its room link or, for an overseer, by taking it. The room creator or an overseer can remove anyone's but the room creator's own.
_Avoid_: Membership, member, admission

**Blocked**:
An identity whose room access to a private room was removed, which that room's link no longer admits until its room creator or an overseer allows it again. A block never keeps out an overseer taking room access.
_Avoid_: Banned, kicked

**Room creator**:
The account that created a private room. It manages the room's room link and room access, as overseers can, and alone among the app's users can wipe the room; it can neither see nor restore the room while it is removed.
_Avoid_: Owner, admin, host

**Used**:
A private room is used whenever someone is in its voice or posts a message in it, and when it is restored. Looking at it does not count.
_Avoid_: Active, alive

**Removed room**:
A room an admin, an overseer or the operator has taken away from everyone at once, with everything in it kept so that it can be restored until its restore period ends, when it is wiped. Admins remove ordinary rooms and overseers private rooms.
_Avoid_: Archived room, deleted room, trash

**Restore period**:
How long a removed room can be restored before it is wiped, set by the operator.
_Avoid_: Retention, grace period

**Restore**:
Bringing a removed room back as it was, with its messages and attachments and, for a private room, its room link, room access and blocks. Admins restore ordinary rooms and overseers private rooms; a room creator cannot restore theirs.
_Avoid_: Undelete, unarchive, recover

**Wipe**:
Deleting a private room or a removed room for good with its messages, attachments, room access, room link and blocks. A removed room is wiped once its restore period ends, unless the operator wipes it sooner.
_Avoid_: Archive, close, expire, remove

**Message**:
Text, attachments, or both that someone posts in a room's chat, shown under the name they had when posting.
_Avoid_: Post, chat line

**Attachment**:
A file someone shares with a message. Before posting, it is a private draft belonging to their identity.
_Avoid_: Upload, media

## Voice

**Voice grant**:
A session's permission for one independent voice connection in one room, retained during participation and for ten minutes of continuous confirmed absence or nonuse, unless access expires or is revoked sooner. A session can hold several independent voice grants for the same or different rooms.

**Participant**:
One connection of an identity currently in a room's voice. The same identity can have several participants in the same or different rooms.
_Avoid_: Voice member, attendee

**Occupancy**:
The set of participants of a room at a given moment.
_Avoid_: Presence, voice members, roster

**Muted**:
A participant whose microphone is not heard by others.

**Deafened**:
A participant who hears no one and is also muted.

**Camera**:
A participant's camera picture, shown on their orb to the other participants of the same room.
_Avoid_: Video, webcam

**Screen share**:
A participant's screen, shown to the other participants of the same room.
_Avoid_: Stream, broadcast, screencast
