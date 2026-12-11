import { useRef, useState } from 'react';
import { setShareVolume } from '../app/controller';
import { sayTick } from '../app/interfaceSounds';
import { prefs } from '../app/prefs';
import { t } from '../strings';
import { usesNativeAudio } from '../voice/nativeAudio';
import { Icon } from './Icon';
import { IconButton } from './IconButton';
import { MAX_VOLUME, settleVolume } from './volume';
import './Range.css';
import './ShareVolume.css';

/** How loud a screen share's sound is for this client, set apart from the sharer's voice. */
export function ShareVolume({ id, name }: { id: string; name: string }) {
  const [volume, setVolume] = useState(() => prefs.shareVolume(id));
  const byPointer = useRef(false);
  const silent = volume === 0;
  const percent = `${Math.round(volume * 100)}%`;

  const update = (value: number) => {
    setVolume(value);
    setShareVolume(id, value);
  };

  return (
    <div className="share-vol">
      <IconButton
        size="small"
        aria-label={silent ? t.unmuteShare(name) : t.muteShare(name)}
        aria-pressed={silent}
        onClick={() => update(silent ? prefs.shareVolumeBeforeMute(id) : 0)}
      >
        <Icon name={silent ? 'speakerOff' : 'speaker'} />
      </IconButton>
      {/* iOS ignores element volume, so its share sound is only on or off. */}
      {!usesNativeAudio() && (
        <span className="share-vol-range" data-tip={percent} data-tip-side="bottom">
          <input
            type="range"
            style={{ '--at': `${(volume / MAX_VOLUME) * 100}%` } as React.CSSProperties}
            aria-label={t.shareVolume(name)}
            aria-valuetext={percent}
            min="0"
            max={MAX_VOLUME}
            step="0.05"
            value={volume}
            onPointerDown={() => { byPointer.current = true; }}
            onKeyDown={() => { byPointer.current = false; }}
            onChange={(e) => {
              // Only a drag holds at 100%: arrow keys must be able to step past it.
              const value = byPointer.current ? settleVolume(Number(e.target.value)) : Number(e.target.value);
              if (value === volume) return;
              update(value);
              sayTick(value / MAX_VOLUME);
            }}
          />
        </span>
      )}
    </div>
  );
}
