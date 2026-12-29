/** Two passes on one canvas: a theme surface and a shared field of voice-reactive dots. */
import { oklchToRgb } from './orbRenderer';
import { PALETTES, themedPalette } from './palette';
import { UNREAD_BEACON_GLSL, type BeaconFrame } from './unreadBeacon';
import { THEME_WAVE_GLSL, type ThemeFrame } from './themeWave';
import { FRAME_INTERVAL } from './ticker';
import { createVoiceField, HISTORY, SAMPLE_INTERVAL, type VoiceSource } from './voiceField';

function vertexSource(count: number): string {
  return `
precision highp float;
attribute vec2 aPoint;
uniform vec2 uSize;
uniform float uTime, uDpr, uStrength, uSpread, uHistoryPhase;
${THEME_WAVE_GLSL}
${UNREAD_BEACON_GLSL}
uniform float uActive[${count}];
uniform vec4 uVoices[${count}];
uniform vec3 uColorsDark[${count}], uColorsLight[${count}];
uniform vec4 uHistory[${count * (HISTORY / 4)}];
varying vec4 vColor;

float hash(vec2 p) {
  vec3 p3 = fract(vec3(p.xyx) * .1031);
  p3 += dot(p3, p3.yzx + 33.33);
  return fract((p3.x + p3.y) * p3.z);
}
float noise(vec2 p) {
  vec2 cell = floor(p), f = fract(p);
  f = f * f * (3. - 2. * f);
  return mix(mix(hash(cell), hash(cell + vec2(1., 0.)), f.x),
             mix(hash(cell + vec2(0., 1.)), hash(cell + vec2(1., 1.)), f.x), f.y);
}
float historyLevel(int voice, int index) {
  vec4 samples = uHistory[voice * ${HISTORY / 4} + index / 4];
  float channel = mod(float(index), 4.);
  return channel < .5 ? samples.x : channel < 1.5 ? samples.y : channel < 2.5 ? samples.z : samples.w;
}
float arrivingLevel(int voice, float delay) {
  // History contains fixed-time samples. Slide between them every frame;
  // shifting the buffer without this phase makes distant dots jump at 10 Hz.
  float sample = clamp((delay - uHistoryPhase) / ${SAMPLE_INTERVAL}, 0., ${HISTORY - 1}.);
  int a = int(floor(sample));
  int b = int(min(floor(sample) + 1., ${HISTORY - 1}.));
  float level = mix(historyLevel(voice, a), historyLevel(voice, b), fract(sample));
  if (delay < uHistoryPhase) {
    level = mix(uVoices[voice].z, historyLevel(voice, 0), delay / max(uHistoryPhase, .0001));
  }
  return level * (1. - smoothstep(2.5, 3.1, delay));
}

void main() {
  vec2 p = aPoint;
  float light, activity;
  vec2 themeOffset;
  vec3 themeTint;
  themeDot(aPoint, light, themeOffset, themeTint, activity);
  vec2 offset = vec2(0.);
  vec3 color = vec3(0.);
  float energy = 0.;
  for (int i = 0; i < ${count}; i++) {
    if (uActive[i] < .5) continue;
    vec4 voice = uVoices[i];
    vec2 delta = p - voice.xy;
    float distance = length(delta);
    vec2 outward = delta / max(distance, 1.);
    float seed = float(i) * 17.31 + 3.7;
    // A slow, direction-based wobble keeps the halo round but never a perfect circle.
    float wobble = noise(outward * 1.4 + seed + uTime * .12) - .5;
    // Source strength is anchored at the orb's edge, never at a wandering noise patch.
    float fromEdge = max(0., distance - voice.w * (1. + wobble * .28));
    float delay = fromEdge / 220.;
    float level = arrivingLevel(i, delay);
    if (level < .001) continue;
    float t = (uTime - delay) * .22 + seed;
    vec2 q = delta / 125. + seed;
    // Bend the noise domain so the moving patches never form concentric fronts.
    vec2 warp = vec2(noise(q * .57 + vec2(t * .29, -t * .21)),
                     noise(q * .57 + vec2(-t * .24, t * .33) + 19.7));
    q += (warp - .5) * 1.4 + vec2(t * .22, -t * .17);
    // Analytic curl avoids four extra noise samples per point and voice.
    float x = q.x * 1.3 + t * .3, y = q.y * .9 - t * .4;
    float diagonal = q.x * .7 + q.y * 1.6 - t * .6;
    float crosswise = q.x * 1.9 - q.y * .6 + t * .2;
    float dx = 1.3 * cos(x) * cos(y) + .35 * cos(diagonal) - .665 * sin(crosswise);
    float dy = -.9 * sin(x) * sin(y) + .8 * cos(diagonal) + .21 * sin(crosswise);
    float falloff = exp(-fromEdge / uSpread * 3.2);
    float patches = smoothstep(.18, .8, noise(q * .73 + 8.3));
    // Mostly an even halo; the patches only add a little texture.
    float force = level * uStrength * falloff * (.7 + patches * .3);
    // Mostly a gentle outward breath; a little curl keeps it from looking mechanical.
    offset += (vec2(dy, -dx) * .22 + outward * .6) * force * 34.;
    color += mix(uColorsDark[i], uColorsLight[i], light) * force;
    energy += force;
  }
  vec2 beaconOffset;
  float beaconGlow;
  unreadBeacon(aPoint, beaconOffset, beaconGlow);
  p += offset + themeOffset + beaconOffset;
  float glow = clamp(energy, 0., 1.);
  vec3 ink = mix(mix(vec3(1.), vec3(0.), light), themeTint, activity * .75);
  float opacity = .09 + .03 * light + activity * .48;
  vColor = vec4(mix(ink, color / max(energy, .001), min(1., glow * 2.)), mix(opacity, .85, glow));
  vec3 beaconInk = mix(vec3(.675, .906, .812), vec3(.094, .408, .337), light);
  vColor.rgb = mix(vColor.rgb, beaconInk, min(1., beaconGlow * 2.));
  vColor.a = max(vColor.a, beaconGlow * .85);
  gl_Position = vec4(p.x / uSize.x * 2. - 1., 1. - p.y / uSize.y * 2., 0., 1.);
  gl_PointSize = (2.1 + glow * 2.8 + activity * 1.6 + min(1., beaconGlow) * 2.8) * uDpr;
}`;
}
const fragment = `
precision mediump float;
varying vec4 vColor;
void main() {
  float d = length(gl_PointCoord - .5) * 2.;
  float alpha = (1. - smoothstep(.5, 1., d)) * vColor.a;
  gl_FragColor = vec4(vColor.rgb * alpha, alpha);
}`;

