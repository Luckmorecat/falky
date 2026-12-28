import type { ReactNode } from 'react';
import { hashString, type PaletteName, paletteStyle, roomPalette } from '../fx/palette';
import { Icon } from './Icon';

/**
 * Who keeps a passkey, drawn as a tile: an app colour and a short monogram for password managers,
 * a glyph for hardware keys and device or browser authenticators, a plain key when nobody is named.
 * Monograms and glyphs are Falky's own; no maker's logo is drawn.
 */
export type ProviderLook =
  | { kind: 'mark'; mark: string; palette: PaletteName }
  | { kind: 'hardware' | 'face' | 'laptop'; palette: PaletteName }
  | { kind: 'key' };

const KNOWN: readonly [RegExp, ProviderLook][] = [
  [/yubikey|security key|titan|feitian|solokey|nitrokey|token2|onlykey|thetis|hid crescendo/i, { kind: 'hardware', palette: 'clay' }],
  [/windows hello/i, { kind: 'face', palette: 'sky' }],
  [/^(chrome|edge|chromium|brave|opera|vivaldi)\b/i, { kind: 'laptop', palette: 'ocean' }],
  [/apple|icloud/i, { kind: 'mark', mark: 'A', palette: 'aurora' }],
  [/google/i, { kind: 'mark', mark: 'G', palette: 'sky' }],
  [/samsung/i, { kind: 'mark', mark: 'S', palette: 'indigo' }],
  [/1password/i, { kind: 'mark', mark: '1P', palette: 'ocean' }],
  [/bitwarden/i, { kind: 'mark', mark: 'B', palette: 'violet' }],
  [/dashlane/i, { kind: 'mark', mark: 'D', palette: 'lagoon' }],
  [/proton/i, { kind: 'mark', mark: 'Pp', palette: 'plum' }],
  [/keepassxc/i, { kind: 'mark', mark: 'Kx', palette: 'moss' }],
  [/keepassdx/i, { kind: 'mark', mark: 'Kd', palette: 'lime' }],
  [/keepass/i, { kind: 'mark', mark: 'Kp', palette: 'moss' }],
  [/nordpass/i, { kind: 'mark', mark: 'N', palette: 'coral' }],
  [/keeper/i, { kind: 'mark', mark: 'K', palette: 'amber' }],
  [/enpass/i, { kind: 'mark', mark: 'E', palette: 'sunset' }],
  [/lastpass/i, { kind: 'mark', mark: 'L', palette: 'ruby' }],
  [/microsoft/i, { kind: 'mark', mark: 'M', palette: 'apricot' }],
];

/** Up to two letters from a name nobody listed: "Strongbox" → "S", "Roboform Pass" → "RP". */
export function monogram(name: string): string {
  const words = name.match(/[\p{L}\p{N}]+/gu) ?? [];
  if (!words.length) return '';
  const initials = words.slice(0, 2).map(word => word[0]!);
  return (initials.length > 1 ? initials.join('') : initials[0]!).toUpperCase();
}

export function providerLook(provider: string | undefined): ProviderLook {
  const name = provider?.trim();
  if (!name) return { kind: 'key' };
  for (const [pattern, look] of KNOWN) if (pattern.test(name)) return look;
  const mark = monogram(name);
  return mark ? { kind: 'mark', mark, palette: roomPalette(hashString(name)) } : { kind: 'key' };
}

const GLYPHS: Record<'hardware' | 'face' | 'laptop', ReactNode> = {
  // A key fob: the body with its touch pad, the plug on top.
  hardware: <><rect x="7.5" y="8.5" width="9" height="12.5" rx="3" /><path d="M9.5 8.5V3.5h5v5" /><circle cx="12" cy="15" r="1.6" /></>,
  // A face inside a scanner's corners.
  face: <><path d="M4 8.5V6.5a2.5 2.5 0 0 1 2.5-2.5h2M15.5 4h2A2.5 2.5 0 0 1 20 6.5v2M20 15.5v2a2.5 2.5 0 0 1-2.5 2.5h-2M8.5 20h-2A2.5 2.5 0 0 1 4 17.5v-2" /><path d="M9.5 10v.5M14.5 10v.5M9.5 14.5c.7.7 1.5 1 2.5 1s1.8-.3 2.5-1" /></>,
  // A laptop: the screen and its base.
  laptop: <><rect x="5" y="5" width="14" height="10" rx="2" /><path d="M2.5 18.5h19" /></>,
};

export function ProviderTile({ provider, className = '' }: { provider?: string; className?: string }) {
  const look = providerLook(provider);
  if (look.kind === 'key') return <span className={`key-tile plain ${className}`} aria-hidden="true"><Icon name="key" /></span>;
  return (
    <span className={`key-tile ${look.kind} ${className}`} style={paletteStyle(look.palette)} aria-hidden="true" data-mark={look.kind === 'mark' ? look.mark.length : undefined}>
      {look.kind === 'mark'
        ? <span className="key-mark">{look.mark}</span>
        : <svg className="i" viewBox="0 0 24 24" aria-hidden="true">{GLYPHS[look.kind]}</svg>}
    </span>
  );
}
