// Prints preview.html to PDF with a locally installed Chrome/Chromium (headless).
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { execFileSync } from 'node:child_process';
import { pathToFileURL } from 'node:url';

const CANDIDATES = [
  process.env.CHROME_PATH,
  '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',
  '/Applications/Chromium.app/Contents/MacOS/Chromium',
  '/usr/bin/google-chrome',
  '/usr/bin/chromium',
  '/usr/bin/chromium-browser',
];

export function findChrome() {
  return CANDIDATES.find((p) => p && fs.existsSync(p)) ?? null;
}

export function printPdf(htmlFile, pdfFile, chrome = findChrome()) {
  if (!chrome) throw new Error('Chrome/Chromium not found; set CHROME_PATH');
  const profile = fs.mkdtempSync(path.join(os.tmpdir(), 'brand-kit-pdf-'));
  fs.rmSync(pdfFile, { force: true });
  try {
    execFileSync(chrome, [
      '--headless=new', '--disable-gpu', '--no-pdf-header-footer', '--allow-file-access-from-files',
      `--user-data-dir=${profile}`, '--virtual-time-budget=10000', `--print-to-pdf=${pdfFile}`,
      pathToFileURL(htmlFile).href,
    ], { stdio: 'ignore', timeout: 120_000 });
  } finally {
    fs.rmSync(profile, { recursive: true, force: true });
  }
  if (!fs.existsSync(pdfFile)) throw new Error('Chrome did not write the PDF');
}
