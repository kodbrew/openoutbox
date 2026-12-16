// Styles for the guide sections (screen + print). Injected into preview.html.
export const GUIDE_CSS = `
.lbl { font: 500 11px var(--font-mono); letter-spacing: .06em; text-transform: uppercase; color: var(--muted); margin: 0 0 8px; }
.lbl span { text-transform: none; letter-spacing: 0; }
.sp { margin-top: 18px; }
.hint { color: var(--caption); font-size: 13px; margin: 10px 0 0; }
.draft { display: inline-block; font: 500 11px var(--font-mono); background: var(--accent); color: var(--on-accent); border-radius: 6px; padding: 2px 8px; }
.toc { margin: 40px 0 0; max-width: 680px; }
.toc ol { list-style: none; margin: 0; padding: 0; columns: 2; column-gap: 32px; }
.toc li { break-inside: avoid; }
.toc a { display: flex; gap: 12px; padding: 7px 0; border-bottom: 1px solid var(--line); color: var(--ink); text-decoration: none; font-weight: 500; }
.toc a span { font: 500 12px var(--font-mono); color: var(--muted); width: 22px; }
.g2, .g3, .g4 { display: grid; gap: 14px; }
.g2 { grid-template-columns: repeat(auto-fit, minmax(min(100%, 340px), 1fr)); }
.g3 { grid-template-columns: repeat(auto-fit, minmax(min(100%, 240px), 1fr)); }
.g4 { grid-template-columns: repeat(auto-fit, minmax(min(100%, 180px), 1fr)); }
.box { background: #fff; border: 1px solid var(--line); border-radius: 16px; padding: 18px 20px; }
.box p { margin: 0; color: var(--text-2); }
.box ul { margin: 0; padding-left: 18px; color: var(--text-2); } .box li + li { margin-top: 6px; }
.promise { font-weight: 700; font-size: 22px; letter-spacing: -.02em; color: var(--ink) !important; margin-bottom: 8px !important; }
.promise em, .promise-en em { font-style: normal; color: var(--accent-ink); }
.promise { font-family: var(--font-head); }
.promise-en { font-family: var(--font-head); font-weight: 500; font-size: 15px; color: var(--muted) !important; margin-bottom: 10px !important; }
.vals { list-style: none; padding: 0 !important; } .vals b { display: block; color: var(--ink); }
.trait b { display: block; font-size: 17px; margin-bottom: 4px; }
.say { border-top: 4px solid #1E8E3E; } .dont { border-top: 4px solid #D93025; }
.name-rule s { color: #D93025; }
.swatch-grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 190px), 1fr)); gap: 12px; }
.swatch { border: 1px solid var(--line); border-radius: 16px; overflow: hidden; background: #fff; }
.swatch .chipbig { height: 104px; display: flex; flex-direction: column; justify-content: flex-end; padding: 12px 14px; font-weight: 700; font-size: 18px; border-bottom: 1px solid var(--line); }
.swatch .chipbig small { font: 500 11px var(--font-mono); opacity: .75; margin-top: 4px; }
.swatch dl { margin: 0; padding: 12px 14px 6px; display: grid; grid-template-columns: auto 1fr; gap: 2px 10px; font: 500 12px var(--font-mono); }
.swatch dt { color: var(--muted); } .swatch dd { margin: 0; }
.swatch p { margin: 0; padding: 0 14px 14px; font-size: 13px; color: var(--text-2); }
.usage { display: flex; height: 64px; border-radius: 14px; overflow: hidden; border: 1px solid var(--line); }
.usage div { display: flex; align-items: flex-end; padding: 8px 10px; font: 500 12px var(--font-mono); white-space: nowrap; overflow: hidden; }
.pairs { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 200px), 1fr)); gap: 10px; }
.pair { border-radius: 14px; padding: 14px 16px; border: 1px solid var(--line); }
.pair .aa { font-size: 30px; font-weight: 700; line-height: 1; }
.pair .pl { font-size: 13px; margin: 6px 0 8px; }
.pair .r { font: 500 11px var(--font-mono); display: inline-block; padding: 3px 7px; border-radius: 6px; background: #fff; color: var(--ink); }
.pair .r.bad { background: #D93025; color: #fff; } .pair .r.mid { background: #F4D58A; }
.spec-head { display: flex; justify-content: space-between; align-items: flex-start; gap: 12px; }
.spec h3 { margin: 0; font-size: 22px; }
.spec .aa { font-size: 96px; line-height: .9; letter-spacing: -.04em; }
.weights div { display: flex; justify-content: space-between; align-items: baseline; gap: 12px; padding: 8px 0; border-top: 1px solid var(--line); }
.weights .wt { font: 500 11px var(--font-mono); color: var(--muted); white-space: nowrap; }
.charset { font-size: 15px; line-height: 1.55; margin-top: 12px !important; word-break: break-all; }
.tr-chars { margin-top: 6px !important; font-weight: 700; }
.scale { border: 1px solid var(--line); border-radius: 16px; background: #fff; overflow: hidden; }
.scale .row { display: grid; grid-template-columns: 170px 1fr; gap: 16px; padding: 14px 18px; border-top: 1px solid var(--line); align-items: baseline; }
.scale .row:first-child { border-top: 0; }
.scale .spec-t { font: 500 11px/1.5 var(--font-mono); color: var(--muted); }
.scale .spec-t b { display: block; color: var(--ink); font-size: 12px; }
/* type samples set their size as --fs; print scales every sample by --type-scale (a CSS variable, not zoom) */
.scale .sample { overflow-wrap: anywhere; font-size: calc(var(--fs) * var(--type-scale, 1)); }
pre.code { background: var(--ink); color: var(--paper); border-radius: 12px; padding: 14px 16px; font: 500 11px/1.6 var(--font-mono); overflow: auto; white-space: pre-wrap; overflow-wrap: anywhere; word-break: break-all; margin: 0; }
.rules li { line-height: 1.45; }
.construct svg, .clear svg { width: 100%; max-width: 300px; display: block; margin: 0 auto 12px; border-radius: 10px; }
.legend { list-style: none; padding: 0 !important; margin: 0; font: 500 12px var(--font-mono); }
.legend li { padding: 6px 0; border-top: 1px solid var(--line); margin: 0 !important; }
.minsize { align-items: end; } .minsize figcaption { max-width: 150px; }
.misuse { display: grid; grid-template-columns: repeat(auto-fill, minmax(min(100%, 210px), 1fr)); gap: 12px; }
.misuse figure { background: #fff; border: 1px solid var(--line); border-radius: 14px; overflow: hidden; text-align: left; }
.mz { height: 112px; display: flex; align-items: center; justify-content: center; background: var(--paper); overflow: hidden; }
.mz .swap { display: flex; align-items: center; gap: 8px; }
.misuse figcaption { padding: 10px 12px; font: 500 13px var(--font-sans); color: var(--ink); margin: 0; display: flex; gap: 8px; align-items: flex-start; }
.misuse figcaption b { flex: none; display: inline-flex; width: 18px; height: 18px; border-radius: 50%; background: #D93025; color: #fff; align-items: center; justify-content: center; font-size: 11px; }
.misuse .misuse-ok figcaption b { background: #1E8E3E; }
.apps { display: grid; gap: 16px; }
.app { background: #fff; border: 1px solid var(--line); border-radius: 16px; overflow: hidden; }
.app .cap { font: 500 11px var(--font-mono); letter-spacing: .05em; text-transform: uppercase; color: var(--muted); padding: 10px 16px; border-bottom: 1px solid var(--line); }
.bc-row { display: flex; gap: 18px; flex-wrap: wrap; justify-content: center; padding: 26px 20px; background: var(--wash); }
.bc { width: 300px; aspect-ratio: 85 / 55; border-radius: 10px; box-shadow: 0 10px 24px rgba(14,14,12,.18); position: relative; overflow: hidden; }
.bc.front { background: var(--ink); display: flex; align-items: center; justify-content: center; }
.bc.front img { height: 34px; }
.bc.front .tag { position: absolute; left: 18px; bottom: 14px; font: 500 9px var(--font-mono); color: var(--muted); }
.bc.back { background: var(--paper); padding: 20px 22px; display: flex; flex-direction: column; justify-content: space-between; }
.bc.back img { position: absolute; right: 18px; top: 18px; height: 26px; }
.bc.back .name { font-weight: 700; font-size: 17px; letter-spacing: -.01em; }
.bc.back .role { font-size: 11px; color: var(--muted); }
.bc.back .contact { font: 500 10px/1.6 var(--font-mono); }
.browser .bar { display: flex; align-items: center; gap: 6px; padding: 9px 12px; background: var(--check-b); }
.browser .bar i { width: 10px; height: 10px; border-radius: 50%; background: var(--check-a); }
.browser .url { margin-left: 10px; font: 500 11px var(--font-mono); background: #fff; border-radius: 6px; padding: 3px 10px; color: var(--caption); }
.site { background: var(--paper); padding: 18px 26px 30px; }
.site nav { display: flex; align-items: center; gap: 22px; } .site nav img { height: 24px; }
.site .menu { display: flex; gap: 18px; font-size: 13px; margin-left: auto; }
.btn { display: inline-block; background: var(--ink); color: var(--paper); border-radius: 9px; padding: 8px 14px; font-size: 13px; font-weight: 500; }
.btn.ghost { background: transparent; color: var(--ink); border: 1px solid var(--ink); }
.hero { padding: 34px 0 4px; max-width: 560px; }
.hero .eyebrow { font: 500 11px var(--font-mono); letter-spacing: .06em; text-transform: uppercase; color: var(--muted); }
.hero h3 { font-size: 40px; line-height: 1.05; letter-spacing: -.03em; margin: 10px 0 12px; }
.hero h3 em { font-style: normal; color: var(--accent-ink); }
.hero p { color: var(--text-2); font-size: 15px; margin: 0 0 18px; }
.hero .ctas { display: flex; gap: 10px; }
.hero-row { display: flex; align-items: center; gap: 12px; } .hero-row .hero { flex: 1; } .hero-art { width: 200px; flex: none; }
.fstrip { display: flex; justify-content: space-between; align-items: center; gap: 12px; padding: 14px 20px; font-size: 12px; }
.fstrip.l { background: #fff; color: var(--caption); } .fstrip.d { background: var(--ink); color: var(--muted); }
.fstrip img { height: 18px; }
.profile .cover { width: 100%; display: block; }
.profile .who { padding: 0 20px 18px; }
.profile .avatar { width: 84px; height: 84px; border-radius: 50%; border: 4px solid #fff; margin-top: -42px; overflow: hidden; position: relative; }
.profile .avatar img { width: 100%; height: 100%; display: block; }
.profile .nm { font-weight: 700; font-size: 18px; margin-top: 6px; }
.profile .handle { font: 500 12px var(--font-mono); color: var(--muted); }
.profile .bio { font-size: 13px; margin: 8px 0 0; }
.mail { padding: 18px 22px; font: 14px/1.5 Arial, Helvetica, sans-serif; color: var(--ink); }
.mail p { margin: 0 0 8px; }
.mail .meta2 { font: 500 11px var(--font-mono); color: var(--muted); border-bottom: 1px solid var(--line); padding-bottom: 10px; margin-bottom: 12px; }
.mail .sig { margin-top: 16px; padding-top: 14px; border-top: 1px solid var(--line); font-size: 13px; }
.mail .sig img { height: 40px; display: block; margin-bottom: 10px; }
.mail .sig .n { font-weight: bold; font-size: 14px; } .mail .sig .r, .mail .sig .s { color: var(--muted); } .mail .sig .c { margin-top: 6px; }
.files table { width: 100%; border-collapse: separate; border-spacing: 0; background: #fff; border: 1px solid var(--line); border-radius: 14px; overflow: hidden; font-size: 13px; }
.files th, .files td { text-align: left; padding: 9px 12px; border-top: 1px solid var(--line); vertical-align: top; }
.files th { font: 500 11px var(--font-mono); letter-spacing: .05em; text-transform: uppercase; color: var(--muted); background: var(--wash-2); border-top: 0; }
.files td code { font-size: 11.5px; overflow-wrap: anywhere; }
.intro { max-width: 80ch; margin: 0 0 16px; }
.grid.mascot .card .use { margin: 0; padding: 0 14px 12px; font-size: 13px; color: var(--muted); }
table.mini { width: 100%; border-collapse: collapse; font-size: 13px; } table.mini td { padding: 7px 0; border-top: 1px solid var(--line); vertical-align: top; } table.mini td + td { padding-left: 12px; font-weight: 700; }
.pairup { display: flex; gap: 10px; align-items: center; justify-content: center; margin-top: 14px; background: var(--ink); border-radius: 14px; padding: 14px; }
.pairup img { height: 110px; }
.styles { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 300px), 1fr)); gap: 14px; }
.style { background: #fff; border: 1px solid var(--line); border-radius: 16px; overflow: hidden; text-align: left; }
.style img { width: 100%; display: block; aspect-ratio: 3 / 2; object-fit: cover; }
.style figcaption { padding: 12px 14px; font: 13px var(--font-sans); color: var(--ink); display: flex; flex-wrap: wrap; gap: 4px 8px; align-items: baseline; margin: 0; }
.style figcaption b { font-size: 17px; } .style figcaption code { font-size: 11px; color: var(--muted); } .style figcaption span { flex-basis: 100%; color: var(--muted); }
.badge { display: inline-block; font: 500 10px/1.6 var(--font-mono); font-style: normal; letter-spacing: .06em; text-transform: uppercase; background: var(--accent); color: var(--on-accent); border-radius: 999px; padding: 2px 8px; }
@media print {
  .toc { max-width: 54%; margin-top: 44px; } .toc ol { columns: 1; }
  .g2 { grid-template-columns: minmax(0, 1fr) minmax(0, 1fr); } .g3 { grid-template-columns: repeat(3, minmax(0, 1fr)); } .g4 { grid-template-columns: repeat(4, minmax(0, 1fr)); }
  pre.code { font-size: 9.5px; }
  .swatch-grid { grid-template-columns: repeat(3, 1fr); } .pairs { grid-template-columns: repeat(4, 1fr); }
  .misuse { grid-template-columns: repeat(3, 1fr); }
  .box { padding: 14px 16px; } .box, .swatch, .pair, .misuse figure, .app, .scale .row, .files table, .trait { break-inside: avoid; }
  .spec .aa { font-size: 76px; }
  .scale .row { grid-template-columns: 140px 1fr; padding: 10px 14px; }
  .construct svg, .clear svg { max-width: 230px; }
  .apps { gap: 12px; } .bc { width: 250px; box-shadow: none; border: 1px solid rgba(14,14,12,.14); } .bc-row { padding: 16px; gap: 14px; } .bc.front img { height: 28px; }
  .site { padding: 12px 20px 18px; } .hero { padding: 16px 0 0; } .hero h3 { font-size: 30px; margin: 6px 0 8px; } .hero p { font-size: 13px; margin-bottom: 12px; }
  .profile .avatar { width: 64px; height: 64px; margin-top: -32px; } .profile .who { padding: 0 16px 12px; }
  .mail { padding: 12px 16px; font-size: 12.5px; } .mail .sig img { height: 32px; } .fstrip { padding: 10px 16px; }
  .files.g2 { grid-template-columns: 1fr; }
  .kind.apps-page .g2 { grid-template-columns: 1fr 1fr; }
  #tipografi { --type-scale: .62; } #tipografi .scale .row { padding: 7px 12px; }
  .styles { grid-template-columns: repeat(3, 1fr); } .grid.mascot { grid-template-columns: repeat(2, 1fr); }
  .hero-art { width: 140px; } .pairup img { height: 80px; }
}
`;
