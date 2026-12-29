import { describe, expect, it } from 'vitest';
import { createNet, voiceCapacity } from './backgroundRenderer';

describe('voiceCapacity', () => {
  it('leaves room for people to join without building the shader again', () => {
    expect([0, 1, 4, 5, 8, 9].map((voices) => voiceCapacity(voices, 83))).toEqual([4, 4, 4, 8, 8, 16]);
  });

  it('stays within what the graphics card takes', () => {
    expect(voiceCapacity(17, 19)).toBe(19);
  });
});

describe('createNet', () => {
  it('covers the surface from corner to corner', () => {
    const { points, strip } = createNet(120, 60);
    expect([...points.slice(0, 2)]).toEqual([0, 0]);
    expect([...points.slice(-2)]).toEqual([1, 1]);
    // Ten by five cells of two triangles; the folds between rows have no area.
    let area = 0;
    for (let i = 0; i + 2 < strip.length; i++) {
      const [ax, ay, bx, by, cx, cy] = [0, 1, 2].flatMap((k) => [...points.slice(strip[i + k]! * 2, strip[i + k]! * 2 + 2)]) as [number, number, number, number, number, number];
      area += Math.abs((bx - ax) * (cy - ay) - (cx - ax) * (by - ay)) / 2;
    }
    expect(area).toBeCloseTo(1);
  });

  it('numbers every crossing of a huge or narrow surface within 16 bits', () => {
    for (const [width, height] of [[3840, 2160], [7680, 4320], [10_000, 900], [390, 844]] as const) {
      const { points, strip } = createNet(width, height);
      expect(points.length / 2).toBeLessThanOrEqual(65_536);
      expect(strip.at(-1)).toBe(points.length / 2 - 1);
    }
  });
});
