#!/usr/bin/env node
// Validate and generate the canonical Roami City 207-model catalog.

import { readFile, writeFile, mkdir } from 'node:fs/promises';
import { dirname, resolve, sep } from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

const SCRIPT_DIR = dirname(fileURLToPath(import.meta.url));
const REPO_ROOT = resolve(SCRIPT_DIR, '..', '..');

export const DEFAULT_UPSTREAM_MANIFEST = resolve(SCRIPT_DIR, 'upstream.json');
export const DEFAULT_DESIGN_CATALOG = resolve(
  REPO_ROOT,
  'docs/design/20261226-heat-town-game/catalog.json',
);

export const EXPECTED_TOTAL_MODELS = 207;
export const EXPECTED_TOTAL_CATEGORIES = 18;
export const MIN_UNLOCK_LEVEL = 1;
export const MAX_UNLOCK_LEVEL = 20;
export const MIN_FOOTPRINT = 1;
export const MAX_FOOTPRINT = 4;

const MODEL_ID_RE = /^[a-z0-9_]+\/[a-z0-9_]+$/;
const SAFE_EXT_RE = /^\.[a-z0-9]+$/;

export function assertSafeModelId(modelId) {
  if (typeof modelId !== 'string' || !MODEL_ID_RE.test(modelId)) {
    throw new Error(`Invalid or unsafe modelId: ${JSON.stringify(modelId)}`);
  }
  return modelId;
}

export function resolveSafeAssetPath(baseDir, modelId, ext = '.glb') {
  assertSafeModelId(modelId);
  if (typeof ext !== 'string' || !SAFE_EXT_RE.test(ext)) {
    throw new Error(`Invalid asset extension: ${JSON.stringify(ext)}`);
  }
  const root = resolve(baseDir);
  const target = resolve(root, `${modelId}${ext}`);
  if (!target.startsWith(root + sep)) {
    throw new Error(`Path traversal detected for modelId: ${modelId}`);
  }
  return target;
}

export function isForbiddenUpstreamPath(relPath, excludedPaths = ['Sounds/SFX/']) {
  if (typeof relPath !== 'string' || relPath.length === 0) return true;
  if (relPath.includes('\0')) return true;
  const normalized = relPath.replace(/\\/g, '/').replace(/^\/+/, '');
  const segments = normalized.split('/');
  if (segments.some((s) => s === '..' || s === '.')) return true;
  const lower = normalized.toLowerCase();
  return excludedPaths.some((prefix) => {
    const cleanPrefix = prefix.replace(/\\/g, '/').replace(/^\/+/, '').toLowerCase();
    const bare = cleanPrefix.endsWith('/') ? cleanPrefix.slice(0, -1) : cleanPrefix;
    return lower === bare || lower.startsWith(`${bare}/`);
  });
}

