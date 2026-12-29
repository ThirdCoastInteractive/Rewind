import esbuild from 'esbuild';
import fs from 'fs';
import path from 'path';
import { fileURLToPath } from 'url';
import https from 'https';
import { atomicReplace } from './scripts/atomic-write.js';

const __filename = fileURLToPath(import.meta.url);
const __dirname = path.dirname(__filename);

// Build each asset in memory, stage it beside the destination, then replace it.
// This keeps a Windows file-mapping lock from truncating a previously valid
// asset before the build has succeeded. Same-directory rename is atomic on the
// filesystems used by the dev and release builds.
async function buildAsset(options) {
  const result = await esbuild.build({ ...options, write: false });
  for (const output of result.outputFiles ?? []) {
    atomicReplace(output.path, output.contents);
  }
  return result;
}

// Ensure dist directory exists
const distDir = path.join(__dirname, 'static', 'dist');
if (!fs.existsSync(distDir)) {
  fs.mkdirSync(distDir, { recursive: true });
}

// Keep the HLS demuxer off the ordinary archive playback path.
await buildAsset({
  entryPoints: ['node_modules/hls.js/dist/hls.light.mjs'],
  bundle: true, minify: true, target: ['es2020'], format: 'esm',
  outfile: 'static/dist/live-hls.js'
});
fs.copyFileSync('node_modules/hls.js/LICENSE', path.join(distDir, 'live-hls.LICENSE.txt'));

// Bundle video player
await buildAsset({
  entryPoints: ['static/js/video-player.js'],
  external: ['/static/dist/live-hls.js'],
  bundle: true,
  minify: true,
  sourcemap: false,
  outfile: 'static/dist/video-player.js',
  target: ['es2020'],
  format: 'iife'
});

console.log('✓ Built video-player.js');

// Bundle main.js
await buildAsset({
  entryPoints: ['static/js/main.js'],
  bundle: true,
  minify: true,
  sourcemap: false,
  outfile: 'static/dist/main.js',
  target: ['es2020'],
  format: 'iife'
});

console.log('✓ Built main.js');

// Bundle cut-page.js
await buildAsset({
  entryPoints: ['static/js/cut-page.js'],
  external: ['/static/dist/live-hls.js'],
  bundle: true,
  minify: true,
  sourcemap: false,
  outfile: 'static/dist/cut-page.js',
  target: ['es2020'],
  format: 'iife'
});

console.log('✓ Built cut-page.js');

// Bundle the real-time Stitch workspace editor.
for (const ext of ['css', 'js']) {
  await buildAsset({
    entryPoints: [`static/${ext}/creative.${ext}`],
    bundle: true, minify: true, target: ['es2020'],
    outfile: `static/dist/creative.${ext}`
  });
}

await buildAsset({
  entryPoints: ['static/js/stitch-workspace.js'],
  bundle: true,
  minify: true,
  sourcemap: false,
  outfile: 'static/dist/stitch-workspace.js',
  target: ['es2020'],
  format: 'iife'
});

console.log('✓ Built stitch-workspace.js');

// Review queue mounts the same live preview player. It does not load the editor.
await buildAsset({
  entryPoints: ['static/js/stitch-review.js'],
  bundle: true,
  minify: true,
  sourcemap: false,
  outfile: 'static/dist/stitch-review.js',
  target: ['es2020'],
  format: 'iife'
});

console.log('✓ Built stitch-review.js');

// Thumbnail editor gestures are separate from the Stitch timeline client.
await buildAsset({
  entryPoints: ['static/js/thumb-canvas.js'],
  bundle: true,
  minify: true,
  sourcemap: false,
  outfile: 'static/dist/thumb-canvas.js',
  target: ['es2020'],
  format: 'iife'
});

await buildAsset({
  entryPoints: ['static/css/thumb-editor.css'],
  minify: true,
  outfile: 'static/dist/thumb-editor.css'
});

await buildAsset({
  entryPoints: ['static/css/stitch-workspace.css'],
  bundle: true,
  minify: true,
  sourcemap: false,
  outfile: 'static/dist/stitch-workspace.css',
  loader: { '.css': 'css' }
});