/** `--bg` in styles.css for either theme; the surface stays opaque while CSS changes underneath. */
const SURFACE = { dark: [22 / 255, 22 / 255, 21 / 255], light: [1, 1, 1] } as const;
const glsl = (colour: readonly number[]) => `vec3(${colour.map((c) => c.toFixed(6)).join(', ')})`;

/**
 * The front is a soft edge hundreds of pixels wide over slow terrain, so where it
 * stands is worked out at the crossings of a net and drawn smoothly between them:
 * the terrain at every pixel is far too much for a graphics chip at full screen.
 */
const NET_CELL = 12;
const surfaceVertex = `
precision highp float;
attribute vec2 aPoint;
uniform vec2 uSize;
varying float vAhead;
${THEME_WAVE_GLSL}
void main() {
  vAhead = frontDistance(aPoint * uSize);
  gl_Position = vec4(aPoint.x * 2. - 1., 1. - aPoint.y * 2., 0., 1.);
}`;
const surfaceFragment = `
precision highp float;
varying float vAhead;
uniform float uThemeFromLight;
void main() {
  float coverage = 1. - smoothstep(-140., 140., vAhead);
  gl_FragColor = vec4(mix(${glsl(SURFACE.dark)}, ${glsl(SURFACE.light)}, mix(coverage, 1. - coverage, uThemeFromLight)), 1.);
}`;

/**
 * A net over a surface of this size in CSS pixels: its crossings as parts of the
 * surface, and one strip of triangles through its rows. A huge surface gets larger
 * cells, since 16 bits must be enough to number the crossings.
 */
export function createNet(width: number, height: number): { points: Float32Array; strip: Uint16Array } {
  const cell = Math.max(NET_CELL, Math.sqrt(width * height / 60_000));
  const columns = Math.ceil(width / cell), rows = Math.ceil(height / cell);
  const points = new Float32Array((columns + 1) * (rows + 1) * 2);
  const strip = new Uint16Array(rows * (2 * columns + 4));
  let p = 0, s = 0;
  for (let y = 0; y <= rows; y++) for (let x = 0; x <= columns; x++) { points[p++] = x / columns; points[p++] = y / rows; }
  for (let y = 0; y < rows; y++) {
    const above = y * (columns + 1), below = above + columns + 1;
    // Repeating a point at each end folds the strip back to the next row's start without drawing.
    strip[s++] = above;
    for (let x = 0; x <= columns; x++) { strip[s++] = above + x; strip[s++] = below + x; }
    strip[s++] = below + columns;
  }
  return { points, strip };
}

