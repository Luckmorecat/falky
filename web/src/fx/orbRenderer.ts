import { SQUIRCLE_N } from './squircle';
import { effectsReduced, FRAME_INTERVAL, onTick } from './ticker';

/**
 * Draws every orb on one hidden WebGL context, then copies each result to the
 * orb's own canvas: browsers allow few contexts, and Falky runs next to games.
 * Someone silent is redrawn a few times a second, and a voice as often as the
 * eye can follow. Someone hidden is redrawn only when their picture is wrong,
 * as after a change of theme.
 *
 * An orb takes two passes. The flowing colours are most of the work and are
 * soft, so they are worked out small; the outline, the light and the grain are
 * cheap and sharp, so they are drawn at full size over them.
 */

/**
 * How an orb is lit; both are a flat picture painted per pixel, not a 3D model.
 * `flat` is a soft sphere fitted to the shape. `volume` adds a relief and a glow
 * while it talks, draws past the shape for that, and costs about twice as much.
 */
export type OrbLook = 'flat' | 'volume';

/** The most pixels an orb is drawn at; its shapes are soft, so more shows nothing. */
const MAX_SIZE: Record<OrbLook, number> = { flat: 512, volume: 768 };
/** The shared canvas is a square, as many of these steps wide as the largest orb on the page needs. */
const SHEET_STEP = 128;
const IDLE_INTERVAL = 1 / 15;

/** How much bigger than the shape a `volume` canvas is; ui/Orb.css makes it so. */
const VOLUME_PAD = 1.36;

const VERTEX = `
attribute vec2 aPos;
varying vec2 vUv;
void main() { vUv = aPos; gl_Position = vec4(aPos, 0., 1.); }`;

/** The most pixels across that the flowing colours are worked out at; finer than this looks the same. */
const FIELD_SIZE = 128;
const FIELD_COLUMNS = 4;
const FIELD_SHEET = FIELD_SIZE * FIELD_COLUMNS;

/** The part of the noise the colours are picked from, spread over a texture's 8 bits. */
const FIELD_RANGE = 'const float LOW = .36, SPAN = .42, RELIEF = 4.;';

/**
 * How the colours lie: `under` in red and `cloud` in green, and for `volume` how
 * steeply the cloud rises in blue and alpha.
 */
const field = (relief: boolean) => `
precision highp float;
varying vec2 vUv;
uniform float uSeed, uAngle, uFlow, uLevel, uEdge;
${FIELD_RANGE}

// Hashes the eight corners together, so that what they share is worked out once.
float noise(vec3 x) {
  vec3 i = floor(x), f = fract(x);
  f = f * f * (3. - 2. * f);
  vec3 a = fract(i * .3183099 + .1) * 17., b = fract((i + 1.) * .3183099 + .1) * 17.;
  vec4 px = vec4(a.x, b.x, a.x, b.x), py = vec4(a.yy, b.yy);
  vec4 product = px * py, sum = px + py;
  vec4 v = mix(fract(product * a.z * (sum + a.z)), fract(product * b.z * (sum + b.z)), f.z);
  vec2 row = mix(v.xz, v.yw, f.x);
  return mix(row.x, row.y, f.y);
}
float fbm(vec3 p) { return noise(p) * .84 + noise(p * 2.03 + 3.1) * .16; }

// Where on the turning colours a point of the surface lies.
vec3 place(vec3 n) {
  float c = cos(uAngle), s = sin(uAngle);
  vec3 p = vec3(c * n.x + s * n.z, n.y, -s * n.x + c * n.z);
  return vec3(p.x, .94 * p.y - .34 * p.z, .34 * p.y + .94 * p.z) * .95;
}

void main() {
  // The front of a ball laid flat, each part of it given an equal area; onField() is the way back.
  vec2 at = vUv / uEdge;
  float r2 = dot(at, at);
  if (r2 > 1.4) { gl_FragColor = vec4(0.); return; }
  vec3 n = vec3(at * sqrt(2. - r2), 1. - r2);

  vec3 p = place(n) + uSeed;
  vec2 q = vec2(fbm(p + vec3(0., 0., uFlow)), fbm(p + vec3(5.2, 1.3, -uFlow * .8)));
  float warp = 1.7 + uLevel * 1.1;
  vec3 pool = p + vec3(q, q.x) * warp;
  float cloud = fbm(pool);
  float under = fbm(p * 1.1 + vec3(q.yx, q.y) * warp + 7.7);
  vec2 rise = vec2(0.);
${relief ? `
  vec3 ref = place(n);
  rise = vec2(fbm(pool + place(n + vec3(.035, 0., 0.)) - ref), fbm(pool + place(n + vec3(0., .035, 0.)) - ref)) - cloud;
