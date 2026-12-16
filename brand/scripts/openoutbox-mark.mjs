// openoutbox-mark.mjs: the OpenOutbox mark as brand.config.mjs hooks (two-colour format).
//
// One ring (ink, the body) opened at its upper right, and an arrow (the accent) that leaves through the opening:
// "out of the box". The ring is a circle of radius `r` drawn as a stroke `w` wide, with a gap of ±`gap` degrees
// around the arrow's direction and round ends. The arrow is a shaft from `start` units behind the ring's centre to
// a tip `tip` units beyond it, plus a head of two strokes `head` long at ±`spread` degrees from the shaft, all
// `aw` wide with round ends, pointing at `dir` degrees (screen angle: 0 = right, −45 = upper right).
//
// Every clearance between the arrow and the ring is a real gap, so the mark works on any ground and in one colour.
// `clearances()` measures them on the centre lines (distance minus both half widths); the module throws if one is
// below `minClear`, and the tests read them too. The ink is centred on the 32-unit grid.
//
// Every stroke is written as a filled outline, so the files carry plain filled paths that cutters, engravers and
// every renderer accept.
const n = (v) => +v.toFixed(3);
const RAD = Math.PI / 180;
const pt = (c, rad, deg) => [c[0] + rad * Math.cos(deg * RAD), c[1] + rad * Math.sin(deg * RAD)];
const add = (a, b, k = 1) => [a[0] + b[0] * k, a[1] + b[1] * k];
const unit = (deg) => [Math.cos(deg * RAD), Math.sin(deg * RAD)];

/** Distance from point p to the segment a–b. */
function segDist(p, a, b) {
  const dx = b[0] - a[0], dy = b[1] - a[1], L2 = dx * dx + dy * dy;
  const t = L2 ? Math.max(0, Math.min(1, ((p[0] - a[0]) * dx + (p[1] - a[1]) * dy) / L2)) : 0;
  return Math.hypot(p[0] - a[0] - t * dx, p[1] - a[1] - t * dy);
}

/** Arrow segments (centre lines) for ring centre c: shaft, upper head stroke, lower head stroke. */
function arrowSegs(c, g) {
  const u = unit(g.dir), S = add(c, u, -g.start), T = add(c, u, g.tip);
  const H1 = add(T, unit(g.dir + 180 - g.spread), g.head), H2 = add(T, unit(g.dir + 180 + g.spread), g.head);
  return { shaft: [S, T], h1: [T, H1], h2: [T, H2], S, T, H1, H2 };
}

/**
 * Clearances (grid units, on the 32 drawing) between the ring and each arrow stroke: the smallest distance between
 * their centre lines minus both half widths. Sampled every 0.05° along the ring's arc, ends included.
 */
export function clearances(g, c = [16, 16]) {
  const segs = arrowSegs(c, g), a0 = g.dir + g.gap, a1 = g.dir - g.gap + 360;
  const out = {};
  for (const k of ['shaft', 'h1', 'h2']) {
    let m = Infinity;
    for (let a = a0; a <= a1 + 1e-9; a += 0.05) m = Math.min(m, segDist(pt(c, g.r, a), ...segs[k]));
    out[k] = n(m - g.w / 2 - g.aw / 2);
  }
  out.min = Math.min(out.shaft, out.h1, out.h2);
  return out;
}

/** Filled outline of an arc stroke from angle a to angle b (deg, increasing = clockwise on screen), round ends. */
function arcStroke(c, g, a, b, k) {
  const ro = g.r + g.w / 2, ri = g.r - g.w / 2, h = g.w / 2, large = b - a > 180 ? 1 : 0;
  const P = (rad, deg) => pt(c, rad, deg).map((v) => n(v * k));
  const R = (v) => n(v * k);
  const [oa, ob, ia, ib] = [P(ro, a), P(ro, b), P(ri, a), P(ri, b)];
  return `M${oa[0]} ${oa[1]}A${R(ro)} ${R(ro)} 0 ${large} 1 ${ob[0]} ${ob[1]}A${R(h)} ${R(h)} 0 0 1 ${ib[0]} ${ib[1]}A${R(ri)} ${R(ri)} 0 ${large} 0 ${ia[0]} ${ia[1]}A${R(h)} ${R(h)} 0 0 1 ${oa[0]} ${oa[1]}Z`;
}

/** Filled outline of a straight stroke p → q, `w` wide, round ends (a capsule). */
function lineStroke(p, q, w, k) {
  const L = Math.hypot(q[0] - p[0], q[1] - p[1]), h = w / 2;
  const nx = (-(q[1] - p[1]) / L) * h, ny = ((q[0] - p[0]) / L) * h;
  const P = (x, y) => `${n(x * k)} ${n(y * k)}`, R = n(h * k);
  return `M${P(p[0] + nx, p[1] + ny)}L${P(q[0] + nx, q[1] + ny)}A${R} ${R} 0 0 0 ${P(q[0] - nx, q[1] - ny)}L${P(p[0] - nx, p[1] - ny)}A${R} ${R} 0 0 0 ${P(p[0] + nx, p[1] + ny)}Z`;
}

