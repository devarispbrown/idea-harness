#!/usr/bin/env node
// Size budget for the built web UI (docs/plans/dev-tooling.md, #12).
//
//   node web/scripts/check-build-size.mjs [dist-dir]     (default: web/dist)
//
// Node built-ins only. It does not build: run it after `pnpm build` (or
// `make embed-web`), the way `make check-embed` runs after `make embed-web`.
// `make web-size-check` is the documented entry point.
//
// For each HTML page it walks the chunk graph from the page's own references:
//
//   initial   <script src> + <link rel=modulepreload> + their static
//             `import`/`export … from` closure -- what loads before first paint
//   deferred  everything reachable through a dynamic `import()` (and Vite's
//             __vite__mapDeps preload lists), minus initial
//   css       <link rel=stylesheet> + any .css a chunk names
//
// and enforces a raw and a gzip -9 budget on each group, plus a raw budget on
// the whole dist (it is all embedded in the binary: `//go:embed all:dist`).
// gzip is Node zlib level 9, so the figures differ slightly from Vite's own
// report, which uses the default level. They also differ by Node release,
// because each bundles its own zlib build: the same bytes measure up to about
// 0.5% larger under Node 22 (zlib 1.3.1, the version ci.yml pins) than under
// Node 26 (1.2.12). Raw bytes do not move.
//
// The two structural assertions matter more than the byte counts:
//
//   (a) the app (index.html) and the API reference (api-reference.html) share
//       no chunk but Vite's modulepreload polyfill. They are separate entries
//       so the app never ships Scalar's Vue runtime; an import of Scalar from
//       the app makes Rollup hoist a shared chunk, and this fails on it.
//   (b) Scalar's AgentScalarChatInterface chunk is never in a page's initial
//       set (the reference sets `agent: { disabled: true }`).
//
// Measured 2026-11-08 at 02a28e9 (fresh `pnpm build` under Node 22.22.2 and
// pnpm 10.34.3; byte-identical to the committed internal/web/dist). gzip is
// given under Node 22.22.2 / Node 26.8.1:
//
//   page                group      files   raw bytes   gzip -9 bytes
//   index.html          initial        2     466,515   140,532 / 140,329
//                       deferred       0           0         0 / 0
//                       css            1      92,499    16,193 / 16,192
//   api-reference.html  initial        2   2,982,939   911,620 / 907,734
//                       deferred      86     590,370   194,704 / 193,985
//                       css            1     253,843    39,341 / 39,277
//   whole dist          all files    101   4,412,256         -
//
// Largest deferred reference chunks: index-*.js (384,700 raw) and
// AgentScalarChatInterface.vue-*.js (143,030 raw); the other 84 are SVG icon
// chunks. No JS under assets/ is unreferenced.
//
// Raise a budget only with a fresh measurement in the commit: rerun this
// script, replace the table above with what it prints, and set the budget
// about 10-15% over the new figure. A budget raised without one stops meaning
// anything.

import { readFileSync, readdirSync, statSync, existsSync } from "node:fs";
import { dirname, join, posix, relative, resolve, sep } from "node:path";
import { gzipSync } from "node:zlib";
import { fileURLToPath, pathToFileURL } from "node:url";

// Bytes. About 10-15% over the measurement above.
export const BUDGETS = {
  "index.html": {
    initial: { raw: 530_000, gzip: 160_000 },
    // 0 today. The allowance lets someone split a route out of main without
    // first editing budgets: a split only makes initial smaller.
    deferred: { raw: 60_000, gzip: 20_000 },
    css: { raw: 105_000, gzip: 19_000 },
  },
  "api-reference.html": {
    initial: { raw: 3_400_000, gzip: 1_030_000 },
    deferred: { raw: 670_000, gzip: 220_000 },
    css: { raw: 290_000, gzip: 45_000 },
  },
};
export const DIST_RAW_BUDGET = 5_000_000;

// The app and the reference may share only this chunk (structural rule a).
const SHARED_ALLOWED = /(^|\/)modulepreload-polyfill-[^/]*\.js$/;
// Never in a page's initial set (structural rule b).
const NEVER_INITIAL = /(^|\/)AgentScalarChatInterface[^/]*\.js$/;

const APP_PAGE = "index.html";
const REFERENCE_PAGE = "api-reference.html";

// Edges in minified Vite/Rollup output. Only relative specifiers: a bare
// `from"x"` inside a string literal in Scalar's bundle is not an edge.
const STATIC_EDGE = /(?:\bimport|\bfrom)\s*["'](\.{1,2}\/[^"'\s]+?\.js)["']/g;
const DYNAMIC_EDGE = /\bimport\s*\(\s*["'](\.{1,2}\/[^"'\s]+?\.js)["']\s*\)/g;
// __vite__mapDeps lists what a dynamic import preloads, as base-relative paths.
const PRELOAD_EDGE = /["'](assets\/[^"'\s]+?\.(?:js|css))["']/g;

const toPosix = (p) => p.split(sep).join("/");