` : ''}
  gl_FragColor = vec4((vec2(under, cloud) - LOW) / SPAN, rise / .035 / RELIEF + .5);
}`;

/** Both looks pour the same colours over the same surface; only the light differs. */
const COMMON = `
precision highp float;
varying vec2 vUv;
uniform sampler2D uField;
uniform vec3 uBase, uBright, uDeep, uCore, uFieldAt;
uniform vec2 uOrigin;
uniform float uSeed, uLevel, uPixel;
const float N = ${SQUIRCLE_N.toFixed(2)};
${FIELD_RANGE}

// Light from the upper left, and halfway between it and the viewer.
const vec3 LIGHT = normalize(vec3(-.5, .62, .72));
const vec3 HALFWAY = normalize(LIGHT + vec3(0., 0., 1.));

// 1 on the outline, 0 in the middle, more than 1 outside; powers keeps |p|^N, which cost the most.
float shape(vec2 p, out vec2 powers) {
  powers = pow(abs(p) + 1e-5, vec2(N));
  return pow(powers.x + powers.y, 1. / N);
}

// Mix the coordinates before multiplying so grain cannot collapse along a row or column.
float grainHash(vec3 p) {
  p = fract(p * .1031);
  p += dot(p, p.zyx + 31.32);
  return fract((p.x + p.y) * p.z);
}
float grain() { return grainHash(vec3(gl_FragCoord.xy - uOrigin, uSeed)) - .5; }

vec4 onField(vec3 n) { return texture2D(uField, uFieldAt.xy + n.xy / sqrt(1. + n.z) * uFieldAt.z); }

// The poured colours where the field was read.
vec3 pour(vec4 read) {
  float under = read.r * SPAN + LOW, cloud = read.g * SPAN + LOW;
  vec3 col = mix(uBase, uDeep, smoothstep(.5, .74, under) * .85);
  col = mix(col, uBright, smoothstep(.4, .64, cloud));
  return mix(col, uCore, smoothstep(.54, .74, cloud) * (.82 + uLevel * .18));
}

// A soft sphere's surface, fitted to the shape: it bulges from every side alike.
vec3 fitted(vec2 uv, float d) {
  return vec3(uv / max(length(uv), 1e-4) * min(d, 1.), sqrt(max(0., 1. - d * d)));
}
`;

const FLAT = `${COMMON}
void main() {
  vec2 powers;
  float d = shape(vUv, powers);
  float alpha = smoothstep(1., 1. - uPixel * 1.6, d);
  if (alpha <= 0.) { gl_FragColor = vec4(0.); return; }

  vec3 n = fitted(vUv, d);
  vec3 col = pour(onField(n));

  // The shadow is in the orb's own colour, not grey.
  float diffuse = max(dot(n, LIGHT), 0.);
  vec3 shadow = mix(uDeep, uBase, .55) * .86;
  col = mix(col, shadow, (1. - smoothstep(.0, .72, diffuse)) * .62);
  float gloss = max(dot(n, HALFWAY), 0.);
  float gloss2 = gloss * gloss, gloss4 = gloss2 * gloss2;
  col += gloss4 * gloss4 * gloss4 * gloss2 * .07;

  col *= 1. + uLevel * .14;

  // The thin bright edge a soft sphere has, stronger while it talks.
  float edge = pow(1. - n.z, 3.2);
  col = mix(col, mix(uBright, vec3(1.), .35), edge * (.5 + uLevel * .5));

  col += grain() * .045;
  gl_FragColor = vec4(col * alpha, alpha);
}`;