export function validateCatalog(designCatalog, options = {}) {
  const {
    upstreamCatalog = null,
    upstreamManifest = null,
    expectedModels = upstreamManifest?.primary?.expectedModels ?? EXPECTED_TOTAL_MODELS,
    expectedCategories = upstreamManifest?.primary?.expectedCategories ?? EXPECTED_TOTAL_CATEGORIES,
  } = options;

  const errors = [];
  const warnings = [];

  if (!designCatalog || typeof designCatalog !== 'object') {
    return { ok: false, errors: ['Design catalog must be a JSON object'], warnings, stats: null };
  }

  const items = designCatalog.items;
  if (!Array.isArray(items)) {
    return { ok: false, errors: ['Design catalog "items" must be an array'], warnings, stats: null };
  }

  if (designCatalog.totalModels !== expectedModels) {
    errors.push(`totalModels mismatch: expected ${expectedModels}, got ${designCatalog.totalModels}`);
  }
  if (designCatalog.totalCategories !== expectedCategories) {
    errors.push(
      `totalCategories mismatch: expected ${expectedCategories}, got ${designCatalog.totalCategories}`,
    );
  }
  if (items.length !== expectedModels) {
    errors.push(`items.length mismatch: expected ${expectedModels}, got ${items.length}`);
  }

  const seenIds = new Set();
  const categoryCounts = new Map();
  const levelCounts = new Map();

  for (let i = 0; i < items.length; i++) {
    const item = items[i];
    const tag = `items[${i}] (${item?.modelId ?? 'unknown'})`;

    if (!item || typeof item !== 'object') {
      errors.push(`${tag}: item must be an object`);
      continue;
    }

    try {
      assertSafeModelId(item.modelId);
    } catch (err) {
      errors.push(`${tag}: ${err.message}`);
      continue;
    }

    if (seenIds.has(item.modelId)) {
      errors.push(`${tag}: duplicate modelId "${item.modelId}"`);
    }
    seenIds.add(item.modelId);

    const [prefixCategory] = item.modelId.split('/');
    if (item.category !== prefixCategory) {
      errors.push(
        `${tag}: category "${item.category}" does not match modelId prefix "${prefixCategory}"`,
      );
    }
    if (typeof item.categoryZh !== 'string' || item.categoryZh.trim().length === 0) {
      errors.push(`${tag}: missing categoryZh`);
    }
    if (typeof item.nameZh !== 'string' || item.nameZh.trim().length === 0) {
      errors.push(`${tag}: missing nameZh`);
    }

    categoryCounts.set(item.category, (categoryCounts.get(item.category) || 0) + 1);

    // Footprint legality
    if (!Number.isInteger(item.w) || item.w < MIN_FOOTPRINT || item.w > MAX_FOOTPRINT) {
      errors.push(`${tag}: invalid footprint width w=${item.w}`);
    }
    if (!Number.isInteger(item.h) || item.h < MIN_FOOTPRINT || item.h > MAX_FOOTPRINT) {
      errors.push(`${tag}: invalid footprint height h=${item.h}`);
    }
    const expectedFootprint = `${item.w}×${item.h}`;
    if (item.footprint !== expectedFootprint) {
      errors.push(`${tag}: footprint "${item.footprint}" does not match "${expectedFootprint}"`);
    }

    // Terrain legality
    if (typeof item.terrain !== 'string' || item.terrain.trim().length === 0) {
      errors.push(`${tag}: missing terrain`);
    } else if (item.water === true && !item.terrain.includes('water')) {
      errors.push(`${tag}: water=true but terrain "${item.terrain}" does not include "water"`);
    }

    // Level legality
    if (
      !Number.isInteger(item.unlockLv) ||
      item.unlockLv < MIN_UNLOCK_LEVEL ||
      item.unlockLv > MAX_UNLOCK_LEVEL
    ) {
      errors.push(`${tag}: unlockLv must be an integer in ${MIN_UNLOCK_LEVEL}..${MAX_UNLOCK_LEVEL}`);
    } else {
      levelCounts.set(item.unlockLv, (levelCounts.get(item.unlockLv) || 0) + 1);
    }

    // Price & progression legality
    if (!Number.isInteger(item.credits) || item.credits <= 0) {
      errors.push(`${tag}: credits must be a positive integer, got ${item.credits}`);
    }
    if (!Number.isInteger(item.compute) || item.compute < 0) {
      errors.push(`${tag}: compute must be a non-negative integer, got ${item.compute}`);
    }
    if (!Number.isInteger(item.reputation) || item.reputation < 0) {
      errors.push(`${tag}: reputation must be a non-negative integer, got ${item.reputation}`);
    }
    if (!Number.isInteger(item.xp) || item.xp <= 0) {
      errors.push(`${tag}: xp must be a positive integer, got ${item.xp}`);
    }

    if (!item.tier2 || !Number.isInteger(item.tier2.credits) || item.tier2.credits <= 0) {
      errors.push(`${tag}: tier2.credits must be a positive integer`);
    } else if (Number.isInteger(item.credits) && item.tier2.credits < item.credits) {
      errors.push(`${tag}: tier2.credits (${item.tier2.credits}) < base credits (${item.credits})`);
    }
    if (!item.tier2 || !Number.isInteger(item.tier2.compute) || item.tier2.compute < 0) {
      errors.push(`${tag}: tier2.compute must be a non-negative integer`);
    }

    if (!item.tier3 || !Number.isInteger(item.tier3.credits) || item.tier3.credits <= 0) {
      errors.push(`${tag}: tier3.credits must be a positive integer`);
    } else if (item.tier2 && item.tier3.credits < item.tier2.credits) {
      errors.push(
        `${tag}: tier3.credits (${item.tier3.credits}) < tier2.credits (${item.tier2.credits})`,
      );
    }
    if (!item.tier3 || !Number.isInteger(item.tier3.compute) || item.tier3.compute < 0) {
      errors.push(`${tag}: tier3.compute must be a non-negative integer`);
    } else if (item.tier2 && item.tier3.compute < item.tier2.compute) {
      errors.push(
        `${tag}: tier3.compute (${item.tier3.compute}) < tier2.compute (${item.tier2.compute})`,
      );
    }

    if (!Number.isInteger(item.tris) || item.tris <= 0) {
      errors.push(`${tag}: tris must be a positive integer, got ${item.tris}`);
    }
    if (typeof item.kb !== 'number' || !Number.isFinite(item.kb) || item.kb <= 0) {
      errors.push(`${tag}: kb must be a positive number, got ${item.kb}`);
    }
  }

  if (categoryCounts.size !== expectedCategories) {
    errors.push(
      `Distinct category count mismatch: expected ${expectedCategories}, got ${categoryCounts.size}`,
    );
  }

  const missingLevels = [];
  for (let lv = MIN_UNLOCK_LEVEL; lv <= MAX_UNLOCK_LEVEL; lv++) {
    if (!levelCounts.has(lv)) missingLevels.push(lv);
  }
  if (missingLevels.length > 0) {
    errors.push(`Unlock level gaps detected: missing Lv.${missingLevels.join(', Lv.')}`);
  }

  // Optional upstream cross-check against kit-cidade-lowpoly models/catalogo.json
  let upstreamMatched = null;
  if (upstreamCatalog !== null) {
    if (typeof upstreamCatalog !== 'object' || Array.isArray(upstreamCatalog)) {
      errors.push('Upstream catalogo.json must be an object keyed by modelId');
    } else {
      const upstreamIds = new Set(Object.keys(upstreamCatalog));
      const missingInDesign = [...upstreamIds].filter((id) => !seenIds.has(id)).sort();
      const missingInUpstream = [...seenIds].filter((id) => !upstreamIds.has(id)).sort();

      if (missingInDesign.length > 0) {
        errors.push(
          `Missing ${missingInDesign.length} upstream modelId(s) in design catalog: ${missingInDesign.slice(0, 10).join(', ')}`,
        );
      }
      if (missingInUpstream.length > 0) {
        errors.push(
          `Unknown ${missingInUpstream.length} modelId(s) not present in upstream catalogo.json: ${missingInUpstream.slice(0, 10).join(', ')}`,
        );
      }

      let matched = 0;
      for (const item of items) {
        const up = upstreamCatalog[item.modelId];
        if (!up) continue;
        matched++;
        if (up.categoria && up.categoria !== item.category) {
          errors.push(
            `${item.modelId}: category "${item.category}" != upstream categoria "${up.categoria}"`,
          );
        }
        if (typeof up.tris === 'number' && up.tris !== item.tris) {
          warnings.push(`${item.modelId}: tris ${item.tris} differs from upstream ${up.tris}`);
        }
        if (typeof up.kb === 'number' && Math.abs(up.kb - item.kb) > 0.11) {
          warnings.push(`${item.modelId}: kb ${item.kb} differs from upstream ${up.kb}`);
        }
      }
      upstreamMatched = matched;
    }
  }

  return {
    ok: errors.length === 0,
    errors,
    warnings,
    stats: {
      totalModels: items.length,
      totalCategories: categoryCounts.size,
      categories: Object.fromEntries([...categoryCounts.entries()].sort()),
      levelsCovered: levelCounts.size,
      upstreamMatched,
    },
  };
}

