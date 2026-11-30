// Deterministically rasterize the canonical SVG; no image-model/API calls.
// Needs Playwright + Chromium. Set PLAYWRIGHT_MODULE / CHROME_BIN for a custom installation.
import { mkdir, readFile, writeFile } from 'node:fs/promises';
import { fileURLToPath, pathToFileURL } from 'node:url';
import path from 'node:path';

const root = fileURLToPath(new URL('../', import.meta.url));
const brand = path.join(root, 'frontend/static/brand');
const source = await readFile(path.join(brand, 'videoflow-symbol.svg'), 'utf8');
const icon = source.replace('  <title>', '  <rect width="64" height="64" rx="14" fill="#111615"/>\n  <title>');
await mkdir(brand, { recursive: true });
await writeFile(path.join(brand, 'videoflow-mark.svg'), icon);
await writeFile(path.join(brand, 'videoflow-wordmark.svg'), source);
await writeFile(path.join(brand, 'videoflow-symbol-light.svg'), source.replace('#F5EFE7', '#19201F'));

const mod = process.env.PLAYWRIGHT_MODULE || 'playwright';
const { chromium } = await import(mod.startsWith('/') ? pathToFileURL(mod).href : mod);
const browser = await chromium.launch({
  ...(process.env.CHROME_BIN ? { executablePath: process.env.CHROME_BIN } : {}),
  headless: true,
  args: ['--no-sandbox']
});
const images = new Map();
try {
  const page = await browser.newPage();
  for (const size of [16, 32, 48, 128, 180, 192, 256, 512, 1024]) {
    await page.setViewportSize({ width: size, height: size });
    await page.setContent('<style>html,body{margin:0;width:100%;height:100%;background:transparent}svg{display:block;width:100%;height:100%}</style>' + icon);
    images.set(size, await page.screenshot({ omitBackground: true }));
  }
  for (const [size, name] of [
    [16, 'favicon-16.png'],
    [32, 'favicon-32.png'],
    [180, 'apple-touch-icon.png'],
    [192, 'icon-192.png'],
    [512, 'icon-512.png']
  ]) {
    await writeFile(path.join(brand, name), images.get(size));
  }
} finally {
  await browser.close();
}
console.log('Generated web brand icons from frontend/static/brand/videoflow-symbol.svg');