const VOLUME = `${COMMON}
const float PAD = ${VOLUME_PAD.toFixed(2)};

void main() {
  vec2 uv = vUv * PAD, powers;
  float d = shape(uv, powers);
  float alpha = smoothstep(1., 1. - uPixel * 1.6, d);

  // Behind it: only the glow a voice feeds.
  float past = max(d - 1., 0.);
  float glow = exp(-past * (12. - 6.5 * uLevel)) * uLevel * .62 * smoothstep(.35, .12, past);
  vec4 behind = vec4(mix(uBase, uBright, .5) * glow, glow * .55);
  if (alpha <= 0.) { gl_FragColor = behind; return; }

  vec4 read = onField(fitted(uv, d));
  vec3 col = pour(read);

  // The real surface: flat in the middle and rolling away at the edges, so the
  // corners catch the light as well as the sides.
  vec2 slope = sign(uv) * powers / (abs(uv) + 1e-5) * d / (powers.x + powers.y);
  vec3 surface = vec3(slope * d / sqrt(max(.004, 1. - d * d)), 1.);

  // The poured colours stand slightly proud of it, as thick paint does.
  surface.xy -= (read.ba - .5) * RELIEF * .1;
  surface = normalize(surface);

  float diffuse = max(dot(surface, LIGHT), 0.);
  vec3 shadow = mix(uDeep, uBase, .32) * .6;
  col = mix(col, shadow, (1. - smoothstep(.08, .82, diffuse)) * .78);

  // Colour thrown back onto the far side, so the shadow does not go dead.
  col += uBright * pow(max(dot(surface, normalize(vec3(.55, -.72, .22))), 0.), 2.6) * .3;

  // A broad sheen and a small highlight.
  float gloss = max(dot(surface, HALFWAY), 0.);
  float gloss2 = gloss * gloss, gloss7 = gloss2 * gloss2 * gloss2 * gloss, gloss14 = gloss7 * gloss7;
  col += gloss7 * .09 + gloss14 * gloss14 * gloss14 * .16;

  // Lit from within while it talks.
  col += uCore * (1. - smoothstep(0., .9, d)) * uLevel * .2;
  col *= 1. + uLevel * .14;

  float away = 1. - surface.z, rim = away * away * away;
  col = mix(col, mix(uBright, vec3(1.), .4), rim * (.36 + uLevel * .5));

  col += grain() * .03;
  gl_FragColor = vec4(col * alpha, alpha) + behind * (1. - alpha);
}`;

const SOURCES: Record<OrbLook, { field: string; light: string }> = {
  flat: { field: field(false), light: FLAT },
  volume: { field: field(true), light: VOLUME },
};

const encode = (c: number) => Math.min(1, Math.max(0, c <= 0.0031308 ? 12.92 * c : 1.055 * c ** (1 / 2.4) - 0.055));

/** An `oklch(L C H)` colour as sRGB parts of one, the way the shaders take it. */
export function oklchToRgb(colour: string): [number, number, number] {
  const [L, C, H] = colour.slice(6, -1).split(' ').map(Number) as [number, number, number];
  const a = C * Math.cos(H * Math.PI / 180), b = C * Math.sin(H * Math.PI / 180);
  const l = (L + 0.3963377774 * a + 0.2158037573 * b) ** 3;
  const m = (L - 0.1055613458 * a - 0.0638541728 * b) ** 3;
  const s = (L - 0.0894841775 * a - 1.2914855480 * b) ** 3;
  return [
    encode(4.0767416621 * l - 3.3077115913 * m + 0.2309699292 * s),
    encode(-1.2684380046 * l + 2.6097574011 * m - 0.3413193965 * s),
    encode(-0.0041960863 * l - 0.7034186147 * m + 1.7076147010 * s),
  ];
}

