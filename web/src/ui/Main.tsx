import { useEffect, useRef, useState } from 'react';
import { answerKnock, dismissKnock, endVoiceConnection, otherVoiceConnections, voice } from '../app/controller';
import { dismissRoomLink, retryRoomLink } from '../app/roomAccess';
import { useApp } from '../app/store';
import { t } from '../strings';
import { Button } from './Button';
import { Chat } from './Chat';
import { ChatTicker } from './ChatTicker';
import { Dock } from './Dock';
import { Icon } from './Icon';
import { NameConflict } from './Screens';
import { RoomGoneNotice } from './PrivateRoom';
import { Rooms } from './Rooms';
import { Stage } from './Stage';
import { useShortcuts } from './useShortcuts';
import { useTalk } from './useTalk';
import { LiveBackground, type LiveBackgroundHandle } from './LiveBackground';
import { Toast, TopNoticeSlot } from './Toast';
import './Main.css';

function Clock({ joinedAt }: { joinedAt: number }) {
  const [now, setNow] = useState(() => performance.now());
  useEffect(() => {
    const id = setInterval(() => setNow(performance.now()), 500);
    return () => clearInterval(id);
  }, []);
  const total = Math.max(0, Math.floor((now - joinedAt) / 1000));
  const hours = Math.floor(total / 3600);
  const mm = String(Math.floor((total % 3600) / 60)).padStart(2, '0');
  const ss = String(total % 60).padStart(2, '0');
  const text = hours ? `${hours}:${mm}:${ss}` : `${mm}:${ss}`;
  return <span>{t.inVoiceFor(text)}</span>;
}

export function Main() {
  useShortcuts();
  const holdToTalk = useTalk();
  const background = useRef<LiveBackgroundHandle>(null);
  const unreadCounter = useRef<HTMLSpanElement>(null);
  const room = useApp((s) => s.rooms.find((r) => r.id === s.viewedRoomId) ?? null);
  const voiceState = useApp((s) => s.voice);
  const voiceRoomName = useApp((s) => s.rooms.find((r) => r.id === s.voice.roomId)?.name);
  const chatOpen = useApp((s) => s.chatOpen);
  const roomsOpen = useApp((s) => s.roomsOpen);
  const live = useApp((s) => s.live);
  const knockCall = useApp((s) => s.knock);
  const rooms = useApp((s) => s.rooms);
  const nameTaken = useApp((s) => s.visitor?.nameTaken);
  // Beside Join: this person is already in a room's voice from another device or tab.
  const elsewhereId = useApp((s) => (s.voice.status === 'idle' ? otherVoiceConnections(s)[0]?.connectionId ?? null : null));
  const elsewhereRoom = useApp((s) => (elsewhereId ? otherVoiceConnections(s).find((c) => c.connectionId === elsewhereId)?.room.name ?? null : null));
  const [dismissedElsewhere, setDismissedElsewhere] = useState<string | null>(null);
  const [disconnecting, setDisconnecting] = useState(false);
  const roomGuest = useApp((s) => !!s.visitor?.roomGuest);
  const roomGone = useApp((s) => s.roomGone);
  const roomLinkProblem = useApp((s) => s.roomLinkProblem);

  useEffect(() => {
    document.body.classList.toggle('chat-open', chatOpen);
    document.body.classList.toggle('rooms-open', roomsOpen);
  }, [chatOpen, roomsOpen]);

  const inThisRoom = !!room && voiceState.roomId === room.id && voiceState.status !== 'idle';
  const inVoiceElsewhere = !!voiceRoomName && voiceState.status !== 'idle' && !inThisRoom;
  const joining = voiceState.status === 'joining' && voiceState.roomId === null;
  const banner = joining ? t.joining
    : live === 'reconnecting' ? t.reconnecting
    : voiceState.status === 'reconnecting' ? t.voiceReconnecting : null;

  return (
    <div className="screen room-screen">
      <span className="build-version">{import.meta.env.VITE_BUILD_VERSION}</span>
      <LiveBackground ref={background} unreadTarget={unreadCounter} />

      <div className="main">
        <Rooms
          room={room}
          status={!room ? (roomGuest ? null : <span>{t.noRoomsBody}</span>)
            : inThisRoom && voiceState.joinedAt ? <Clock joinedAt={voiceState.joinedAt} />
              : inVoiceElsewhere ? <span>{t.inOtherRoom(voiceRoomName)}</span>
                : <span>{room.occupancy.length ? t.notInVoice : t.nobodyInVoice}</span>}
        />
        {room ? <Stage room={room} background={background} /> : <div className="stage">{roomGuest && <RoomGoneNotice gone={roomGone} />}</div>}
        <div className="dock-space" />
        <Dock room={room} unreadRef={unreadCounter} holdToTalk={holdToTalk} />
      </div>

      <Chat room={room} />
      {room && <ChatTicker room={room} />}

      <TopNoticeSlot position="banner">
        {banner && <div className="banner"><span className="pulse" />{banner}</div>}
      </TopNoticeSlot>
      <Toast
        open={voiceState.audioBlocked && !!voiceState.roomId && voiceState.status !== 'reconnecting'}
        position="before"
        className="audio-blocked"
        title={t.audioPlaybackBlocked}
        action={<Button data-enable-voice-audio data-cue="none" onClick={() => voice.retryAudio()}>{t.enableAudio}</Button>}
      />
      <Toast
        open={!!roomLinkProblem}
        title={t.privateRooms.linkFailed}
        body={roomLinkProblem ? t.errors[roomLinkProblem] : undefined}
        action={<Button onClick={retryRoomLink}>{t.retry}</Button>}
        onDismiss={dismissRoomLink}
      />
      {knockCall && (
        <Toast
          key={knockCall.id}
          open
          role="alert"
          className="knock-toast"
          title={t.knockFrom(knockCall.fromName, rooms.find((r) => r.id === knockCall.roomId)?.name ?? '')}
          action={<Button variant="join" data-cue="none" onClick={() => answerKnock(knockCall.id)}><Icon name="mic" /><span className="tx">{t.join}</span></Button>}
          onDismiss={() => dismissKnock(knockCall.id)}
        />
      )}
      {elsewhereId && elsewhereRoom !== null && (
        <Toast
          key={elsewhereId}
          open={dismissedElsewhere !== elsewhereId}
          position="before"
          className="voice-elsewhere"
          title={t.voiceElsewhere(elsewhereRoom)}
          action={<Button disabled={disconnecting} onClick={() => {
            setDisconnecting(true);
            void endVoiceConnection(elsewhereId).finally(() => setDisconnecting(false));
          }}>{t.voiceDisconnect}</Button>}
          onDismiss={() => setDismissedElsewhere(elsewhereId)}
        />
      )}
      <TopNoticeSlot position="form">
        {nameTaken && <NameConflict />}
      </TopNoticeSlot>
    </div>
  );
}
