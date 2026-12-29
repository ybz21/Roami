#!/usr/bin/env node
// Sync pinned CC0 base GLB models from kayquer/kit-cidade-lowpoly to local disk.

import { mkdir, open, readFile, rename, stat, unlink, writeFile } from 'node:fs/promises';
import { homedir } from 'node:os';
import { dirname, join, resolve } from 'node:path';
import { pathToFileURL } from 'node:url';
import {
  DEFAULT_DESIGN_CATALOG,
  DEFAULT_UPSTREAM_MANIFEST,
  assertSafeModelId,
  resolveSafeAssetPath,
} from './gen-catalog.mjs';

const GLB_MAGIC = Buffer.from('glTF', 'ascii');

export function resolveDefaultOutDir(env = process.env) {
  const dataDir = env.ROAMI_DATA_DIR || env.TTMUX_DATA_DIR || join(homedir(), '.roami');
  return resolve(dataDir, 'town', 'assets', 'models');
}

export async function isValidGlbFile(filePath) {
  try {
    const info = await stat(filePath);
    if (!info.isFile() || info.size < 12) return { valid: false, size: info.size, reason: 'empty' };
    const fh = await open(filePath, 'r');
    try {
      const buf = Buffer.alloc(4);
      const { bytesRead } = await fh.read(buf, 0, 4, 0);
      if (bytesRead < 4 || !buf.equals(GLB_MAGIC)) {
        return { valid: false, size: info.size, reason: 'invalid_header' };
      }
      return { valid: true, size: info.size, reason: null };
    } finally {
      await fh.close();
    }
  } catch (err) {
    if (err.code === 'ENOENT') return { valid: false, size: 0, reason: 'missing' };
    throw err;
  }
}

export async function verifySyncedAssets(outDir, modelIds) {
  const missing = [];
  const empty = [];
  const invalidHeader = [];
  let present = 0;
  let totalBytes = 0;

  for (const modelId of modelIds) {
    const filePath = resolveSafeAssetPath(outDir, modelId, '.glb');
    const check = await isValidGlbFile(filePath);
    if (check.valid) {
      present++;
      totalBytes += check.size;
    } else if (check.reason === 'missing') {
      missing.push(modelId);
    } else if (check.reason === 'empty') {
      empty.push(modelId);
    } else {
      invalidHeader.push(modelId);
    }
  }

  return {
    ok: missing.length === 0 && empty.length === 0 && invalidHeader.length === 0,
    total: modelIds.length,
    present,
    missing,
    empty,
    invalidHeader,
    totalBytes,
  };
}

function buildModelUrls(upstreamManifest, modelId, customMirror = null) {
  assertSafeModelId(modelId);
  const relPath = `${upstreamManifest.primary.modelsPath}/${modelId}.glb`;
  const mirrors = customMirror ? [customMirror] : upstreamManifest.primary.downloadMirrors;
  return [
    ...mirrors.map((base) => `${base.replace(/\/+$/, '')}/${relPath}`),
    `https://api.github.com/repos/${upstreamManifest.primary.repo}/contents/${relPath}?ref=${upstreamManifest.primary.commit}`,
  ];
}

async function downloadWithRetry(urls, retries = 3) {
  let lastErr = null;
  for (const url of urls) {
    for (let attempt = 1; attempt <= retries; attempt++) {
      try {
        const headers = url.includes('api.github.com')
          ? { Accept: 'application/vnd.github.raw+json', 'User-Agent': 'roami-town-sync' }
          : { 'User-Agent': 'roami-town-sync' };
        const res = await fetch(url, { headers });
        if (!res.ok) throw new Error(`HTTP ${res.status}`);
        const buf = Buffer.from(await res.arrayBuffer());
        if (buf.length < 12 || !buf.subarray(0, 4).equals(GLB_MAGIC)) {
          throw new Error(`Response is not a valid GLB (${buf.length} bytes)`);
        }
        return buf;
      } catch (err) {
        lastErr = new Error(`${url} (attempt ${attempt}/${retries}): ${err.message}`);
        if (attempt < retries) {
          await new Promise((r) => setTimeout(r, 300 * attempt));
        }
      }
    }
  }
  throw lastErr ?? new Error('Download failed');
}

async function syncOneModel({ modelId, outDir, upstreamManifest, force, retries, mirror }) {
  const destPath = resolveSafeAssetPath(outDir, modelId, '.glb');
  if (!force) {
    const existing = await isValidGlbFile(destPath);
    if (existing.valid) {
      return { status: 'skipped', bytes: existing.size };
    }
  }

  const urls = buildModelUrls(upstreamManifest, modelId, mirror);
  const data = await downloadWithRetry(urls, retries);

  await mkdir(dirname(destPath), { recursive: true });
  const tmpPath = `${destPath}.tmp-${process.pid}-${Date.now()}`;
  try {
    await writeFile(tmpPath, data);
    await rename(tmpPath, destPath);
  } catch (err) {
    await unlink(tmpPath).catch(() => {});
    throw err;
  }
  return { status: 'downloaded', bytes: data.length };
}