// Bundle collaborative Markdown show workspace.
await buildAsset({
  entryPoints: ['static/js/show-workspace.js'],
  bundle: true,
  minify: true,
  sourcemap: false,
  outfile: 'static/dist/show-workspace.js',
  target: ['es2020'],
  format: 'iife'
});

console.log('✓ Built show-workspace.js');

// Bundle webrtc-room.js (producer/viewer WebRTC client driving the SFU)
await buildAsset({
  entryPoints: ['static/js/webrtc-room.js'],
  bundle: true,
  minify: true,
  sourcemap: false,
  outfile: 'static/dist/webrtc-room.js',
  target: ['es2020'],
  format: 'iife'
});

console.log('✓ Built webrtc-room.js');

// Bundle three-scene.js (Three.js scene compositor — bundles three)
await buildAsset({
  entryPoints: ['static/js/three-scene.js'],
  bundle: true,
  minify: true,
  sourcemap: false,
  outfile: 'static/dist/three-scene.js',
  target: ['es2020'],
  format: 'iife'
});

console.log('✓ Built three-scene.js');

// Bundle producer-scene-editor.js (the producer's client-side scene editor)
await buildAsset({
  entryPoints: ['static/js/producer-scene-editor.js'],
  bundle: true,
  minify: true,
  sourcemap: false,
  outfile: 'static/dist/producer-scene-editor.js',
  target: ['es2020'],
  format: 'iife'
});

console.log('✓ Built producer-scene-editor.js');

// Bundle remote-player-background.js
await buildAsset({
  entryPoints: ['static/js/remote-player-background.js'],
  bundle: true,
  minify: true,
  sourcemap: false,
  outfile: 'static/dist/remote-player-background.js',
  target: ['es2020'],
  format: 'iife'
});

console.log('✓ Built remote-player-background.js');

// Bundle admin-dashboard.js (D3 charts for admin metrics)
await buildAsset({
  entryPoints: ['static/js/admin-dashboard.js'],
  bundle: true,
  minify: true,
  sourcemap: false,
  outfile: 'static/dist/admin-dashboard.js',
  target: ['es2020'],
  format: 'iife'
});

console.log('✓ Built admin-dashboard.js');

await buildAsset({
  entryPoints: ['static/js/network-page.js'],
  bundle: true,
  minify: true,
  sourcemap: false,
  outfile: 'static/dist/network-page.js',
  target: ['es2020'],
  format: 'iife'
});

console.log('✓ Built network-page.js');

await buildAsset({
  entryPoints: ['static/js/investigate-graph.js'],
  bundle: true,
  minify: true,
  sourcemap: false,
  outfile: 'static/dist/investigate-graph.js',
  target: ['es2020'],
  format: 'iife'
});

console.log('✓ Built investigate-graph.js');

// Minify video-player.css to dist
await buildAsset({
  entryPoints: ['static/css/video-player.css'],
  minify: true,
  sourcemap: false,
  outfile: 'static/dist/video-player.css',
  loader: { '.css': 'css' }
});

console.log('✓ Minified video-player.css');

function downloadToFile(url, destPath) {
  return new Promise((resolve, reject) => {
    const file = fs.createWriteStream(destPath);
    https
      .get(url, (res) => {
        // Follow redirects
        if (res.statusCode && res.statusCode >= 300 && res.statusCode < 400 && res.headers.location) {
          file.close();
          fs.unlink(destPath, () => {
            downloadToFile(res.headers.location, destPath).then(resolve).catch(reject);
          });
          return;
        }

        if (res.statusCode !== 200) {
          file.close();
          fs.unlink(destPath, () => {
            reject(new Error(`Download failed (${res.statusCode}) for ${url}`));
          });
          return;
        }

        res.pipe(file);
        file.on('finish', () => {
          file.close(resolve);
        });
      })
      .on('error', (err) => {
        file.close();
        fs.unlink(destPath, () => reject(err));
      });
  });
}