/** Whether an orb is due for drawing, given how loud it is and when it last was. */
export function isDue(level: number, sinceLast: number): boolean {
  return sinceLast >= (level > 0.03 ? FRAME_INTERVAL : IDLE_INTERVAL);
}

interface Program {
  program: WebGLProgram;
  uniforms: Record<string, WebGLUniformLocation | null>;
}

interface Passes {
  field: Program;
  light: Program;
}

interface Painter {
  gl: WebGLRenderingContext;
  canvas: HTMLCanvasElement;
  /** Holds the flowing colours of up to a sheet of orbs between the two passes. */
  fields: WebGLFramebuffer;
  /** Built when first needed; null once a look turned out not to build here. */
  passes: Partial<Record<OrbLook, Passes | null>>;
}

let painter: Painter | null = null;
let unavailable = false;
let lost = false;
let look: OrbLook = 'flat';

function compile(gl: WebGLRenderingContext, type: number, source: string): WebGLShader | null {
  const shader = gl.createShader(type);
  if (!shader) return null;
  gl.shaderSource(shader, source);
  gl.compileShader(shader);
  return shader;
}

function build(gl: WebGLRenderingContext, source: string): Program | null {
  const program = gl.createProgram();
  const vertex = compile(gl, gl.VERTEX_SHADER, VERTEX);
  const fragment = compile(gl, gl.FRAGMENT_SHADER, source);
  if (!program || !vertex || !fragment) return null;
  gl.attachShader(program, vertex);
  gl.attachShader(program, fragment);
  gl.bindAttribLocation(program, 0, 'aPos');
  gl.linkProgram(program);
  if (!gl.getProgramParameter(program, gl.LINK_STATUS)) {
    console.warn('An orb shader did not build', gl.getProgramInfoLog(program));
    return null;
  }
  const uniforms: Program['uniforms'] = {};
  for (let i = 0; i < (gl.getProgramParameter(program, gl.ACTIVE_UNIFORMS) as number); i++) {
    const { name } = gl.getActiveUniform(program, i)!;
    uniforms[name] = gl.getUniformLocation(program, name);
  }
  return { program, uniforms };
}

function passesFor(p: Painter, wanted: OrbLook): Passes | null {
  const known = p.passes[wanted];
  if (known !== undefined) return known;
  const field = build(p.gl, SOURCES[wanted].field);
  const light = field && build(p.gl, SOURCES[wanted].light);
  return p.passes[wanted] = light && { field, light };
}

function setUp(canvas: HTMLCanvasElement, gl: WebGLRenderingContext): Painter | null {
  const vertices = gl.createBuffer();
  const texture = gl.createTexture();
  const fields = gl.createFramebuffer();
  if (!vertices || !texture || !fields) return null;
  const p: Painter = { gl, canvas, fields, passes: {} };
  if (!passesFor(p, 'flat')) return null;
  gl.bindBuffer(gl.ARRAY_BUFFER, vertices);
  gl.bufferData(gl.ARRAY_BUFFER, new Float32Array([-1, -1, 1, -1, -1, 1, 1, 1]), gl.STATIC_DRAW);
  gl.enableVertexAttribArray(0);
  gl.vertexAttribPointer(0, 2, gl.FLOAT, false, 0, 0);
  gl.bindTexture(gl.TEXTURE_2D, texture);
  gl.texImage2D(gl.TEXTURE_2D, 0, gl.RGBA, FIELD_SHEET, FIELD_SHEET, 0, gl.RGBA, gl.UNSIGNED_BYTE, null);
  gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MIN_FILTER, gl.LINEAR);
  gl.bindFramebuffer(gl.FRAMEBUFFER, fields);
  gl.framebufferTexture2D(gl.FRAMEBUFFER, gl.COLOR_ATTACHMENT0, gl.TEXTURE_2D, texture, 0);
  return p;
}

