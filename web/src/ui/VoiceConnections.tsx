import { useEffect, useState } from 'react';
import { api, type VoiceConnection } from '../api/client';
import { endVoiceConnection } from '../app/controller';
import { useApp } from '../app/store';
import { t } from '../strings';
import { deviceName } from './deviceName';
import { Button } from './Button';
import { SettingsGroup } from './SettingsParts';
import './AccountPanel.css';

const time = (at: string) => new Date(at).toLocaleTimeString(t.locale, { hour: '2-digit', minute: '2-digit' });

/** This person's voice on their other devices and tabs, each of which can be disconnected from here. */
export function VoiceConnections({ active }: { active: boolean }) {
  const rooms = useApp((s) => s.rooms);
  const own = useApp((s) => s.voice.people.find((p) => p.local)?.id);
  // Occupancy changes whenever a connection comes or goes; it is the cue to list again.
  const occupancy = useApp((s) => s.rooms.map((r) => r.occupancy.map((p) => p.connectionId).join()).join('|'));
  const [connections, setConnections] = useState<VoiceConnection[]>([]);
  const [busy, setBusy] = useState<string | null>(null);

  useEffect(() => {
    if (!active) return;
    const abort = new AbortController();
    void api.voiceConnections(abort.signal).then(setConnections, () => {});
    return () => abort.abort();
  }, [active, occupancy]);

  const others = connections.filter((c) => c.connectionId !== own);
  if (!others.length) return null;
  return (
    <SettingsGroup title={t.voiceConnections} note={t.voiceConnectionsHint}>
      {others.map((c) => {
        const room = rooms.find((r) => r.id === c.roomId)?.name ?? '';
        const where = c.thisSession ? t.voiceOtherTab : deviceName(c.device);
        return (
          <div className="account-row" key={c.connectionId}>
            <div>
              <strong>{room}</strong>
              <p className="set-note">{where} · {c.connected ? t.voiceSince(time(c.since)) : t.voiceAway}</p>
            </div>
            <Button disabled={busy !== null} aria-label={`${t.voiceDisconnect}: ${room}, ${where}`} onClick={() => {
              setBusy(c.connectionId);
              void endVoiceConnection(c.connectionId).then((gone) => {
                setBusy(null);
                if (gone) setConnections((list) => list.filter((x) => x.connectionId !== c.connectionId));
              });
            }}>{t.voiceDisconnect}</Button>
          </div>
        );
      })}
    </SettingsGroup>
  );
}