function parseArgs(argv) {
  const args = {
    out: resolveDefaultOutDir(),
    designCatalog: DEFAULT_DESIGN_CATALOG,
    upstreamManifest: DEFAULT_UPSTREAM_MANIFEST,
    concurrency: 6,
    retries: 3,
    force: false,
    dryRun: false,
    verifyOnly: false,
    mirror: null,
    help: false,
  };

  for (let i = 0; i < argv.length; i++) {
    const a = argv[i];
    if (a === '--out') args.out = resolve(argv[++i]);
    else if (a === '--design-catalog') args.designCatalog = resolve(argv[++i]);
    else if (a === '--upstream-manifest') args.upstreamManifest = resolve(argv[++i]);
    else if (a === '--concurrency') args.concurrency = Math.max(1, Number(argv[++i]) || 1);
    else if (a === '--retries') args.retries = Math.max(1, Number(argv[++i]) || 1);
    else if (a === '--mirror') args.mirror = argv[++i];
    else if (a === '--force') args.force = true;
    else if (a === '--dry-run') args.dryRun = true;
    else if (a === '--verify-only') args.verifyOnly = true;
    else if (a === '-h' || a === '--help') args.help = true;
    else throw new Error(`Unknown argument: ${a}`);
  }
  return args;
}

function printHelp() {
  console.log(`Usage: node scripts/town/sync-assets.mjs [options]

Options:
  --out <dir>                 Target models directory (default: <dataDir>/town/assets/models/)
  --concurrency <n>           Parallel downloads (default: 6)
  --retries <n>               Retries per mirror (default: 3)
  --mirror <baseUrl>          Override mirror base URL
  --force                     Re-download even if valid .glb already exists
  --dry-run                   Show planned downloads without writing files
  --verify-only               Skip downloads and verify all 207 .glb files exist and are valid
  --design-catalog <path>     Override catalog.json path
  --upstream-manifest <path>  Override upstream.json path
  -h, --help                  Show this help message`);
}

async function main() {
  const args = parseArgs(process.argv.slice(2));
  if (args.help) {
    printHelp();
    return;
  }

  const upstreamManifest = JSON.parse(await readFile(args.upstreamManifest, 'utf8'));
  const designCatalog = JSON.parse(await readFile(args.designCatalog, 'utf8'));
  const modelIds = designCatalog.items.map((it) => assertSafeModelId(it.modelId));

  console.log(
    `[town-sync] upstream: ${upstreamManifest.primary.repo}@${upstreamManifest.primary.commit.slice(0, 12)} (${upstreamManifest.primary.license})`,
  );
  console.log(`[town-sync] target: ${args.out} (${modelIds.length} models)`);

  if (args.verifyOnly) {
    const verification = await verifySyncedAssets(args.out, modelIds);
    const mb = (verification.totalBytes / (1024 * 1024)).toFixed(2);
    console.log(
      `[town-sync] verify: ${verification.present}/${verification.total} valid (${mb} MB), missing=${verification.missing.length}, empty=${verification.empty.length}, invalidHeader=${verification.invalidHeader.length}`,
    );
    if (!verification.ok) {
      if (verification.missing.length > 0) {
        console.error(`[town-sync] missing: ${verification.missing.slice(0, 10).join(', ')}`);
      }
      if (verification.empty.length > 0) {
        console.error(`[town-sync] empty: ${verification.empty.slice(0, 10).join(', ')}`);
      }
      if (verification.invalidHeader.length > 0) {
        console.error(
          `[town-sync] invalid GLB header: ${verification.invalidHeader.slice(0, 10).join(', ')}`,
        );
      }
      process.exitCode = 1;
    }
    return;
  }

  if (args.dryRun) {
    let toDownload = 0;
    let skipped = 0;
    for (const modelId of modelIds) {
      const destPath = resolveSafeAssetPath(args.out, modelId, '.glb');
      const existing = await isValidGlbFile(destPath);
      if (!args.force && existing.valid) skipped++;
      else toDownload++;
    }
    console.log(`[town-sync] dry-run: toDownload=${toDownload}, skipped=${skipped}`);
    return;
  }

  await mkdir(args.out, { recursive: true });
  const startedAt = Date.now();
  let cursor = 0;
  let completed = 0;
  let downloaded = 0;
  let skipped = 0;
  let failed = 0;
  let bytesSynced = 0;

  async function worker() {
    while (cursor < modelIds.length) {
      const idx = cursor++;
      const modelId = modelIds[idx];
      try {
        const res = await syncOneModel({
          modelId,
          outDir: args.out,
          upstreamManifest,
          force: args.force,
          retries: args.retries,
          mirror: args.mirror,
        });
        completed++;
        bytesSynced += res.bytes;
        if (res.status === 'downloaded') downloaded++;
        else skipped++;
        const kb = (res.bytes / 1024).toFixed(1);
        console.log(
          `[town-sync] [${completed}/${modelIds.length}] ${res.status} ${modelId}.glb (${kb} KB)`,
        );
      } catch (err) {
        completed++;
        failed++;
        console.error(
          `[town-sync] [${completed}/${modelIds.length}] FAILED ${modelId}.glb: ${err.message}`,
        );
      }
    }
  }

  const workers = Array.from({ length: Math.min(args.concurrency, modelIds.length) }, () =>
    worker(),
  );
  await Promise.all(workers);

  const verification = await verifySyncedAssets(args.out, modelIds);
  const elapsedSec = ((Date.now() - startedAt) / 1000).toFixed(1);
  const mb = (verification.totalBytes / (1024 * 1024)).toFixed(2);
  console.log(
    `[town-sync] done in ${elapsedSec}s: downloaded=${downloaded}, skipped=${skipped}, failed=${failed}, verified=${verification.present}/${verification.total} (${mb} MB)`,
  );

  if (failed > 0 || !verification.ok) {
    process.exitCode = 1;
  }
}

if (process.argv[1] && import.meta.url === pathToFileURL(resolve(process.argv[1])).href) {
  main().catch((err) => {
    console.error(`[town-sync] error: ${err.message}`);
    process.exitCode = 1;
  });
}
