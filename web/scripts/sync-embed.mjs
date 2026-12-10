import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const webRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const distDir = path.join(webRoot, 'dist');
const targetDir = path.resolve(webRoot, '..', 'cmd', 'lazyfin', 'webdist');

if (!fs.existsSync(distDir)) {
  console.error(`dist directory not found: ${distDir}`);
  process.exit(1);
}

fs.mkdirSync(targetDir, { recursive: true });
for (const entry of fs.readdirSync(targetDir)) {
  if (entry === '.gitkeep') continue;
  fs.rmSync(path.join(targetDir, entry), { recursive: true, force: true });
}
fs.cpSync(distDir, targetDir, { recursive: true });
console.log(`Synced ${distDir} -> ${targetDir}`);
