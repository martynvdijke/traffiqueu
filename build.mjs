import * as esbuild from 'esbuild';
import fs from 'fs';
import path from 'path';
import crypto from 'crypto';

const isDev = process.argv.includes('--dev');

function hashContent(buf) {
  return crypto.createHash('sha256').update(buf).digest('hex').slice(0, 12);
}

// --- Vendor assets: self-host Bootstrap + FontAwesome with content-hashed filenames ---
function buildVendor() {
  const outDir = 'static/vendor';
  fs.rmSync(outDir, { recursive: true, force: true });
  fs.mkdirSync(path.join(outDir, 'webfonts'), { recursive: true });

  const manifest = {};

  // Bootstrap CSS (only inline data: URIs — safe to copy verbatim)
  const bsCssSrc = fs.readFileSync('node_modules/bootstrap/dist/css/bootstrap.min.css');
  const bsCssName = `bootstrap.${hashContent(bsCssSrc)}.min.css`;
  fs.writeFileSync(path.join(outDir, bsCssName), bsCssSrc);
  manifest.bootstrapCss = `/static/vendor/${bsCssName}`;

  // Bootstrap JS bundle (includes Popper)
  const bsJsSrc = fs.readFileSync('node_modules/bootstrap/dist/js/bootstrap.bundle.min.js');
  const bsJsName = `bootstrap.${hashContent(bsJsSrc)}.bundle.min.js`;
  fs.writeFileSync(path.join(outDir, bsJsName), bsJsSrc);
  manifest.bootstrapJs = `/static/vendor/${bsJsName}`;

  // FontAwesome CSS — rewrite ../webfonts/ -> ./webfonts/ so it resolves next to the hashed file
  const faCssRaw = fs.readFileSync('node_modules/@fortawesome/fontawesome-free/css/all.min.css', 'utf8');
  const faCssSrc = faCssRaw.replace(/\.\.\/webfonts\//g, './webfonts/');
  const faCssName = `fontawesome.${hashContent(Buffer.from(faCssSrc, 'utf8'))}.min.css`;
  fs.writeFileSync(path.join(outDir, faCssName), faCssSrc);
  manifest.fontawesomeCss = `/static/vendor/${faCssName}`;

  // FontAwesome webfonts — copied verbatim
  const webfontsDir = 'node_modules/@fortawesome/fontawesome-free/webfonts';
  const webfontFiles = fs.readdirSync(webfontsDir);
  for (const f of webfontFiles) {
    fs.copyFileSync(path.join(webfontsDir, f), path.join(outDir, 'webfonts', f));
  }
  manifest.fontawesomeWebfonts = webfontFiles.map((f) => `/static/vendor/webfonts/${f}`);

  fs.writeFileSync(path.join(outDir, 'manifest.json'), JSON.stringify(manifest, null, 2));
  console.log('Vendor manifest:', manifest);
  return manifest;
}

// --- Application bundle: single TypeScript entry point ---
const bundleConfig = {
  entryPoints: ['ts/app.ts'],
  outfile: 'static/js/app.js',
  bundle: true,
  format: 'iife',
  target: 'es2020',
  sourcemap: isDev,
  minify: !isDev,
  logLevel: 'info',
};

if (isDev) {
  buildVendor();
  fs.mkdirSync('static/js', { recursive: true });
  const ctx = await esbuild.context(bundleConfig);
  await ctx.watch();
  console.log('Watching TypeScript sources for changes...');
} else {
  fs.mkdirSync('static/js', { recursive: true });
  await esbuild.build(bundleConfig);
  console.log('Build complete');
  buildVendor();
}