/** How many voices to build the dots' shader for: with room to spare, since building it again holds up a frame. */
export function voiceCapacity(voices: number, most: number): number {
  return Math.min(most, 2 ** Math.ceil(Math.log2(Math.max(4, voices))));
}

export function createBackground(canvas: HTMLCanvasElement, initialSources: VoiceSource[]) {
  const gl = canvas.getContext('webgl', { alpha: true, antialias: false, depth: false, premultipliedAlpha: true, powerPreference: 'high-performance' });
  if (!gl) return null; // The CSS dots remain visible when WebGL isn't available.
  const maxVoices = Math.floor(((gl.getParameter(gl.MAX_VERTEX_UNIFORM_VECTORS) as number) - 17) / 12);
  const build = (vertex: string, fragment: string) => {
    const program = gl.createProgram();
    if (!program) return null;
    const shaders: WebGLShader[] = [];
    for (const [type, source] of [[gl.VERTEX_SHADER, vertex], [gl.FRAGMENT_SHADER, fragment]] as const) {
      const shader = gl.createShader(type);
      if (!shader) {
        shaders.forEach((entry) => gl.deleteShader(entry));
        gl.deleteProgram(program);
        return null;
      }
      shaders.push(shader);
      gl.shaderSource(shader, source);
      gl.compileShader(shader);
      gl.attachShader(program, shader);
    }
    gl.linkProgram(program);
    shaders.forEach((shader) => { gl.detachShader(program, shader); gl.deleteShader(shader); });
    if (gl.getProgramParameter(program, gl.LINK_STATUS)) return program;
    gl.deleteProgram(program);
    return null;
  };
  const surface = build(surfaceVertex, surfaceFragment);
  if (!surface) return null;
  let program: WebGLProgram | null = null;
  let uniforms: Record<string, WebGLUniformLocation | null> = {};
  let attribute = 0;
  let count = 0;
  let sources: VoiceSource[] = [];
  let field = createVoiceField(1);
  let colorsDark = new Float32Array(3);
  let colorsLight = new Float32Array(3);
  const surfaceUniforms = Object.fromEntries(['uSize', 'uTheme', 'uThemeFromLight'].map((name) => [name, gl.getUniformLocation(surface, name)]));
  const surfaceAttribute = gl.getAttribLocation(surface, 'aPoint');
  const surfaceBuffer = gl.createBuffer();
  const surfaceStrip = gl.createBuffer();
  const buffer = gl.createBuffer();
  if (!buffer || !surfaceBuffer || !surfaceStrip) {
    gl.deleteBuffer(buffer);
    gl.deleteBuffer(surfaceBuffer);
    gl.deleteBuffer(surfaceStrip);
    gl.deleteProgram(surface);
    return null;
  }
  gl.bindBuffer(gl.ELEMENT_ARRAY_BUFFER, surfaceStrip);
  gl.blendFunc(gl.ONE, gl.ONE_MINUS_SRC_ALPHA);
  let width = 0;
  let height = 0;
  let points = 0;
  /** Length of the net's strip; 0 until a wave needs one for the current size. */
  let strip = 0;
  let geometryDirty = true;
  let measuredDpr = 0;
  let beaconTarget: HTMLElement | undefined;
  let beaconX = 0, beaconY = 0;
  let drawn: { beaconPhase: number; beaconStrength: number; time: number; strength: number; spread: number; reduced: boolean; moving: boolean; theme: ThemeFrame } | undefined;
  const invalidate = () => { geometryDirty = true; };
  const resized = new ResizeObserver(invalidate);
  resized.observe(canvas);
  const setSources = (next: VoiceSource[]): boolean => {
    // Keep the theme wave when a room exceeds the voice uniform budget.
    if (next.length > maxVoices) next = [];
    const nextCount = Math.max(count, voiceCapacity(next.length, maxVoices));
    const changed = count !== nextCount || next.length !== sources.length
      || next.some((source, i) => source.element !== sources[i]?.element || source.palette !== sources[i]?.palette);
    if (count !== nextCount) {
      const nextProgram = build(vertexSource(nextCount), fragment);
      if (!nextProgram) return false;
      gl.deleteProgram(program);
      program = nextProgram;
      count = nextCount;
      attribute = gl.getAttribLocation(program, 'aPoint');
      uniforms = Object.fromEntries(['uBeacon', 'uSize', 'uTime', 'uDpr', 'uStrength', 'uSpread', 'uTheme', 'uThemeDirection', 'uThemeFromLight', 'uHistoryPhase', 'uActive[0]', 'uVoices[0]', 'uColorsDark[0]', 'uColorsLight[0]', 'uHistory[0]'].map((name) => [name, gl.getUniformLocation(nextProgram, name)]));
      field = createVoiceField(count);
      colorsDark = new Float32Array(count * 3);
      colorsLight = new Float32Array(count * 3);
    }
    if (changed) {
      for (const source of sources) resized.unobserve(source.element);
      for (let i = 0; i < next.length; i++) {
        const source = next[i]!;
        resized.observe(source.element);
        colorsDark.set(oklchToRgb(PALETTES[source.palette][1]), i * 3);
        colorsLight.set(oklchToRgb(themedPalette(source.palette, true)[0]), i * 3);
      }
      field.clear();
      geometryDirty = true;
      drawn = undefined;
    }
    sources = next;
    return true;
  };
  if (!setSources(initialSources)) {
    resized.disconnect();
    gl.deleteBuffer(buffer);
    gl.deleteBuffer(surfaceBuffer);
    gl.deleteBuffer(surfaceStrip);
    gl.deleteProgram(surface);
    return null;
  }
  window.addEventListener('resize', invalidate);
  document.fonts.addEventListener('loadingdone', invalidate);
  const debugRenderer = gl.getExtension('WEBGL_debug_renderer_info');
  const renderer = String(gl.getParameter(debugRenderer ? debugRenderer.UNMASKED_RENDERER_WEBGL : gl.RENDERER));
  canvas.dataset.ready = 'true';

  return {
    renderer,
    setSources,
    invalidateLayout: invalidate,
    draw(time: number, strength: number, spread: number, reduced: boolean, theme: ThemeFrame,
      beacon?: { element: HTMLElement; frame: BeaconFrame }) {
      if (gl.isContextLost()) { delete canvas.dataset.ready; return; }
      if (beaconTarget !== beacon?.element) {
        if (beaconTarget) resized.unobserve(beaconTarget);
        beaconTarget = beacon?.element;
        if (beaconTarget) resized.observe(beaconTarget);
        geometryDirty = true;
      }
      const { voices, history, active } = field;
      // Tiny soft points don't benefit from a full 2x/3x screen-sized buffer.
      const dpr = Math.min(devicePixelRatio || 1, 1.5);
      const layoutChanged = geometryDirty || measuredDpr !== dpr;
      if (layoutChanged) {
        const bounds = canvas.getBoundingClientRect();
        geometryDirty = false;
        const sizeChanged = width !== bounds.width || height !== bounds.height || measuredDpr !== dpr;
        measuredDpr = dpr;
        width = bounds.width;
        height = bounds.height;
        if (sizeChanged) {
          canvas.width = Math.round(width * dpr);
          canvas.height = Math.round(height * dpr);
          const positions: number[] = [];
          for (let y = 10; y < height; y += 20) for (let x = 10; x < width; x += 20) positions.push(x, y);
          points = positions.length / 2;
          strip = 0;
          gl.bindBuffer(gl.ARRAY_BUFFER, buffer);
          gl.bufferData(gl.ARRAY_BUFFER, new Float32Array(positions), gl.STATIC_DRAW);
          gl.viewport(0, 0, canvas.width, canvas.height);
        }
        if (beaconTarget) {
          const rect = beaconTarget.getBoundingClientRect();
          beaconX = rect.left + rect.width / 2 - bounds.left;
          beaconY = rect.top + rect.height / 2 - bounds.top;
        }
        for (let i = 0; i < Math.min(sources.length, count); i++) {
          const rect = sources[i]!.element.getBoundingClientRect();
          voices[i * 4] = rect.left + rect.width / 2 - bounds.left;
          voices[i * 4 + 1] = rect.top + rect.height / 2 - bounds.top;
          voices[i * 4 + 3] = Math.min(rect.width, rect.height) * .5;
        }
      }
      if (!width || !height) return;
      const voice = field.update(time, sources);
      const themeChanged = drawn?.theme.progress !== theme.progress || drawn?.theme.direction !== theme.direction || drawn?.theme.fromLight !== theme.fromLight;
      const beaconPhase = beacon?.frame.phase ?? 0;
      const beaconStrength = beacon?.frame.strength ?? 0;
      const beaconChanged = drawn?.beaconStrength !== beaconStrength || (beaconStrength > 0 && drawn?.beaconPhase !== beaconPhase);
      const moving = !reduced && ((strength > 0 && voice.moving) || beaconStrength > 0);
      const settled = !layoutChanged && !themeChanged && drawn && drawn.strength === strength && drawn.spread === spread && drawn.reduced === reduced && drawn.moving === moving;
      // Keep the last frame while paused or silent, rather than clearing a
      // screen-sized buffer every frame just to draw the identical dot grid.
      if (settled && (moving ? time - drawn!.time < FRAME_INTERVAL : !beaconChanged)) return;
      if (theme.progress > 0 && theme.progress < 1) {
        gl.disable(gl.BLEND);
        gl.useProgram(surface);
        gl.bindBuffer(gl.ARRAY_BUFFER, surfaceBuffer);
        if (!strip) {
          const net = createNet(width, height);
          gl.bufferData(gl.ARRAY_BUFFER, net.points, gl.STATIC_DRAW);
          gl.bufferData(gl.ELEMENT_ARRAY_BUFFER, net.strip, gl.STATIC_DRAW);
          strip = net.strip.length;
        }
        gl.enableVertexAttribArray(surfaceAttribute);
        gl.vertexAttribPointer(surfaceAttribute, 2, gl.FLOAT, false, 0, 0);
        gl.uniform2f(surfaceUniforms.uSize!, width, height);
        gl.uniform1f(surfaceUniforms.uTheme!, theme.progress);
        gl.uniform1f(surfaceUniforms.uThemeFromLight!, theme.fromLight ? 1 : 0);
        gl.drawElements(gl.TRIANGLE_STRIP, strip, gl.UNSIGNED_SHORT, 0);
      } else {
        const [r, g, b] = theme.progress ? SURFACE.light : SURFACE.dark;
        gl.clearColor(r, g, b, 1);
        gl.clear(gl.COLOR_BUFFER_BIT);
      }
      gl.enable(gl.BLEND);
      gl.useProgram(program);
      gl.bindBuffer(gl.ARRAY_BUFFER, buffer);
      gl.enableVertexAttribArray(attribute);
      gl.vertexAttribPointer(attribute, 2, gl.FLOAT, false, 0, 0);
      gl.uniform4f(uniforms.uBeacon!, beaconX, beaconY, beaconPhase, beaconStrength);
      gl.uniform2f(uniforms.uSize!, width, height);
      gl.uniform1f(uniforms.uTime!, time);
      gl.uniform1f(uniforms.uDpr!, dpr);
      gl.uniform1f(uniforms.uStrength!, reduced ? 0 : strength);
      gl.uniform1f(uniforms.uSpread!, spread);
      gl.uniform1f(uniforms.uTheme!, theme.progress);
      gl.uniform1f(uniforms.uThemeDirection!, reduced ? 0 : theme.direction);
      gl.uniform1f(uniforms.uThemeFromLight!, theme.fromLight ? 1 : 0);
      gl.uniform1f(uniforms.uHistoryPhase!, voice.phase);
      gl.uniform1fv(uniforms['uActive[0]']!, active);
      gl.uniform4fv(uniforms['uVoices[0]']!, voices);
      gl.uniform3fv(uniforms['uColorsDark[0]']!, colorsDark);
      gl.uniform3fv(uniforms['uColorsLight[0]']!, colorsLight);
      gl.uniform4fv(uniforms['uHistory[0]']!, history);
      gl.drawArrays(gl.POINTS, 0, points);
      drawn = { beaconPhase, beaconStrength, time, strength, spread, reduced, moving, theme };
    },
    clear() {
      field.clear();
      drawn = undefined;
    },
    dispose() {
      delete canvas.dataset.ready;
      resized.disconnect();
      window.removeEventListener('resize', invalidate);
      document.fonts.removeEventListener('loadingdone', invalidate);
      gl.deleteBuffer(buffer);
      gl.deleteBuffer(surfaceBuffer);
      gl.deleteBuffer(surfaceStrip);
      gl.deleteProgram(program);
      gl.deleteProgram(surface);
      canvas.width = canvas.height = 1;
    },
  };
}
