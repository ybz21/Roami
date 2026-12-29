import test from 'node:test';
import assert from 'node:assert/strict';
import { mkdtemp, mkdir, readFile, rm, writeFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import {
  DEFAULT_DESIGN_CATALOG,
  DEFAULT_UPSTREAM_MANIFEST,
  assertSafeModelId,
  buildTownCatalog,
  isForbiddenUpstreamPath,
  resolveSafeAssetPath,
  validateCatalog,
} from './gen-catalog.mjs';
import { resolveDefaultOutDir, verifySyncedAssets } from './sync-assets.mjs';

const SHA_RE = /^[0-9a-f]{40}$/;

async function loadFixtures() {
  const [upstreamRaw, designRaw] = await Promise.all([
    readFile(DEFAULT_UPSTREAM_MANIFEST, 'utf8'),
    readFile(DEFAULT_DESIGN_CATALOG, 'utf8'),
  ]);
  return {
    upstreamManifest: JSON.parse(upstreamRaw),
    designCatalog: JSON.parse(designRaw),
  };
}

test('upstream.json pins exact commit SHAs, CC0 1.0 license, and Sounds/SFX exclusion', async () => {
  const { upstreamManifest } = await loadFixtures();

  assert.equal(upstreamManifest.primary.repo, 'kayquer/kit-cidade-lowpoly');
  assert.equal(upstreamManifest.primary.license, 'CC0-1.0');
  assert.match(upstreamManifest.primary.commit, SHA_RE);
  assert.match(upstreamManifest.primary.url, /^https:\/\/github\.com\/kayquer\/kit-cidade-lowpoly$/);
  assert.equal(upstreamManifest.primary.expectedModels, 207);
  assert.equal(upstreamManifest.primary.expectedCategories, 18);

  assert.equal(upstreamManifest.icons.repo, 'kayquer/guardiao_da_agua_js');
  assert.match(upstreamManifest.icons.commit, SHA_RE);
  assert.ok(
    upstreamManifest.icons.excludedPaths.includes('Sounds/SFX/'),
    'must explicitly exclude Sounds/SFX/',
  );
  assert.ok(
    upstreamManifest.icons.allowedPaths.includes('assets/icons/svg/'),
    'must explicitly declare CC0 SVG icon source path',
  );
});

test('design catalog passes full offline validation: 18 categories, 207 models, Lv.1-Lv.20', async () => {
  const { upstreamManifest, designCatalog } = await loadFixtures();
  const report = validateCatalog(designCatalog, { upstreamManifest });

  assert.equal(report.ok, true, `unexpected errors: ${report.errors.join('; ')}`);
  assert.equal(report.errors.length, 0);
  assert.equal(report.stats.totalModels, 207);
  assert.equal(report.stats.totalCategories, 18);
  assert.equal(report.stats.levelsCovered, 20);

  // Verify Lv.1..Lv.20 every single level has at least one model
  const levels = new Set(designCatalog.items.map((it) => it.unlockLv));
  for (let lv = 1; lv <= 20; lv++) {
    assert.ok(levels.has(lv), `Lv.${lv} must have at least one unlocked model`);
  }

  // Verify prices and footprints across all 207 models
  for (const item of designCatalog.items) {
    assert.ok(item.w >= 1 && item.w <= 4, `${item.modelId} w out of range`);
    assert.ok(item.h >= 1 && item.h <= 4, `${item.modelId} h out of range`);
    assert.equal(item.footprint, `${item.w}×${item.h}`);
    assert.ok(item.credits > 0, `${item.modelId} credits must be > 0`);
    assert.ok(item.tier2.credits >= item.credits, `${item.modelId} tier2.credits < base`);
    assert.ok(item.tier3.credits >= item.tier2.credits, `${item.modelId} tier3.credits < tier2`);
  }
});

test('validateCatalog detects missing models, typos, level gaps, invalid footprints, and bad prices', async () => {
  const { upstreamManifest, designCatalog } = await loadFixtures();

  // Build synthetic upstream catalog matching design catalog 1:1
  const mockUpstream = Object.fromEntries(
    designCatalog.items.map((it) => [
      it.modelId,
      { categoria: it.category, id: it.modelId.split('/')[1], tris: it.tris, kb: it.kb },
    ]),
  );
  const okReport = validateCatalog(designCatalog, {
    upstreamManifest,
    upstreamCatalog: mockUpstream,
  });
  assert.equal(okReport.ok, true);
  assert.equal(okReport.stats.upstreamMatched, 207);

  // 1. Typo in modelId vs upstream
  const typoCatalog = structuredClone(designCatalog);
  typoCatalog.items[0].modelId = 'residencial/casa_simples_typo';
  const typoReport = validateCatalog(typoCatalog, {
    upstreamManifest,
    upstreamCatalog: mockUpstream,
  });
  assert.equal(typoReport.ok, false);
  assert.ok(typoReport.errors.some((e) => e.includes('Missing 1 upstream modelId')));
  assert.ok(typoReport.errors.some((e) => e.includes('Unknown 1 modelId')));

  // 2. Level gap (remove all Lv.19 by shifting them to Lv.18)
  const gapCatalog = structuredClone(designCatalog);
  for (const it of gapCatalog.items) {
    if (it.unlockLv === 19) it.unlockLv = 18;
  }
  const gapReport = validateCatalog(gapCatalog, { upstreamManifest });
  assert.equal(gapReport.ok, false);
  assert.ok(gapReport.errors.some((e) => e.includes('missing Lv.19')));

  // 3. Invalid footprint and negative price
  const badPriceCatalog = structuredClone(designCatalog);
  badPriceCatalog.items[0].credits = -10;
  badPriceCatalog.items[1].w = 5;
  badPriceCatalog.items[2].tier3.credits = badPriceCatalog.items[2].tier2.credits - 1;
  const badPriceReport = validateCatalog(badPriceCatalog, { upstreamManifest });
  assert.equal(badPriceReport.ok, false);
  assert.ok(badPriceReport.errors.some((e) => e.includes('credits must be a positive integer')));
  assert.ok(badPriceReport.errors.some((e) => e.includes('invalid footprint width')));
  assert.ok(badPriceReport.errors.some((e) => e.includes('tier3.credits')));
});

test('path traversal and forbidden upstream path guards reject unsafe inputs', () => {
  const baseDir = resolve('/tmp/town-assets-guard-test');

  assert.equal(assertSafeModelId('residencial/casa_simples'), 'residencial/casa_simples');
  const safePath = resolveSafeAssetPath(baseDir, 'residencial/casa_simples', '.glb');
  assert.equal(safePath, join(baseDir, 'residencial', 'casa_simples.glb'));

  const maliciousIds = [
    '../etc/passwd',
    'residencial/../../secret',
    '/etc/passwd',
    'residencial\\casa_simples',
    'residencial/casa_simples/extra',
    'residencial/casa_simples.glb',
    'residencial/..',
    'residencial/casa%2e%2e',
    'RESIDENCIAL/casa',
    '',
    'single_segment',
  ];
  for (const badId of maliciousIds) {
    assert.throws(() => assertSafeModelId(badId), `expected reject for ${JSON.stringify(badId)}`);
    assert.throws(
      () => resolveSafeAssetPath(baseDir, badId, '.glb'),
      `expected path reject for ${JSON.stringify(badId)}`,
    );
  }

  assert.throws(() => resolveSafeAssetPath(baseDir, 'residencial/casa_simples', '/../evil'));

  // Compliance guard for guardiao_da_agua_js/Sounds/SFX/
  assert.equal(isForbiddenUpstreamPath('Sounds/SFX/click.mp3'), true);
  assert.equal(isForbiddenUpstreamPath('sounds/sfx/ambient.ogg'), true);
  assert.equal(isForbiddenUpstreamPath('Sounds\\SFX\\voice.wav'), true);
  assert.equal(isForbiddenUpstreamPath('../Sounds/SFX/click.mp3'), true);
  assert.equal(isForbiddenUpstreamPath('assets/icons/svg/water.svg'), false);
});

test('buildTownCatalog emits canonical town-catalog.json structure', async () => {
  const { upstreamManifest, designCatalog } = await loadFixtures();
  const built = buildTownCatalog(designCatalog, upstreamManifest);

  assert.equal(built.schemaVersion, 1);
  assert.equal(built.totalModels, 207);
  assert.equal(built.totalCategories, 18);
  assert.equal(built.upstream.commit, upstreamManifest.primary.commit);
  assert.equal(built.upstream.license, 'CC0-1.0');
  assert.equal(built.items[0].assetPath, `${built.items[0].modelId}.glb`);
  assert.equal(
    built.categories.reduce((acc, c) => acc + c.count, 0),
    207,
  );
});

test('sync-assets verifySyncedAssets validates presence, non-empty size, and GLB magic header', async () => {
  const tmpDir = await mkdtemp(join(tmpdir(), 'town-sync-test-'));
  try {
    const validGlb = Buffer.concat([Buffer.from('glTF', 'ascii'), Buffer.alloc(16, 1)]);
    const badHeader = Buffer.from('NOT_A_GLB_FILE_1234', 'ascii');

    await mkdir(join(tmpDir, 'residencial'), { recursive: true });
    await writeFile(join(tmpDir, 'residencial', 'ok_model.glb'), validGlb);
    await writeFile(join(tmpDir, 'residencial', 'empty_model.glb'), Buffer.alloc(0));
    await writeFile(join(tmpDir, 'residencial', 'corrupt_model.glb'), badHeader);

    const res = await verifySyncedAssets(tmpDir, [
      'residencial/ok_model',
      'residencial/empty_model',
      'residencial/corrupt_model',
      'residencial/missing_model',
    ]);

    assert.equal(res.ok, false);
    assert.equal(res.total, 4);
    assert.equal(res.present, 1);
    assert.deepEqual(res.empty, ['residencial/empty_model']);
    assert.deepEqual(res.invalidHeader, ['residencial/corrupt_model']);
    assert.deepEqual(res.missing, ['residencial/missing_model']);
    assert.equal(res.totalBytes, validGlb.length);

    const okOnly = await verifySyncedAssets(tmpDir, ['residencial/ok_model']);
    assert.equal(okOnly.ok, true);
    assert.equal(okOnly.present, 1);
  } finally {
    await rm(tmpDir, { recursive: true, force: true });
  }
});

test('resolveDefaultOutDir honors ROAMI_DATA_DIR and TTMUX_DATA_DIR', () => {
  assert.equal(
    resolveDefaultOutDir({ ROAMI_DATA_DIR: '/var/lib/roami' }),
    resolve('/var/lib/roami/town/assets/models'),
  );
  assert.equal(
    resolveDefaultOutDir({ TTMUX_DATA_DIR: '/var/lib/ttmux' }),
    resolve('/var/lib/ttmux/town/assets/models'),
  );
});
