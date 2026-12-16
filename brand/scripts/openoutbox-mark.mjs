// openoutbox-mark.mjs: the OpenOutbox mark as brand.config.mjs hooks (two-colour format).
//
// "The O on the road": OpenConsentry's O ring (ink, the body) with three speed lines behind it (the accent). The
// ring is a full circle of radius `r` drawn as a stroke `w` wide. The lines are horizontal strokes `lw` wide with
// round ends, at `dy` above, on and below the ring's centre; each ends `gap` units before the ring (a real gap,
// measured between the outlines), and the middle line is longer than the outer two.
//
// Every clearance is a real gap, so the mark works on any ground and in one colour. `clearances()` measures them
// (line to ring, and line to line); the module throws if one is below `minClear`, and the tests read them too. The
// ink is centred on the 32-unit grid.
//
// Every stroke is written as a filled outline, so the files carry plain filled paths that cutters, engravers and
// every renderer accept.
const n = (v) => +v.toFixed(3);

/** Line segments (centre lines) relative to ring centre c: [[x0, y], [x1, y]] for each speed line. */
function lineSegs(c, g) {
  return g.lines.map(({ dy, len }) => {
    const reach = g.r + g.w / 2 + g.gap + g.lw / 2; // distance from the ring's centre to the line's right end
    if (Math.abs(dy) >= reach) throw new Error('road: a speed line passes the ring entirely');
    const x1 = c[0] - Math.sqrt(reach * reach - dy * dy);
    return [[x1 - len, c[1] + dy], [x1, c[1] + dy]];
  });
}

/** Clearances (grid units, on the 32 drawing): each line to the ring, and neighbouring lines to each other. */
export function clearances(g, c = [16, 16]) {
  const segs = lineSegs(c, g);
  const ring = segs.map(([, q]) => Math.hypot(q[0] - c[0], q[1] - c[1]) - g.r - g.w / 2 - g.lw / 2);
  const ys = segs.map(([p]) => p[1]).sort((a, b) => a - b);
  const between = ys.slice(1).map((y, i) => y - ys[i] - g.lw);
  const out = { ring: n(Math.min(...ring)), lines: n(Math.min(...between)) };
  out.min = Math.min(out.ring, out.lines);
  return out;
}

/** Filled outline of a full ring of radius r and stroke w around c: outer circle clockwise, inner anticlockwise. */
function ringStroke(c, r, w, k) {
  const ro = (r + w / 2) * k, ri = (r - w / 2) * k, x = c[0] * k, y = c[1] * k;
  const circle = (rad, sweep) => `M${n(x - rad)} ${n(y)}A${n(rad)} ${n(rad)} 0 1 ${sweep} ${n(x + rad)} ${n(y)}A${n(rad)} ${n(rad)} 0 1 ${sweep} ${n(x - rad)} ${n(y)}Z`;
  return circle(ro, 1) + circle(ri, 0);
}

/** Filled outline of a straight stroke p → q, `w` wide, round ends (a capsule). */
function lineStroke(p, q, w, k) {
  const L = Math.hypot(q[0] - p[0], q[1] - p[1]), h = w / 2;
  const nx = (-(q[1] - p[1]) / L) * h, ny = ((q[0] - p[0]) / L) * h;
  const P = (x, y) => `${n(x * k)} ${n(y * k)}`, R = n(h * k);
  return `M${P(p[0] + nx, p[1] + ny)}L${P(q[0] + nx, q[1] + ny)}A${R} ${R} 0 0 0 ${P(q[0] - nx, q[1] - ny)}L${P(p[0] - nx, p[1] - ny)}A${R} ${R} 0 0 0 ${P(p[0] + nx, p[1] + ny)}Z`;
}

/** Ink bounds for ring centre c. */
function inkBox(c, g) {
  const ro = g.r + g.w / 2, h = g.lw / 2, segs = lineSegs(c, g);
  const xs = [c[0] - ro, c[0] + ro, ...segs.flatMap(([p, q]) => [p[0] - h, q[0] + h])];
  const ys = [c[1] - ro, c[1] + ro, ...segs.flatMap(([p]) => [p[1] - h, p[1] + h])];
  return { x1: Math.min(...xs), y1: Math.min(...ys), x2: Math.max(...xs), y2: Math.max(...ys) };
}

/**
 * The ring and the speed lines. `k` scales the 32-unit drawing onto the hook's grid (1 for the mark, 0.5 for the
 * small mark, whose grid is 16). Returns the two-colour hook object plus the clearances (for the guide and tests).
 */
export function road(g, k = 1) {
  const b0 = inkBox([0, 0], g);
  const c = [16 - (b0.x1 + b0.x2) / 2, 16 - (b0.y1 + b0.y2) / 2]; // ink centred on the 32 grid
  const b = inkBox(c, g), segs = lineSegs(c, g), clear = clearances(g, c);
  if (b.x2 - b.x1 > 32 || b.y2 - b.y1 > 32) throw new Error(`road: the drawing does not fit the 32 grid (${JSON.stringify(b)})`);
  if (clear.min < g.minClear) throw new Error(`road: clearance ${clear.min} < ${g.minClear} (${JSON.stringify(clear)})`);
  const lines = segs.map(([p, q]) => lineStroke(p, q, g.lw, k));
  // Probes: points well inside each speed line, for the 16 px colour test.
  const probes = segs.map(([p, q]) => [(p[0] + q[0]) / 2, p[1]].map((v) => n(v * k)));
  const circ = `M${n((c[0] - g.r) * k)} ${n(c[1] * k)}A${n(g.r * k)} ${n(g.r * k)} 0 1 1 ${n((c[0] + g.r) * k)} ${n(c[1] * k)}A${n(g.r * k)} ${n(g.r * k)} 0 1 1 ${n((c[0] - g.r) * k)} ${n(c[1] * k)}Z`;
  const axis = `M${n(b.x1 * k)} ${n(c[1] * k)}L${n(b.x2 * k)} ${n(c[1] * k)}`;
  return {
    body: [ringStroke(c, g.r, g.w, k)],
    accent: lines,
    bbox: { x: n(b.x1 * k), y: n(b.y1 * k), w: n((b.x2 - b.x1) * k), h: n((b.y2 - b.y1) * k) },
    probes,
    parts: { ring: circ, axis },
    centre: c.map((v) => n(v * k)),
    clear: Object.fromEntries(Object.entries(clear).map(([key, v]) => [key, n(v * k)])),
  };
}

/**
 * Standard drawing (32 grid): ring radius 8, stroke 3.8 (as OpenConsentry's O); three speed lines 3.8 wide, 5.7 apart,
 * each ending 1.3 units before the ring; the middle line 5.3 long, the outer two 3.4.
 */
export const ROAD = {
  r: 8, w: 3.8, lw: 3.8, gap: 1.3, minClear: 1.2,
  lines: [{ dy: -5.7, len: 3.4 }, { dy: 0, len: 5.3 }, { dy: 5.7, len: 3.4 }],
};
/**
 * Small drawing (below `markSmall.below`, 16 px grid = this 32-unit drawing at half scale): heavier strokes (4.4), the
 * lines further apart (7 units) and wider gaps (at least 1.6 units = 0.8 px at 16 px), so the three lines and the
 * ring stay apart under anti-aliasing.
 */
export const ROAD_SMALL = {
  r: 8, w: 4.4, lw: 4.4, gap: 1.7, minClear: 1.6,
  lines: [{ dy: -7, len: 3 }, { dy: 0, len: 4.4 }, { dy: 7, len: 3 }],
};