/** Ink bounds of the drawing for ring centre c (the ring keeps its four extremes while the gap stays under ±45°). */
function inkBox(c, g) {
  const ro = g.r + g.w / 2, s = arrowSegs(c, g), h = g.aw / 2;
  const xs = [c[0] - ro, c[0] + ro, ...[s.S, s.T, s.H1, s.H2].flatMap((p) => [p[0] - h, p[0] + h])];
  const ys = [c[1] - ro, c[1] + ro, ...[s.S, s.T, s.H1, s.H2].flatMap((p) => [p[1] - h, p[1] + h])];
  return { x1: Math.min(...xs), y1: Math.min(...ys), x2: Math.max(...xs), y2: Math.max(...ys) };
}

/**
 * The ring and the arrow. `k` scales the 32-unit drawing onto the hook's grid (1 for the mark, 0.5 for the small
 * mark, whose grid is 16). Returns the two-colour hook object plus the clearances (for the guide and tests).
 */
export function outbox(g, k = 1) {
  if (g.gap >= 45) throw new Error('outbox: gap must stay under ±45° (inkBox assumes the ring keeps its extremes)');
  const b0 = inkBox([0, 0], g);
  const c = [16 - (b0.x1 + b0.x2) / 2, 16 - (b0.y1 + b0.y2) / 2]; // ink centred on the 32 grid
  const b = inkBox(c, g), s = arrowSegs(c, g);
  const clear = clearances(g, c);
  if (clear.min < g.minClear) throw new Error(`outbox: arrow–ring clearance ${clear.min} < ${g.minClear} (${JSON.stringify(clear)})`);
  const ring = arcStroke(c, g, g.dir + g.gap, g.dir - g.gap + 360, k);
  const arrow = [lineStroke(s.S, s.T, g.aw, k), lineStroke(s.T, s.H1, g.aw, k), lineStroke(s.T, s.H2, g.aw, k)];
  const mid = (p, q, t = 0.5) => [p[0] + (q[0] - p[0]) * t, p[1] + (q[1] - p[1]) * t];
  // Probes: points well inside the arrow (shaft, both head strokes), for the 16 px colour test.
  const probes = [mid(s.S, s.T, 0.3), mid(s.S, s.T, 0.6), mid(s.T, s.H1, 0.6), mid(s.T, s.H2, 0.6)].map((p) => p.map((v) => n(v * k)));
  const circ = `M${n((c[0] - g.r) * k)} ${n(c[1] * k)}A${n(g.r * k)} ${n(g.r * k)} 0 1 1 ${n((c[0] + g.r) * k)} ${n(c[1] * k)}A${n(g.r * k)} ${n(g.r * k)} 0 1 1 ${n((c[0] - g.r) * k)} ${n(c[1] * k)}Z`;
  const axis = `M${n(s.S[0] * k)} ${n(s.S[1] * k)}L${n(s.T[0] * k)} ${n(s.T[1] * k)}`;
  return {
    body: [ring],
    accent: arrow,
    bbox: { x: n(b.x1 * k), y: n(b.y1 * k), w: n((b.x2 - b.x1) * k), h: n((b.y2 - b.y1) * k) },
    probes,
    parts: { ring: circ, axis },
    centre: c.map((v) => n(v * k)),
    clear: Object.fromEntries(Object.entries(clear).map(([key, v]) => [key, n(v * k)])),
  };
}

/**
 * Standard drawing (32 grid): ring radius 8, stroke 3.8 (as one OpenConsentry link), gap ±42° around the arrow;
 * arrow 3.8 wide at −45° (upper right), from 1.5 behind the centre to 14 beyond it, head strokes 4.6 long at ±45°.
 * Clearances: 1.55 at the shaft, 1.44 at the head (at least `minClear` = 1.2).
 */
export const OUTBOX = { r: 8, w: 3.8, gap: 42, dir: -45, aw: 3.8, start: 1.5, tip: 14, head: 4.6, spread: 45, minClear: 1.2 };
/**
 * Small drawing (below `markSmall.below`, 16 px grid = this 32-unit drawing at half scale): a larger ring (radius 10)
 * that fills more of the grid, heavier strokes (5), a wider gap (±44°) and wider clearances (at least 1.6 units =
 * 0.8 px at 16 px), so the ring and the arrow stay apart under anti-aliasing.
 */
export const OUTBOX_SMALL = { r: 10, w: 5, gap: 44, dir: -45, aw: 5, start: 1.5, tip: 17.5, head: 5.4, spread: 45, minClear: 1.6 };
