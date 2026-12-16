// Path-data helpers for the mark hooks in brand.config.mjs. All return absolute SVG path data.
// circle / ellipse / polygon / rect: simple shapes. Ellipse, minus, band, joined: arc-based booleans (below).
// `ccw: true` reverses the winding, which cuts a hole when the shape is appended to an outer shape (nonzero fill).
const n = (v) => +v.toFixed(3);

export function circle(cx, cy, r, { ccw = false } = {}) {
  const s = ccw ? 0 : 1;
  return `M${n(cx - r)} ${n(cy)}A${n(r)} ${n(r)} 0 1 ${s} ${n(cx + r)} ${n(cy)}A${n(r)} ${n(r)} 0 1 ${s} ${n(cx - r)} ${n(cy)}Z`;
}

export function ellipse(cx, cy, rx, ry, { ccw = false } = {}) {
  const s = ccw ? 0 : 1;
  return `M${n(cx - rx)} ${n(cy)}A${n(rx)} ${n(ry)} 0 1 ${s} ${n(cx + rx)} ${n(cy)}A${n(rx)} ${n(ry)} 0 1 ${s} ${n(cx - rx)} ${n(cy)}Z`;
}

export function polygon(points, { ccw = false } = {}) {
  const pts = ccw ? [...points].reverse() : points;
  return pts.map(([x, y], i) => `${i ? 'L' : 'M'}${n(x)} ${n(y)}`).join('') + 'Z';
}

/** Rectangle with optional corner radius `r` (clockwise unless `ccw`). */
export function rect(x, y, w, h, { r = 0, ccw = false } = {}) {
  if (!r) return polygon([[x, y], [x + w, y], [x + w, y + h], [x, y + h]], { ccw });
  const s = ccw ? 0 : 1, a = (ex, ey) => `A${n(r)} ${n(r)} 0 0 ${s} ${n(ex)} ${n(ey)}`;
  if (!ccw)
    return `M${n(x + r)} ${n(y)}H${n(x + w - r)}${a(x + w, y + r)}V${n(y + h - r)}${a(x + w - r, y + h)}H${n(x + r)}${a(x, y + h - r)}V${n(y + r)}${a(x + r, y)}Z`;
  return `M${n(x + r)} ${n(y)}${a(x, y + r)}V${n(y + h - r)}${a(x + r, y + h)}H${n(x + w - r)}${a(x + w, y + h - r)}V${n(y + r)}${a(x + w - r, y)}H${n(x + r)}Z`;
}

// ── Ellipse geometry and contours ─────────────────────────────────────────────────────────────────────────
// Marks drawn from ellipses often need "A minus B" (a wing tucked behind a head with a gap, a tail behind a body).
// Instead of masks or a boolean-geometry dependency, the contour is written as arcs of the original ellipses between
// their intersection points, so the output stays plain path data that cutters, engravers and every renderer accept.

const TAU = Math.PI * 2;
const wrap = (t) => ((t % TAU) + TAU) % TAU;

/** Ellipse with centre, radii and rotation (degrees). Parameter t runs clockwise on screen (y points down). */
export class Ellipse {
  constructor(cx, cy, rx, ry = rx, rot = 0) { Object.assign(this, { cx, cy, rx, ry, rot }); this.a = (rot * Math.PI) / 180; }
  point(t) {
    const x = this.rx * Math.cos(t), y = this.ry * Math.sin(t), c = Math.cos(this.a), s = Math.sin(this.a);
    return [this.cx + x * c - y * s, this.cy + x * s + y * c];
  }
  /** < 0 inside, 0 on the outline, > 0 outside. */
  f([x, y]) {
    const dx = x - this.cx, dy = y - this.cy, c = Math.cos(this.a), s = Math.sin(this.a);
    const u = dx * c + dy * s, v = -dx * s + dy * c;
    return (u / this.rx) ** 2 + (v / this.ry) ** 2 - 1;
  }
  inside(p) { return this.f(p) < 0; }
  /** Parameter of the outline point closest in angle to p. */
  param([x, y]) {
    const dx = x - this.cx, dy = y - this.cy, c = Math.cos(this.a), s = Math.sin(this.a);
    return wrap(Math.atan2((-dx * s + dy * c) / this.ry, (dx * c + dy * s) / this.rx));
  }
  /** Same centre and rotation, radii grown by d (a close stand-in for an offset outline when d is small). */
  grow(d) { return new Ellipse(this.cx, this.cy, this.rx + d, this.ry + d, this.rot); }
  /** Ink bounds of the rotated ellipse. */
  bounds() {
    const c = Math.cos(this.a), s = Math.sin(this.a);
    const hw = Math.hypot(this.rx * c, this.ry * s), hh = Math.hypot(this.rx * s, this.ry * c);
    return { x1: this.cx - hw, y1: this.cy - hh, x2: this.cx + hw, y2: this.cy + hh };
  }
  path({ ccw = false } = {}) {
    const [x0, y0] = this.point(0), [x1, y1] = this.point(Math.PI), s = ccw ? 0 : 1, r = `${n(this.rx)} ${n(this.ry)} ${n(this.rot)}`;
    return `M${n(x0)} ${n(y0)}A${r} 1 ${s} ${n(x1)} ${n(y1)}A${r} 1 ${s} ${n(x0)} ${n(y0)}Z`;
  }
}