function getPainter(): Painter | null {
  if (painter || unavailable || lost) return painter;
  const canvas = document.createElement('canvas');
  canvas.width = canvas.height = SHEET_STEP;
  const gl = canvas.getContext('webgl', { alpha: true, premultipliedAlpha: true, antialias: false, depth: false, stencil: false, powerPreference: 'low-power' });
  painter = gl && setUp(canvas, gl);
  unavailable = !painter;
  if (gl) {
    canvas.addEventListener('webglcontextlost', (e) => {
      e.preventDefault();
      lost = true;
      painter = null;
      for (const orb of orbs) orb.root.classList.add('flat');
    });
    canvas.addEventListener('webglcontextrestored', () => {
      lost = false;
      painter = setUp(canvas, gl);
      unavailable = !painter;
      if (painter) refreshOrbLook(painter);
    });
  }
  return painter;
}

/** The look this machine can show: the wanted one, unless its shader did not build here. */
function shownLook(p: Painter | null): OrbLook {
  return look === 'volume' && p && passesFor(p, 'volume') ? 'volume' : 'flat';
}

function refreshOrbLook(p: Painter | null): void {
  const shown = shownLook(p);
  for (const orb of orbs) {
    orb.root.classList.toggle('volume', shown === 'volume');
    orb.stale = true;
  }
}

/** Changes how every orb is lit, at once; the new canvas size follows by itself. */
export function setOrbLook(next: OrbLook): void {
  if (next === look) return;
  look = next;
  refreshOrbLook(getPainter());
}

export interface OrbOptions {
  /** The orb's element: it gets `speaking` and `volume` and, without WebGL, `flat`. */
  root: HTMLElement;
  canvas: HTMLCanvasElement;
  seed: number;
  colors: readonly [string, string, string, string];
  /** The same palette for a light page; `colors` serves both when absent. */
  colorsLight?: readonly [string, string, string, string];
  level?: () => number;
  /** Drawn once and left alone, for small marks. */
  still?: boolean;
}

interface LiveOrb extends OrbOptions {
  ctx: CanvasRenderingContext2D | null;
  rgb: [number, number, number][];
  rgbLight: [number, number, number][];
  size: number;
  /** Its place on the shared canvas while it is drawn, from the bottom left. */
  x: number;
  y: number;
  lvl: number;
  drawnLvl: number;
  angle: number;
  flow: number;
  lastDraw: number;
  stale: boolean;
  speaking: boolean;
}

const orbs = new Set<LiveOrb>();
let stopTicking: (() => void) | null = null;

/** Places orbs in rows on a square from its bottom left; answers how many of them fit. */
export function packOrbs(wanted: Pick<LiveOrb, 'size' | 'x' | 'y'>[], side: number): number {
  let x = 0, y = 0, row = 0;
  for (const [i, orb] of wanted.entries()) {
    if (x + orb.size > side) { x = 0; y += row; row = 0; }
    if (x + orb.size > side || y + orb.size > side) return i;
    orb.x = x;
    orb.y = y;
    x += orb.size;
    row = Math.max(row, orb.size);
  }
  return wanted.length;
}

/** Whether orbs came, went or changed size since the shared canvas was last fitted to them. */
let sheetStale = true;

function fitSheet(canvas: HTMLCanvasElement): void {
  sheetStale = false;
  let largest = SHEET_STEP;
  for (const orb of orbs) largest = Math.max(largest, orb.size);
  const side = Math.ceil(largest / SHEET_STEP) * SHEET_STEP;
  if (canvas.width !== side) canvas.width = canvas.height = side;
}

/**
 * Draws as many of the orbs as the shared canvas holds, side by side, and answers
 * how many that was. Copying from a WebGL canvas saves all of it first, however
 * little is wanted. So small orbs share it, and it is no larger than one large orb:
 * usually one person talks, and room for the rest would be saved on every frame.
 */
