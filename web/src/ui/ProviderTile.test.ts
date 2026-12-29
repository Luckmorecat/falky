import { describe, expect, it } from 'vitest';
import { monogram, providerLook } from './ProviderTile';

describe('provider tiles', () => {
  it('gives password managers a monogram and a colour of their own', () => {
    expect(providerLook('Apple Passwords')).toMatchObject({ kind: 'mark', mark: 'A' });
    expect(providerLook('iCloud Keychain (Managed)')).toMatchObject({ kind: 'mark', mark: 'A' });
    expect(providerLook('Google Password Manager')).toMatchObject({ kind: 'mark', mark: 'G' });
    expect(providerLook('1Password')).toMatchObject({ kind: 'mark', mark: '1P' });
    expect(providerLook('Proton Pass')).toMatchObject({ kind: 'mark', mark: 'Pp' });
    expect(providerLook('KeePassXC')).toMatchObject({ kind: 'mark', mark: 'Kx' });
    expect(providerLook('KeePassDX')).toMatchObject({ kind: 'mark', mark: 'Kd' });
    expect(providerLook('Microsoft Password Manager')).toMatchObject({ kind: 'mark', mark: 'M' });
    const a = providerLook('Bitwarden'), b = providerLook('Dashlane');
    expect(a.kind === 'mark' && b.kind === 'mark' && a.palette !== b.palette).toBe(true);
  });

  it('draws hardware keys, Windows Hello and browser profiles as glyphs', () => {
    expect(providerLook('YubiKey 5 Series').kind).toBe('hardware');
    expect(providerLook('Google Titan Security Key').kind).toBe('hardware');
    expect(providerLook('Windows Hello').kind).toBe('face');
    expect(providerLook('Chrome on Mac').kind).toBe('laptop');
    expect(providerLook('Edge on Mac').kind).toBe('laptop');
    expect(providerLook('Chromium Browser').kind).toBe('laptop');
  });

  it('falls back to initials for a name nobody listed, and to a plain key for none', () => {
    expect(providerLook('Strongbox')).toMatchObject({ kind: 'mark', mark: 'S' });
    expect(providerLook('Roboform Pass')).toMatchObject({ kind: 'mark', mark: 'RP' });
    expect(providerLook(undefined)).toEqual({ kind: 'key' });
    expect(providerLook('  ')).toEqual({ kind: 'key' });
    expect(providerLook('—')).toEqual({ kind: 'key' });
    expect(monogram('ключ пристрою')).toBe('КП');
  });
});