/** Points where the outline of `a` crosses the outline of `b`, as parameters on `a` (sorted). */
export function crossings(a, b, steps = 2048) {
  const out = [];
  let t0 = 0, f0 = b.f(a.point(0));
  for (let i = 1; i <= steps; i++) {
    const t1 = (i / steps) * TAU, f1 = b.f(a.point(t1));
    if (f0 === 0) out.push(t0);
    else if (f0 * f1 < 0) {
      let lo = t0, hi = t1, flo = f0;
      for (let k = 0; k < 60; k++) {
        const mid = (lo + hi) / 2, fm = b.f(a.point(mid));
        if (flo * fm <= 0) hi = mid; else { lo = mid; flo = fm; }
      }
      out.push(wrap((lo + hi) / 2));
    }
    t0 = t1; f0 = f1;
  }
  return out.sort((x, y) => x - y);
}

// A contour is a list of arc segments { e, t0, t1 } (t1 > t0 runs clockwise, t1 < t0 counter-clockwise), joined
// end to start. contourPath() writes it as one closed sub-path, optionally reversed (to cut a hole).
export function arc(e, t0, t1) { return { e, t0, t1 }; }

export function contourPath(segs, { ccw = false } = {}) {
  const list = ccw ? [...segs].reverse().map((s) => ({ e: s.e, t0: s.t1, t1: s.t0 })) : segs;
  const [sx, sy] = list[0].e.point(list[0].t0);
  let d = `M${n(sx)} ${n(sy)}`;
  for (const { e, t0, t1 } of list) {
    const span = Math.abs(t1 - t0), sweep = t1 > t0 ? 1 : 0, r = `${n(e.rx)} ${n(e.ry)} ${n(e.rot)}`;
    if (span > Math.PI * 1.9) { // split near-full arcs so the end point never coincides with the start
      const tm = (t0 + t1) / 2, [mx, my] = e.point(tm), [ex, ey] = e.point(t1);
      d += `A${r} 0 ${sweep} ${n(mx)} ${n(my)}A${r} 0 ${sweep} ${n(ex)} ${n(ey)}`;
    } else {
      const [ex, ey] = e.point(t1);
      d += `A${r} ${span > Math.PI ? 1 : 0} ${sweep} ${n(ex)} ${n(ey)}`;
    }
  }
  return d + 'Z';
}

/** Shortest-way parameter step on `e` from t0 to t1 in the given direction (+1 clockwise, −1 counter-clockwise). */
function toward(t0, t1, dir) {
  let d = wrap(t1 - t0);
  if (dir < 0) d -= TAU;
  return t0 + d;
}

/**
 * Contour of `a` minus `b` when their outlines cross exactly twice: an arc of `a` outside `b`, closed by the arc of
 * `b` inside `a`. Clockwise. Throws when the outlines do not cross twice (the shapes must be placed so they do).
 */
export function minus(a, b, label = 'minus') {
  const ts = crossings(a, b);
  if (ts.length !== 2) throw new Error(`${label}: outlines cross ${ts.length} times, expected 2`);
  // the arc of `a` that lies outside `b`
  let [ta, tb] = ts;
  if (b.inside(a.point((ta + tb) / 2))) [ta, tb] = [tb, ta + TAU];
  const pB = a.point(tb), pA = a.point(ta);
  // back along `b` from pB to pA through the inside of `a`
  const s0 = b.param(pB), s1 = b.param(pA);
  const cw = toward(s0, s1, 1), ccwT = toward(s0, s1, -1);
  const back = a.inside(b.point((s0 + cw) / 2)) ? cw : ccwT;
  return [arc(a, ta, tb), arc(b, s0, back)];
}

/** Lens/blob outline of several circles joined at given intersection points: [{ e, from:[x,y], to:[x,y], dir }]. */
export function joined(parts) {
  return parts.map(({ e, from, to, dir = 1 }) => { const t0 = e.param(from); return arc(e, t0, toward(t0, e.param(to), dir)); });
}

/** Intersection points of two circles (Ellipse with rx = ry, no rotation). */
export function circleHits(a, b) {
  const dx = b.cx - a.cx, dy = b.cy - a.cy, d = Math.hypot(dx, dy);
  const l = (a.rx ** 2 - b.rx ** 2 + d * d) / (2 * d), h = Math.sqrt(Math.max(0, a.rx ** 2 - l * l));
  const mx = a.cx + (dx * l) / d, my = a.cy + (dy * l) / d;
  return [[mx + (h * dy) / d, my - (h * dx) / d], [mx - (h * dy) / d, my + (h * dx) / d]];
}

/**
 * A thick circular stroke drawn as a filled band: centre line = arc of radius r around (cx, cy) from angle a0 to a1
 * (degrees, clockwise on screen when a1 > a0), width w, flat ends. Round the ends by covering them with circles.
 */
export function band(cx, cy, r, a0, a1, w, { ccw = false } = {}) {
  const out = new Ellipse(cx, cy, r + w / 2), inn = new Ellipse(cx, cy, r - w / 2);
  const t0 = (a0 * Math.PI) / 180, t1 = (a1 * Math.PI) / 180;
  const segs = [arc(out, t0, t1), arc(inn, t1, t0)];
  // outer arc forward, inner arc back; the two are joined by straight lines (the flat ends)
  const list = ccw ? [...segs].reverse().map((s) => ({ e: s.e, t0: s.t1, t1: s.t0 })) : segs;
  let d = '';
  list.forEach(({ e, t0: s0, t1: s1 }, i) => {
    const [sx, sy] = e.point(s0), [ex, ey] = e.point(s1);
    d += `${i ? 'L' : 'M'}${n(sx)} ${n(sy)}A${n(e.rx)} ${n(e.ry)} 0 ${Math.abs(s1 - s0) > Math.PI ? 1 : 0} ${s1 > s0 ? 1 : 0} ${n(ex)} ${n(ey)}`;
  });
  return d + 'Z';
}