function walkFiles(dir) {
  const out = [];
  for (const name of readdirSync(dir)) {
    const full = join(dir, name);
    if (statSync(full).isDirectory()) out.push(...walkFiles(full));
    else out.push(full);
  }
  return out;
}

// A dist-relative posix path for a reference found in `fromFile` (itself
// dist-relative), or null when it points outside dist or at another origin.
function resolveRef(fromFile, ref) {
  if (/^[a-z]+:/i.test(ref) || ref.startsWith("//")) return null;
  const clean = ref.split(/[?#]/)[0];
  const joined = clean.startsWith("/")
    ? posix.normalize(clean.slice(1))
    : posix.normalize(posix.join(posix.dirname(fromFile), clean));
  return joined.startsWith("..") ? null : joined;
}

function attr(tag, name) {
  const m = tag.match(new RegExp(`\\b${name}\\s*=\\s*["']([^"']*)["']`, "i"));
  return m ? m[1] : null;
}

// What an HTML page loads directly: entry scripts, modulepreloads, stylesheets.
export function htmlRefs(html, page) {
  const scripts = [];
  const css = [];
  for (const tag of html.match(/<script\b[^>]*>/gi) ?? []) {
    const src = attr(tag, "src");
    if (src) scripts.push(resolveRef(page, src));
  }
  for (const tag of html.match(/<link\b[^>]*>/gi) ?? []) {
    const rel = (attr(tag, "rel") ?? "").toLowerCase().split(/\s+/);
    const href = attr(tag, "href");
    if (!href) continue;
    if (rel.includes("modulepreload")) scripts.push(resolveRef(page, href));
    else if (rel.includes("stylesheet")) css.push(resolveRef(page, href));
  }
  return { scripts: scripts.filter(Boolean), css: css.filter(Boolean) };
}

// Outgoing edges of one JS chunk, as dist-relative paths.
export function jsEdges(source, file) {
  const collect = (re, resolveFn) => {
    const out = new Set();
    for (const m of source.matchAll(re)) {
      const target = resolveFn(m[1]);
      if (target) out.add(target);
    }
    return out;
  };
  const rel = (spec) => resolveRef(file, spec);
  const fromRoot = (spec) => resolveRef("index.html", spec);
  const preload = collect(PRELOAD_EDGE, fromRoot);
  return {
    static: collect(STATIC_EDGE, rel),
    dynamic: new Set([...collect(DYNAMIC_EDGE, rel), ...[...preload].filter((p) => p.endsWith(".js"))]),
    css: new Set([...preload].filter((p) => p.endsWith(".css"))),
  };
}

// The whole analysis, no budgets applied. Exported for the unit test.
export function analyze(distDir) {
  const root = resolve(distDir);
  const files = walkFiles(root).map((f) => toPosix(relative(root, f)));
  const present = new Set(files);
  const cache = new Map();
  const read = (f) => {
    if (!cache.has(f)) cache.set(f, readFileSync(join(root, f)));
    return cache.get(f);
  };
  const sizes = new Map();
  const size = (f) => {
    if (!sizes.has(f)) {
      const buf = read(f);
      sizes.set(f, { raw: buf.length, gzip: gzipSync(buf, { level: 9 }).length });
    }
    return sizes.get(f);
  };
  const edges = new Map();
  const edgesOf = (f) => {
    if (!edges.has(f)) edges.set(f, jsEdges(read(f).toString("utf8"), f));
    return edges.get(f);
  };
  const missing = new Set();

  const closure = (starts, follow) => {
    const seen = new Set();
    const stack = [...starts];
    while (stack.length) {
      const f = stack.pop();
      if (seen.has(f)) continue;
      if (!present.has(f)) {
        missing.add(f);
        continue;
      }
      seen.add(f);
      for (const next of follow(f)) stack.push(next);
    }
    return seen;
  };

  const pages = {};
  for (const page of files.filter((f) => !f.includes("/") && f.endsWith(".html")).sort()) {
    const refs = htmlRefs(read(page).toString("utf8"), page);
    const initial = closure(refs.scripts.filter((f) => f.endsWith(".js")), (f) => edgesOf(f).static);
    const dynamicStarts = [...initial].flatMap((f) => [...edgesOf(f).dynamic]);
    const reachable = closure([...initial, ...dynamicStarts], (f) => {
      const e = edgesOf(f);
      return [...e.static, ...e.dynamic];
    });
    const deferred = new Set([...reachable].filter((f) => !initial.has(f)));
    const cssFiles = new Set(refs.css);
    for (const f of reachable) for (const c of edgesOf(f).css) cssFiles.add(c);
    for (const c of cssFiles) if (!present.has(c)) missing.add(c);
    const group = (set) => {
      const list = [...set]
        .filter((f) => present.has(f))
        .sort()
        .map((f) => ({ file: f, ...size(f) }));
      return {
        files: list,
        raw: list.reduce((n, f) => n + f.raw, 0),
        gzip: list.reduce((n, f) => n + f.gzip, 0),
      };
    };
    pages[page] = {
      initial: group(initial),
      deferred: group(deferred),
      css: group(cssFiles),
      reachable,
    };
  }

  const referenced = new Set(Object.values(pages).flatMap((p) => [...p.reachable]));
  const unreferenced = files.filter((f) => f.startsWith("assets/") && f.endsWith(".js") && !referenced.has(f));
  const distRaw = files.reduce((n, f) => n + read(f).length, 0);
  return { pages, unreferenced, missing: [...missing].sort(), distRaw, fileCount: files.length };
}

// Budget and structural violations, as human-readable strings.
export function violations(result, budgets = BUDGETS, distBudget = DIST_RAW_BUDGET) {
  const out = [];
  for (const [page, groups] of Object.entries(budgets)) {
    const measured = result.pages[page];
    if (!measured) continue; // APIDOCS=0 builds have no reference page
    for (const [name, limit] of Object.entries(groups)) {
      const got = measured[name];
      if (got.raw > limit.raw) out.push(`${page} ${name}: ${fmt(got.raw)} raw bytes > budget ${fmt(limit.raw)}`);
      if (got.gzip > limit.gzip) out.push(`${page} ${name}: ${fmt(got.gzip)} gzip -9 bytes > budget ${fmt(limit.gzip)}`);
    }
  }
  if (result.distRaw > distBudget) out.push(`whole dist: ${fmt(result.distRaw)} raw bytes > budget ${fmt(distBudget)}`);

  const app = result.pages[APP_PAGE];
  const ref = result.pages[REFERENCE_PAGE];
  if (!app) out.push(`${APP_PAGE} is missing from the dist`);
  if (app && ref) {
    const shared = [...app.reachable].filter((f) => ref.reachable.has(f) && !SHARED_ALLOWED.test(f)).sort();
    if (shared.length) {
      out.push(
        `structural (a): ${APP_PAGE} and ${REFERENCE_PAGE} share ${shared.join(", ")}.\n` +
          `    The app must never load the API reference's code (Scalar/Vue). Something in web/src/main.tsx's\n` +
          `    import graph now imports what web/src/api-reference.ts imports.`,
      );
    }
  }
  for (const [page, p] of Object.entries(result.pages)) {
    const bad = p.initial.files.map((f) => f.file).filter((f) => NEVER_INITIAL.test(f));
    if (bad.length) out.push(`structural (b): ${bad.join(", ")} is in ${page}'s initial set; it must only ever be deferred`);
  }
  for (const f of result.missing) out.push(`referenced but not in the dist: ${f}`);
  return out;
}

const fmt = (n) => n.toLocaleString("en-US");

function report(result) {
  const lines = [];
  const pad = (s, n) => String(s).padStart(n);
  for (const [page, p] of Object.entries(result.pages)) {
    const budget = BUDGETS[page];
    for (const name of ["initial", "deferred", "css"]) {
      const g = p[name];
      if (!budget && g.files.length === 0) continue;
      const limit = budget?.[name];
      const lim = limit ? `  (budget ${fmt(limit.raw)} / ${fmt(limit.gzip)})` : "  (no budget)";
      lines.push(`${page} ${name}: ${g.files.length} file(s), ${fmt(g.raw)} raw, ${fmt(g.gzip)} gzip -9${lim}`);
      for (const f of [...g.files].sort((a, b) => b.raw - a.raw)) {
        lines.push(`    ${pad(fmt(f.raw), 11)} ${pad(fmt(f.gzip), 10)}  ${f.file}`);
      }
    }
  }
  lines.push(`whole dist: ${result.fileCount} file(s), ${fmt(result.distRaw)} raw  (budget ${fmt(DIST_RAW_BUDGET)})`);
  if (result.unreferenced.length) {
    lines.push(`unreferenced JS (not counted in any page; a missed import edge shows up here):`);
    for (const f of result.unreferenced) lines.push(`    ${f}`);
  } else {
    lines.push("unreferenced JS: none");
  }
  return lines.join("\n");
}

function main() {
  const here = dirname(fileURLToPath(import.meta.url));
  const dist = process.argv[2] ?? join(here, "..", "dist");
  if (!existsSync(join(dist, APP_PAGE))) {
    console.error(`${dist}/${APP_PAGE} not found. Build first: make embed-web (or cd web && pnpm build).`);
    process.exit(2);
  }
  const result = analyze(dist);
  console.log(report(result));
  if (!result.pages[REFERENCE_PAGE]) {
    console.log(`${REFERENCE_PAGE} not built (APIDOCS=0): its budgets and rule (a) were not checked.`);
  }
  const bad = violations(result);
  if (bad.length) {
    console.error(`\nweb size check FAILED:\n${bad.map((b) => `  - ${b}`).join("\n")}`);
    console.error("Raise a budget only with a fresh measurement in the commit (see this script's header).");
    process.exit(1);
  }
  console.log("\nweb size check passed.");
}

if (process.argv[1] && import.meta.url === pathToFileURL(resolve(process.argv[1])).href) main();