export function buildTownCatalog(designCatalog, upstreamManifest, upstreamCatalog = null) {
  const categoryMeta = new Map();
  for (const item of designCatalog.items) {
    if (!categoryMeta.has(item.category)) {
      categoryMeta.set(item.category, { id: item.category, nameZh: item.categoryZh, count: 0 });
    }
    categoryMeta.get(item.category).count++;
  }

  const items = designCatalog.items.map((item) => {
    const up = upstreamCatalog?.[item.modelId];
    return {
      ...item,
      assetPath: `${item.modelId}.glb`,
      tris: up?.tris ?? item.tris,
      kb: up?.kb ?? item.kb,
    };
  });

  return {
    schemaVersion: 1,
    version: designCatalog.version ?? '2.0',
    upstream: {
      repo: upstreamManifest.primary.repo,
      url: upstreamManifest.primary.url,
      commit: upstreamManifest.primary.commit,
      license: upstreamManifest.primary.license,
    },
    totalModels: items.length,
    totalCategories: categoryMeta.size,
    categories: [...categoryMeta.values()].sort((a, b) => a.id.localeCompare(b.id)),
    items,
  };
}

async function fetchUpstreamCatalog(upstreamManifest) {
  const urls = [
    ...upstreamManifest.primary.downloadMirrors.map(
      (base) => `${base.replace(/\/+$/, '')}/${upstreamManifest.primary.catalogPath}`,
    ),
    `https://api.github.com/repos/${upstreamManifest.primary.repo}/contents/${upstreamManifest.primary.catalogPath}?ref=${upstreamManifest.primary.commit}`,
  ];

  let lastErr = null;
  for (const url of urls) {
    try {
      const headers = url.includes('api.github.com')
        ? { Accept: 'application/vnd.github.raw+json', 'User-Agent': 'roami-town-catalog' }
        : { 'User-Agent': 'roami-town-catalog' };
      const res = await fetch(url, { headers });
      if (!res.ok) throw new Error(`HTTP ${res.status} from ${url}`);
      return await res.json();
    } catch (err) {
      lastErr = err;
    }
  }
  throw new Error(`Failed to fetch upstream catalogo.json: ${lastErr?.message ?? 'unknown error'}`);
}

