# Private rooms admit anyone holding their room link

[ADR-0008](0008-overseers-room-access-and-room-removal.md) reverses two parts
of this decision: one identity's room access can now be removed, with a block,
and overseers learn that a private room exists and who has room access to it
without having room access themselves. The rest stands.

Until now being on this server meant seeing every room: the operator created the
rooms, and the access link or an account admitted to all of them. Friends wanted
to open a room on the fly and bring in people who are not on the server, so an
account the operator allows can create a private room whose room link alone
admits whoever opens it. Someone with no other access becomes a room guest,
confined to the private rooms they have room access to. This makes room access
a second boundary beside server access, and every server-wide read or broadcast
must respect it in both directions: room guests learn nothing of the rest of the
server, and identities without room access learn nothing of a private room, not
even that it exists.

Room access is remembered per identity, so a group returns to its room without
the link. Replacing a room link mirrors the access link's rule: it ends room
guests' room access to that room, while accounts and guests of the access link
keep theirs. Replacing the access link ends guests' access to the server but not
their room access: a guest with room access carries on as a room guest. A room
guest who opens the access link keeps their identity. A room guest's name yields
to everyone else's rather than blocking it.

A private room lasts while it is used, by voice or by a posted message, and is
wiped after an operator-set period without use, 30 days by default. Its room
creator can wipe it sooner. A wipe is the first hard delete of rooms and
messages in the system: it removes the room, its messages, attachments, room
access and room link, and a room guest left with no room loses their identity.

Room links are meant to be handed to people outside the circle, so each private
room has its own attachment cap and expires its own oldest files first; its
files still count toward the server-wide quota, which stays the one bound on
disk use.

## Considered Options

- A room link that only opens a hidden room for people already on the server:
  much smaller, but inviting an outsider would still mean handing them the
  access link and every room's history.
- Disposable rooms deleted as soon as they empty: no retention to manage, but a
  group that meets again next week would lose its room and chat each time.
- Letting guests create private rooms: a guest is an anonymous holder of a
  shared link, who could then admit further outsiders unaccountably. Creation
  stays with allow-listed accounts until there is a permission system.
- Removing one identity's room access: left out. Replacing the link clears room
  guests, and a room guest in a new browser is a new identity anyway.

## Consequences

- Backups taken before a wipe still hold what was wiped until they rotate out.
- An outsider holding a valid room link can learn that a name is in use on the
  server by trying it and receiving another.
- A disabled or no longer allowed room creator's rooms carry on until they go
  unused; the operator can list and wipe private rooms.