function paintSheet(p: Painter, shown: OrbLook, due: LiveOrb[], time: number): number {
  const passes = passesFor(p, shown);
  if (!passes) return due.length;
  const { gl } = p;
  const side = p.canvas.width;
  const count = Math.min(packOrbs(due, side), FIELD_COLUMNS ** 2);
  const sheet = due.slice(0, count);
  const pad = shown === 'volume' ? VOLUME_PAD : 1;
  const tiles = sheet.map((orb, i) => {
    // Laid flat, the middle of a ball shrinks by a third, so a small orb is given a tile twice its size
    // to keep it sharp. One pixel around it is kept for smooth reading.
    const size = Math.min(FIELD_SIZE, Math.max(8, orb.size * 2));
    return { orb, size, edge: 1 - 2 / size, seed: (orb.seed % 997) / 13, x: (i % FIELD_COLUMNS) * FIELD_SIZE, y: Math.floor(i / FIELD_COLUMNS) * FIELD_SIZE };
  });

  let u = passes.field.uniforms;
  gl.useProgram(passes.field.program);
  gl.bindFramebuffer(gl.FRAMEBUFFER, p.fields);
  for (const { orb, size, edge, seed, x, y } of tiles) {
    gl.viewport(x, y, size, size);
    gl.uniform1f(u.uSeed!, seed);
    gl.uniform1f(u.uAngle!, orb.angle);
    gl.uniform1f(u.uFlow!, orb.flow);
    gl.uniform1f(u.uLevel!, orb.lvl);
    gl.uniform1f(u.uEdge!, edge);
    gl.drawArrays(gl.TRIANGLE_STRIP, 0, 4);
  }

  u = passes.light.uniforms;
  gl.useProgram(passes.light.program);
  gl.bindFramebuffer(gl.FRAMEBUFFER, null);
  for (const { orb, size, edge, seed, x, y } of tiles) {
    gl.viewport(orb.x, orb.y, orb.size, orb.size);
    const rgb = pageLight ? orb.rgbLight : orb.rgb;
    gl.uniform3fv(u.uBase!, rgb[0]!);
    gl.uniform3fv(u.uBright!, rgb[1]!);
    gl.uniform3fv(u.uDeep!, rgb[2]!);
    gl.uniform3fv(u.uCore!, rgb[3]!);
    gl.uniform1f(u.uSeed!, seed);
    gl.uniform1f(u.uLevel!, orb.lvl);
    gl.uniform1f(u.uPixel!, (2 * pad) / orb.size);
    gl.uniform2f(u.uOrigin!, orb.x, orb.y);
    const half = size / 2;
    gl.uniform3f(u.uFieldAt!, (x + half) / FIELD_SHEET, (y + half) / FIELD_SHEET, (half * edge) / FIELD_SHEET);
    gl.drawArrays(gl.TRIANGLE_STRIP, 0, 4);
  }

  // The context can be lost before the browser dispatches its loss event.
  if (gl.isContextLost()) return due.length;
  for (const orb of sheet) {
    orb.ctx!.clearRect(0, 0, orb.size, orb.size);
    orb.ctx!.drawImage(p.canvas, orb.x, side - orb.y - orb.size, orb.size, orb.size, 0, 0, orb.size, orb.size);
    orb.lastDraw = time;
    orb.drawnLvl = orb.lvl;
    if (orb.stale) orb.root.classList.remove('flat');
    orb.stale = false;
  }
  return count;
}

function paint(wanted: LiveOrb[], time: number): void {
  const p = getPainter();
  let due = wanted.filter((orb) => orb.ctx && orb.size);
  if (!p || !due.length) return;
  if (sheetStale) fitSheet(p.canvas);
  const shown = shownLook(p);
  while (due.length) due = due.slice(paintSheet(p, shown, due, time));
}

/** Whether an orb can be seen: a closed chat keeps its marks laid out. Older browsers cannot tell. */
const isShown = (orb: LiveOrb): boolean => orb.root.checkVisibility?.({ visibilityProperty: true }) ?? true;

/** Whether the page is light right now; a change repaints every orb in its colours for it. */
let pageLight = false;

/** When the current frame began: a clock read later in it would make the next frame seem to come too soon. */
let frameTime = 0;