function parseArgs(argv) {
  const args = {
    check: false,
    json: false,
    fetchUpstream: false,
    upstreamCatalog: null,
    designCatalog: DEFAULT_DESIGN_CATALOG,
    upstreamManifest: DEFAULT_UPSTREAM_MANIFEST,
    out: null,
    help: false,
  };

  for (let i = 0; i < argv.length; i++) {
    const a = argv[i];
    if (a === '--check') args.check = true;
    else if (a === '--json') args.json = true;
    else if (a === '--fetch-upstream') args.fetchUpstream = true;
    else if (a === '--upstream-catalog') args.upstreamCatalog = argv[++i];
    else if (a === '--design-catalog') args.designCatalog = argv[++i];
    else if (a === '--upstream-manifest') args.upstreamManifest = argv[++i];
    else if (a === '--out') args.out = argv[++i];
    else if (a === '-h' || a === '--help') args.help = true;
    else throw new Error(`Unknown argument: ${a}`);
  }
  return args;
}

function printHelp() {
  console.log(`Usage: node scripts/town/gen-catalog.mjs [options]

Options:
  --check                     Offline CI validation mode (exits 0 on pass, 1 on failure)
  --out <path>                Write canonical town-catalog.json to <path>
  --upstream-catalog <path>   Cross-check against a local upstream models/catalogo.json
  --fetch-upstream            Fetch pinned upstream models/catalogo.json over network
  --design-catalog <path>     Override design catalog path
  --upstream-manifest <path>  Override upstream.json path
  --json                      Output validation report as JSON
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

  let upstreamCatalog = null;
  if (args.upstreamCatalog) {
    upstreamCatalog = JSON.parse(await readFile(args.upstreamCatalog, 'utf8'));
  } else if (args.fetchUpstream) {
    upstreamCatalog = await fetchUpstreamCatalog(upstreamManifest);
  }

  const report = validateCatalog(designCatalog, { upstreamCatalog, upstreamManifest });

  if (args.json) {
    console.log(JSON.stringify(report, null, 2));
  } else {
    const mode = upstreamCatalog ? 'design + upstream cross-check' : 'offline design check';
    console.log(`[town-catalog] mode: ${mode}`);
    console.log(
      `[town-catalog] upstream: ${upstreamManifest.primary.repo}@${upstreamManifest.primary.commit.slice(0, 12)} (${upstreamManifest.primary.license})`,
    );
    if (report.stats) {
      console.log(
        `[town-catalog] models: ${report.stats.totalModels}, categories: ${report.stats.totalCategories}, levels: ${report.stats.levelsCovered}/20` +
          (report.stats.upstreamMatched !== null
            ? `, upstreamMatched: ${report.stats.upstreamMatched}`
            : ''),
      );
    }
    if (report.warnings.length > 0) {
      console.log(`[town-catalog] warnings (${report.warnings.length}):`);
      for (const w of report.warnings) console.log(`  - ${w}`);
    }
    if (!report.ok) {
      console.error(`[town-catalog] FAILED with ${report.errors.length} error(s):`);
      for (const e of report.errors) console.error(`  - ${e}`);
    } else {
      console.log('[town-catalog] OK: 100% validation passed.');
    }
  }

  if (!report.ok) {
    process.exitCode = 1;
    return;
  }

  if (args.out && !args.check) {
    const output = buildTownCatalog(designCatalog, upstreamManifest, upstreamCatalog);
    const outPath = resolve(args.out);
    await mkdir(dirname(outPath), { recursive: true });
    await writeFile(outPath, `${JSON.stringify(output, null, 2)}\n`, 'utf8');
    if (!args.json) {
      console.log(`[town-catalog] wrote ${outPath} (${output.totalModels} models)`);
    }
  }
}

if (process.argv[1] && import.meta.url === pathToFileURL(resolve(process.argv[1])).href) {
  main().catch((err) => {
    console.error(`[town-catalog] error: ${err.message}`);
    process.exitCode = 1;
  });
}
