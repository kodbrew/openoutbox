// brand.config.mjs: EVERY brand-specific value of the OpenOutbox kit lives in this file. Everything under lib/ and
// test/ is generic (the Kodbrew brand-kit template) and reads from here.
//
// Conventions
// - Units of the mark hooks are grid units (mark: 32 × 32, small mark: its own 16-unit grid).
// - Path data is absolute SVG commands; the mark's strokes are written as filled outlines (openoutbox-mark.mjs).
// - preview.html copy is Turkish (house structure); the kit README is English because the repository is public and
//   English-first. Slogans and social images come in TR and EN.
// - OpenOutbox is a sibling of OpenConsentry: same typefaces, wordmark construction, neutrals and stroke language;
//   its own colour is a rose (Rose) instead of Seal teal, and its mark is OpenConsentry's O on the road.
import { road, ROAD, ROAD_SMALL } from './openoutbox-mark.mjs';

const tr = (v) => String(v).replace('.', ',');

export const BRAND = {
  // ── Identity ────────────────────────────────────────────────────────────────────────────────────────────
  name: 'OpenOutbox',
  slug: 'openoutbox',
  wrongSpellings: ['Open Outbox', 'Openoutbox', 'openOutbox', 'OPENOUTBOX', 'Open-Outbox', 'OpenOutBox'],
  // An open-source project published by Kodbrew. The kit lives in a public repository and must stand on its own,
  // so it names the company but links no file outside the repository (company.endorsement is left out on purpose).
  kind: 'product',
  endorsement: null,
  company: { name: 'Kodbrew' },
  site: { url: 'https://kodbrew.github.io/openoutbox/', domain: 'kodbrew.github.io/openoutbox' },

  // [lead, accent, tail] (drafts, see the README)
  slogan: {
    tr: ['Postanız ', 'güvenle', ' yolda.'],
    en: ['Your mail, ', 'safely', ' on its way.'],
  },

  // ── Palette ─────────────────────────────────────────────────────────────────────────────────────────────
  // Neutrals shared with OpenConsentry. Rose passes 4.5:1 on Paper as text, so the accent-ink role is Rose itself.
  palette: {
    ink: { name: 'Ink', hex: '#18203A', token: '--ink', use: 'ana renk, metin, koyu zemin', role: 'Metin, simgedeki halka ve logo yazısı; ikonların ve sosyal görsellerin koyu zemini.' },
    paper: { name: 'Paper', hex: '#F5F6F8', token: '--paper', use: 'açık zemin', role: 'Belgelerin ve panelin açık sayfa zemini.' },
    accent: { name: 'Rose', hex: '#BE185D', token: '--rose', use: 'hız çizgileri, “gönderildi” durumu', role: 'Simgede halkanın arkasındaki hız çizgileri; arayüzde “gönderildi” ve yoldaki iş. Açık zeminde metin olarak da geçer (5,58:1).' },
    muted: { name: 'Slate', hex: '#6B7389', token: '--muted', use: 'ikincil metin, çizgi', role: 'İkincil metin, açıklama, pasif durum. Küçük metinde Paper üzerinde sınırda (4,38:1): beyaz zeminde kullanın.' },
    accentInk: { name: 'Rose (metin)', hex: '#BE185D', token: '--rose', use: 'açık zeminde vurgu tonlu metin', role: 'Rose’un kendisi: Paper üzerinde 5,58:1, beyazda 6,04:1. Ayrı bir koyu ton gerekmez.' },
    white: { name: 'White', hex: '#FFFFFF', token: '--sheet', use: 'belge yüzeyi, tek renk beyaz', role: 'Belgelerin ve e-postaların yüzeyi; tek renk beyaz sürüm.' },
    mist: { name: 'Mist', hex: '#E8EBF3', token: '--ink (koyu tema)', use: 'koyu zeminde halka ve yazı', role: 'Koyu zeminde Ink’in yerini alır: halka, logo yazısı, metin.' },
    roseLight: { name: 'Rose Light', hex: '#F472B6', token: '--rose (koyu tema)', use: 'koyu zeminde hız çizgileri', role: 'Koyu zeminde Rose’un yerini alır: simgedeki hız çizgileri, vurgulanan kelime.' },
    night: { name: 'Night', hex: '#0E1222', token: '--paper (koyu tema)', use: 'koyu tema zemini', role: 'Belgelerin ve panelin koyu tema sayfa zemini.' },
  },
  // Dark grounds (color-on-dark, color-on-ink, icons, social images) use these tones instead of paper / accent.
  onDark: { body: 'mist', accent: 'roseLight' },
  usage: [['paper', 45], ['ink', 35], ['muted', 10], ['white', 5], ['accent', 5]],
  contrastPairs: [['ink', 'paper'], ['accentInk', 'paper'], ['muted', 'paper'], ['muted', 'white'], ['mist', 'ink'], ['roseLight', 'ink'], ['mist', 'night'], ['accent', 'ink']],

  // ── Typefaces (Google Fonts, SIL OFL) ───────────────────────────────────────────────────────────────────
  fonts: {
    families: {
      sans: { name: 'IBM Plex Sans', use: 'Birincil · logo, başlık, metin', license: { file: 'OFL-IBMPlexSans.txt', url: 'https://raw.githubusercontent.com/google/fonts/main/ofl/ibmplexsans/OFL.txt', copyright: 'Copyright © 2017 IBM Corp. with Reserved Font Name "Plex"' } },
      mono: { name: 'IBM Plex Mono', use: 'İkincil · kod, etiket, teknik bilgi', license: { file: 'OFL-IBMPlexMono.txt', url: 'https://raw.githubusercontent.com/google/fonts/main/ofl/ibmplexmono/OFL.txt', copyright: 'Copyright © 2017 IBM Corp. with Reserved Font Name "Plex"' } },
    },
    roles: {
      regular: ['sans', 400, 'IBMPlexSans-Regular.ttf'],
      medium: ['sans', 500, 'IBMPlexSans-Medium.ttf'],
      semibold: ['sans', 600, 'IBMPlexSans-SemiBold.ttf'],
      monoMedium: ['mono', 500, 'IBMPlexMono-Medium.ttf'],
    },
    use: { wordmark: 'semibold', slogan: 'semibold', tagline: 'regular', domain: 'monoMedium', heading: 'semibold', text: 'regular', mono: 'monoMedium' },
    turkish: ['sans', 'mono'],
  },
  typeScale: [
    { name: 'Display', role: 'semibold', size: 64, line: 68, tracking: -0.03, sample: 'slogan' },
    { name: 'H1', role: 'semibold', size: 44, line: 50, tracking: -0.025, sample: 'Her ileti, izini bırakarak' },
    { name: 'H2', role: 'semibold', size: 32, line: 38, tracking: -0.02, sample: 'Kuyruk, öncelik ve SES sınırları' },
    { name: 'H3', role: 'medium', size: 22, line: 28, tracking: -0.01, sample: 'Gönderen alan adı · DKIM' },
    { key: 'body', name: 'Gövde', role: 'regular', size: 16, line: 24, tracking: 0, sample: 'OpenOutbox, Amazon SES üzerinde kendi sunucunuzda çalışan açık kaynaklı bir gönderim servisi. Uygulamalarınızın postasını sıraya alır, SES sınırlarını gözetir, geri dönen postayı işler.' },
    { name: 'Küçük', role: 'regular', size: 14, line: 20, tracking: 0, sample: 'Kuyrukta 18 ileti · Günlük kota %42 · Şikâyet oranı %0,01' },
    { name: 'Etiket', role: 'monoMedium', size: 12, line: 16, tracking: 0.06, upper: true, sample: 'Gönderildi · kritik · ğüşiöç' },
    { name: 'Kod', role: 'monoMedium', size: 14, line: 20, tracking: 0, sample: 'npm run build   # kiti yeniden üretir' },
  ],

  // ── Logo construction ───────────────────────────────────────────────────────────────────────────────────
  // "Open" in Regular, "Outbox" in SemiBold, as OpenConsentry. runs: [text, font role]; joined = name.
  wordmark: { tracking: -0.015, runs: [['Open', 'regular'], ['Outbox', 'semibold']] },
  // Same ratios as OpenConsentry: the capitals' ink is 0.68 × the mark height; the gap is 0.32 × the mark width.
  logo: { capRatio: 0.68, gapRatio: 0.32 },

  // ── The mark (hooks) ────────────────────────────────────────────────────────────────────────────────────
  mark: {
    grid: 32,
    clear: ROAD.r, //                     X = the ring's radius
    clearNote: 'halkanın yarıçapı',
    mono: 'body', //                      the lines are shapes of their own: one-colour variants paint them in the body colour
    draw: () => road(ROAD, 1),
    legend: [
      `Halka · yarıçap ${ROAD.r}, çizgi ${tr(ROAD.w)} (OpenConsentry’nin O’su)`,
      `Hız çizgileri · üç tane, çizgi ${tr(ROAD.lw)}, ${tr(ROAD.lines[2].dy)} birim arayla; ortadaki ${tr(ROAD.lines[1].len)}, dıştakiler ${tr(ROAD.lines[0].len)} birim, uçları yuvarlak`,
      `Çizgi ile halka arası · ${tr(road(ROAD, 1).clear.ring.toFixed(2))} birim boşluk`,
    ],
  },
  // The small drawing (heavier strokes, lines further apart, wider gaps) at half scale on the 16 grid.
  markSmall: {
    grid: 16,
    below: 32,
    mono: 'body',
    draw: () => road(ROAD_SMALL, 0.5),
    legend: `çizgi ${tr(ROAD_SMALL.w / 2)} px, çizgiler arası ${tr(road(ROAD_SMALL, 0.5).clear.lines.toFixed(2))} px, halkaya en az ${tr(road(ROAD_SMALL, 0.5).clear.ring.toFixed(2))} px`,
  },

  minSizes: { markPx: 16, markMm: 6, logoPx: 96, logoMm: 28, wordmarkPx: 72, wordmarkMm: 22 },

  // ── Surfaces ────────────────────────────────────────────────────────────────────────────────────────────
  surfaces: { mobile: false },
  manifest: { name: 'OpenOutbox', short_name: 'OpenOutbox', display: 'standalone' },
  // Served straight from the repository's default branch (email clients need absolute https URLs, no SVG).
  email: { base: 'https://raw.githubusercontent.com/kodbrew/openoutbox/master/brand/email/' },
  // No social handle yet: the profile mock-up shows the domain instead.
  social: {},

  // The kit README is written in English (public, English-first repository); tests check its numbers in that format.
  readme: { lang: 'en' },

  // ── Build output ────────────────────────────────────────────────────────────────────────────────────────
  optimizePng: true,
  zip: { includePdf: true },
  budget: { pdfMB: 8, zipMB: 25 },

  // ── Guide copy (preview.html sections; Turkish, as in every house kit) ─────────────────────────────────────
  guide: {
    title: 'OpenOutbox marka kiti',
    lead: 'OpenOutbox marka kılavuzu: marka özü, renk, tipografi, logo ve kullanım kuralları, uygulama örnekleri ve tüm dosyalar.',
    elementNote: { mark: 'renkli sürümde hız çizgileri Rose, tek renkte halka ve çizgiler aynı renk' },
    // Neutral tones of the guide page itself (shared with OpenConsentry).
    tones: { line: '#E2E5EC', caption: '#565E75', checker: ['#CFD4DE', '#EEF0F4'], text: '#3C4560', wash: '#E2E5EC', wash2: '#F8F9FB' },
    essence: {
      draft: true,
      who: 'OpenOutbox, Amazon SES üzerinde kendi sunucunuzda çalışan açık kaynaklı bir gönderim servisi. Kodbrew tarafından yayımlanır. Uygulamaların postasını tek bir kuyrukta toplar, SES hız ve kota sınırlarını gözetir, geri dönen ve şikâyet edilen postayı işler, her uygulamanın itibarını ayrı izler.',
      promiseNote: 'Her ileti yola çıkar ve izini bırakır: ne zaman sıraya girdi, ne zaman gönderildi, SES ne dedi. Bir ileti asla iki kez gitmez.',
      values: [
        ['Güvenilirlik', 'Postayı kaybetmeyiz, iki kez göndermeyiz; sınırı aşmadan bekleriz.'],
        ['Açıklık', 'Kod açık, veri sizde, her iletinin durumu görünür.'],
        ['Sadelik', 'Tek ikili dosya, tek veritabanı; gereksiz parça eklemeyiz.'],
      ],
      traits: [
        ['Sade', 'Kısa cümleler, tek fikir. Önce durumu söyleriz.'],
        ['Sakin', 'Telaş yaratmayız, abartmayız; ünlem kullanmayız.'],
        ['Güvenilir', 'Kesin olmayanı kesinmiş gibi söylemeyiz; SES’in cevabını olduğu gibi aktarırız.'],
        ['Teknik, ama anlaşılır', 'Terimi doğru kullanır (kota, geri dönme, itibar), gerekince kısaca açıklarız.'],
      ],
      say: [
        'Kuyrukta 18 ileti var. Günlük SES kotasının %42’si kullanıldı.',
        'Bu adrese giden posta kalıcı olarak geri döndü. Adres, bu gönderen alan adı için engellendi.',
      ],
      dont: [
        'Postalarınız ASLA spama düşmez!!!',
        'Hata: ses SendEmail failed (Throttling: Maximum sending rate exceeded).',
      ],
    },
    apps: {
      role: 'Geliştirici',
      email: null, //                    no public e-mail address: the business card mock-up shows phone and site only
      eyebrow: 'Açık kaynak e-posta gönderim servisi',
      hero: 'Uygulamalarınızın postasını tek kuyruktan, SES sınırları içinde gönderin. Kendi sunucunuzda.',
      menu: ['Belgeler', 'Kurulum', 'GitHub'],
      cta: ['Kuruluma başla', 'GitHub’da gör'],
      contact: 'Belgeler',
      product: 'OpenOutbox',
      bio: 'Amazon SES üzerinde kendi sunucunuzda açık kaynak gönderim servisi.',
      mailBody: 'Hesap doğrulama postanız sıraya alındı ve birkaç saniye içinde gönderilecek.',
    },
  },
};