function tick(time: number, dt: number): void {
  frameTime = time;
  const light = document.documentElement.dataset.theme === 'light';
  if (light !== pageLight) {
    pageLight = light;
    for (const orb of orbs) orb.stale = true;
  }
  const reduced = effectsReduced();
  const due: LiveOrb[] = [];
  for (const orb of orbs) {
    const target = orb.level ? orb.level() : 0;
    orb.lvl += (target - orb.lvl) * (1 - Math.exp(-dt * (target > orb.lvl ? 26 : 4.5)));
    if (orb.lvl > 0.22 !== orb.speaking && (orb.lvl > 0.22 || orb.lvl < 0.12)) {
      orb.speaking = orb.lvl > 0.22;
      orb.root.classList.toggle('speaking', orb.speaking);
    }
    if (orb.level || orb.speaking) {
      const wobble = reduced ? 0 : Math.sin(time * 5.1 + orb.seed) * 0.02 * orb.lvl;
      const scale = `scale(${(1 + orb.lvl * 0.09 + wobble).toFixed(3)},${(1 + orb.lvl * 0.09 - wobble).toFixed(3)})`;
      // A camera's picture lies on the orb and swells with it.
      for (const el of orb.root.children) (el as HTMLElement).style.transform = scale;
    }
    if (orb.still) {
      if (orb.stale) due.push(orb);
      continue;
    }
    if (!reduced) {
      orb.angle += dt * (0.07 + orb.lvl * 0.9);
      orb.flow += dt * (0.09 + orb.lvl * 1.5);
    }
    if (orb.stale || (reduced ? Math.abs(orb.lvl - orb.drawnLvl) > 0.03 : isDue(orb.lvl, time - orb.lastDraw))) due.push(orb);
  }
  // Asked after every orb was styled, so that the page works its styles out once.
  paint(due.filter((orb) => orb.stale || isShown(orb)), time);
}

let resized: ResizeObserver | null = null;

function onResized(entries: ResizeObserverEntry[]): void {
  const widths = new Map(entries.map((entry) => [entry.target, entry.contentRect.width]));
  const changed: LiveOrb[] = [];
  for (const orb of orbs) {
    const width = widths.get(orb.canvas);
    if (width === undefined) continue;
    const limit = MAX_SIZE[orb.root.classList.contains('volume') ? 'volume' : 'flat'];
    const size = Math.min(limit, Math.round(width * devicePixelRatio));
    if (size === orb.size) continue;
    orb.size = orb.canvas.width = orb.canvas.height = size;
    orb.stale = true;
    changed.push(orb);
  }
  if (!changed.length) return;
  sheetStale = true;
  // Resizing clears the canvas after this frame was drawn; paint it again now, or it shows empty for a frame.
  paint(changed, frameTime);
}

/** Starts drawing an orb; answers how to stop. */
export function addOrb(options: OrbOptions): () => void {
  const orb: LiveOrb = {
    ...options,
    ctx: options.canvas.getContext('2d'),
    rgb: options.colors.map(oklchToRgb),
    rgbLight: (options.colorsLight ?? options.colors).map(oklchToRgb),
    size: 0,
    x: 0,
    y: 0,
    lvl: 0,
    drawnLvl: 0,
    // Apart from the start, so that no two orbs turn and stir in step.
    angle: (options.seed % 628) / 100,
    flow: ((options.seed >>> 10) % 100) / 10,
    lastDraw: 0,
    stale: true,
    speaking: false,
  };
  const p = getPainter();
  options.root.classList.toggle('flat', !p || !orb.ctx);
  options.root.classList.toggle('volume', shownLook(p) === 'volume');
  resized ??= new ResizeObserver(onResized);
  resized.observe(options.canvas);
  orbs.add(orb);
  sheetStale = true;
  stopTicking ??= onTick(tick);
  return () => {
    resized?.unobserve(options.canvas);
    orbs.delete(orb);
    sheetStale = true;
    if (!orbs.size) {
      stopTicking?.();
      stopTicking = null;
    }
  };
}
