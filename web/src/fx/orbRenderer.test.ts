import { describe, expect, it } from 'vitest';
import { isDue, oklchToRgb, packOrbs } from './orbRenderer';

describe('isDue', () => {
  it('gives a voice every frame of an ordinary screen', () => {
    expect(isDue(0.5, 1 / 60)).toBe(true);
    expect(isDue(0.5, 1 / 100)).toBe(true);
  });

  it('gives a voice every other frame of a fast screen', () => {
    expect(isDue(0.5, 1 / 144)).toBe(false);
    expect(isDue(0.5, 2 / 144)).toBe(true);
  });

  it('keeps a silent orb to a few pictures a second', () => {
    expect(isDue(0, 0.016)).toBe(false);
    expect(isDue(0, 0.07)).toBe(true);
  });
});

describe('packOrbs', () => {
  const orbs = (...sizes: number[]) => sizes.map((size) => ({ size, x: -1, y: -1 }));

  it('places orbs side by side in rows, without overlap', () => {
    const placed = orbs(300, 200, 100, 300, 28);
    expect(packOrbs(placed, 640)).toBe(5);
    for (const [i, a] of placed.entries()) {
      expect(a.x >= 0 && a.y >= 0 && a.x + a.size <= 640 && a.y + a.size <= 640).toBe(true);
      for (const b of placed.slice(i + 1)) {
        expect(a.x + a.size <= b.x || b.x + b.size <= a.x || a.y + a.size <= b.y || b.y + b.size <= a.y).toBe(true);
      }
    }
  });

  it('answers how many fit, so that the rest go on the next sheet', () => {
    expect(packOrbs(orbs(484, 484, 484, 484, 484), 1024)).toBe(4);
    expect(packOrbs(orbs(768, 768), 1024)).toBe(1);
    expect(packOrbs(orbs(200), 128)).toBe(0);
  });
});

describe('oklchToRgb', () => {
  it('reads a colour as parts of one', () => {
    const [r, g, b] = oklchToRgb('oklch(0.672 0.148 254)');
    expect([r * 255, g * 255, b * 255].map(Math.round)).toEqual([79, 152, 238]);
  });

  it('keeps colours out of gamut within one', () => {
    expect(oklchToRgb('oklch(1 0.4 150)').every((c) => c >= 0 && c <= 1)).toBe(true);
  });
});