async function ensureDatastarBundle() {
  const dest = path.join(distDir, 'datastar.js');
  if (fs.existsSync(dest) && fs.statSync(dest).size > 0) {
    console.log('✓ Datastar bundle already present');
    return;
  }

  const url = 'https://cdn.jsdelivr.net/gh/starfederation/datastar@1.0.0-RC.7/bundles/datastar.js';
  await downloadToFile(url, dest);
  console.log('✓ Downloaded datastar.js');
}

function copyRecursiveSync(src, dest) {
  const stat = fs.statSync(src);
  if (stat.isDirectory()) {
    if (!fs.existsSync(dest)) {
      fs.mkdirSync(dest, { recursive: true });
    }
    for (const entry of fs.readdirSync(src)) {
      copyRecursiveSync(path.join(src, entry), path.join(dest, entry));
    }
    return;
  }
  fs.copyFileSync(src, dest);
}

function walkFilesSync(rootDir, onFile) {
  const entries = fs.readdirSync(rootDir, { withFileTypes: true });
  for (const entry of entries) {
    const fullPath = path.join(rootDir, entry.name);
    if (entry.isDirectory()) {
      walkFilesSync(fullPath, onFile);
    } else if (entry.isFile()) {
      onFile(fullPath);
    }
  }
}

async function tryResolvePackageDir(pkgName) {
  try {
    const { createRequire } = await import('module');
    const require = createRequire(import.meta.url);
    const pkgJsonPath = require.resolve(`${pkgName}/package.json`, { paths: [__dirname] });
    return path.dirname(pkgJsonPath);
  } catch {
    return null;
  }
}

function findFirstMatchingFile(packageDir, matchers) {
  let found = null;
  walkFilesSync(packageDir, (fullPath) => {
    if (found) return;
    const normalized = fullPath.replace(/\\/g, '/');
    for (const matcher of matchers) {
      if (matcher.test(normalized)) {
        found = fullPath;
        return;
      }
    }
  });
  return found;
}

async function copyFontAwesomeAssets() {
  const distWebfontsDir = path.join(distDir, 'webfonts');
  const distFaCssDir = path.join(distDir, 'fontawesome');
  fs.mkdirSync(distFaCssDir, { recursive: true });

  function resolveWebfontsDir(packageDir) {
    const direct = path.join(packageDir, 'webfonts');
    if (fs.existsSync(direct)) return direct;

    const kitLayout = path.join(packageDir, 'icons', 'webfonts');
    if (fs.existsSync(kitLayout)) return kitLayout;

    return null;
  }

  const candidates = [
    {
      name: '@fortawesome/fontawesome-free',
      cssMatchers: [/\/css\/all\.min\.css$/, /\/css\/all\.css$/]
    }
  ];

  for (const candidate of candidates) {
    const packageDir = await tryResolvePackageDir(candidate.name);
    if (!packageDir) continue;

    const cssPath = findFirstMatchingFile(packageDir, candidate.cssMatchers);
    const webfontsPath = resolveWebfontsDir(packageDir);
    const licensePath = path.join(packageDir, 'LICENSE.txt');
    if (!cssPath || !webfontsPath || !fs.existsSync(licensePath)) {
      continue;
    }

    fs.copyFileSync(cssPath, path.join(distFaCssDir, 'all.min.css'));
    copyRecursiveSync(webfontsPath, distWebfontsDir);
    fs.copyFileSync(licensePath, path.join(distFaCssDir, 'LICENSE.txt'));
    // This directory also survives package upgrades. Remove obsolete managed
    // Font Awesome fonts so a former kit cannot leak into the published assets.
    const currentFonts = new Set(fs.readdirSync(webfontsPath));
    for (const entry of fs.readdirSync(distWebfontsDir, { withFileTypes: true })) {
      if (entry.isFile() && /^fa-.+\.(woff2?|ttf|otf)$/.test(entry.name) && !currentFonts.has(entry.name)) {
        fs.unlinkSync(path.join(distWebfontsDir, entry.name));
      }
    }
    console.log(`✓ Bundled Font Awesome assets from ${candidate.name}`);
    return;
  }

  console.warn('! Font Awesome assets not bundled (install @fortawesome/fontawesome-free)');
}

await copyFontAwesomeAssets();

await ensureDatastarBundle();
