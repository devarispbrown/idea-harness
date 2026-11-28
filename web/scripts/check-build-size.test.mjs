// The graph walker in check-build-size.mjs reads minified Vite output with
// regexes, so these fixtures are written in the shapes Vite 5 actually emits
// (copied from a real web/dist): `import{a as b}from"./x.js"`, a side-effect
// `import"./x.js"`, `import("./x.js")` behind __vitePreload, and the
// __vite__mapDeps preload list of base-relative "assets/..." paths.
import { afterEach, describe, expect, it } from "vitest";
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { analyze, violations } from "./check-build-size.mjs";

const dirs = [];
afterEach(() => {
  while (dirs.length) rmSync(dirs.pop(), { recursive: true, force: true });
});

function dist(files) {
  const root = mkdtempSync(join(tmpdir(), "size-check-"));
  dirs.push(root);
  for (const [name, body] of Object.entries(files)) {
    mkdirSync(dirname(join(root, name)), { recursive: true });
    writeFileSync(join(root, name), body);
  }
  return root;
}

const page = (entry, css) =>
  `<!doctype html><html><head>` +
  `<script type="module" crossorigin src="/assets/${entry}"></script>` +
  `<link rel="modulepreload" crossorigin href="/assets/modulepreload-polyfill-X.js">` +
  `<link rel="stylesheet" crossorigin href="/assets/${css}">` +
  `</head><body></body></html>`;

const healthy = {
  "index.html": page("main-A.js", "main-A.css"),
  "api-reference.html": page("api-reference-B.js", "api-reference-B.css"),
  "offline.html": "<!doctype html><p>offline</p>",
  "sw.js": "self.addEventListener('fetch',()=>{})",
  "assets/modulepreload-polyfill-X.js": "(function(){})();",
  "assets/main-A.js": `import"./modulepreload-polyfill-X.js";import{j as s}from"./vendor-A.js";console.log(s);`,
  "assets/vendor-A.js": `export const j=1;`,
  "assets/main-A.css": "body{}",
  "assets/api-reference-B.js":
    `const __vite__mapDeps=(i,m=__vite__mapDeps,d=(m.f||(m.f=["assets/icon.svg-C.js","assets/modulepreload-polyfill-X.js","assets/Agent-D.css"])))=>i.map(i=>d[i]);` +
    `import"./modulepreload-polyfill-X.js";` +
    `const a=()=>Ze(()=>import("./AgentScalarChatInterface.vue-D.js"),__vite__mapDeps([0,1,2]));` +
    `const t="from\\"./not-an-edge.js\\"";`,
  "assets/icon.svg-C.js": `import{x}from"./api-reference-B.js";export default x;`,
  "assets/AgentScalarChatInterface.vue-D.js": `import{y}from"./chat-dep-E.js";export{y};`,
  "assets/chat-dep-E.js": `export const y=2;`,
  "assets/api-reference-B.css": "a{}",
  "assets/Agent-D.css": "b{}",
};

describe("check-build-size graph walker", () => {
  it("splits each page into initial, deferred and css", () => {
    const r = analyze(dist(healthy));
    const names = (g) => g.files.map((f) => f.file);
    expect(names(r.pages["index.html"].initial)).toEqual([
      "assets/main-A.js",
      "assets/modulepreload-polyfill-X.js",
      "assets/vendor-A.js",
    ]);
    expect(names(r.pages["index.html"].deferred)).toEqual([]);
    expect(names(r.pages["index.html"].css)).toEqual(["assets/main-A.css"]);

    const ref = r.pages["api-reference.html"];
    expect(names(ref.initial)).toEqual(["assets/api-reference-B.js", "assets/modulepreload-polyfill-X.js"]);
    // A deferred chunk's static import back into the entry stays initial, and
    // the dynamic chunk's own static deps are deferred with it.
    expect(names(ref.deferred)).toEqual([
      "assets/AgentScalarChatInterface.vue-D.js",
      "assets/chat-dep-E.js",
      "assets/icon.svg-C.js",
    ]);
    expect(names(ref.css)).toEqual(["assets/Agent-D.css", "assets/api-reference-B.css"]);

    // sw.js sits outside assets/ (copied from web/public) and is not reported.
    expect(r.unreferenced).toEqual([]);
    expect(r.missing).toEqual([]);
    expect(violations(r)).toEqual([]);
  });

  it("reports a JS chunk no page reaches", () => {
    const r = analyze(dist({ ...healthy, "assets/orphan-Z.js": "export{}" }));
    expect(r.unreferenced).toEqual(["assets/orphan-Z.js"]);
  });

  it("fails rule (a) when the app shares a chunk with the reference", () => {
    // What Rollup emits when main.tsx imports @scalar/api-reference: a chunk
    // both entries import.
    const r = analyze(
      dist({
        ...healthy,
        "assets/main-A.js": `import"./modulepreload-polyfill-X.js";import{v}from"./scalar-shared-F.js";`,
        "assets/api-reference-B.js": `import{v}from"./scalar-shared-F.js";`,
        "assets/scalar-shared-F.js": "export const v=0;",
      }),
    );
    const v = violations(r);
    expect(v.some((m) => m.startsWith("structural (a)") && m.includes("assets/scalar-shared-F.js"))).toBe(true);
  });

  it("fails rule (b) when the AgentScalar chunk is loaded up front", () => {
    const r = analyze(
      dist({
        ...healthy,
        "assets/api-reference-B.js": `import"./AgentScalarChatInterface.vue-D.js";`,
      }),
    );
    expect(violations(r).some((m) => m.startsWith("structural (b)"))).toBe(true);
  });

  it("fails a byte budget, raw and gzip", () => {
    const r = analyze(dist(healthy));
    const v = violations(r, { "index.html": { initial: { raw: 10, gzip: 10 }, deferred: { raw: 0, gzip: 0 }, css: { raw: 1e6, gzip: 1e6 } } });
    expect(v.some((m) => m.startsWith("index.html initial:") && m.includes("raw bytes"))).toBe(true);
    expect(v.some((m) => m.startsWith("index.html initial:") && m.includes("gzip -9 bytes"))).toBe(true);
    expect(violations(r, {}, 10).some((m) => m.startsWith("whole dist:"))).toBe(true);
  });

  it("reports a reference to a file the dist does not have", () => {
    const r = analyze(dist({ ...healthy, "assets/main-A.js": `import"./gone-G.js";` }));
    expect(r.missing).toEqual(["assets/gone-G.js"]);
    expect(violations(r).some((m) => m.includes("assets/gone-G.js"))).toBe(true);
  });

  it("checks no reference rules on an APIDOCS=0 build", () => {
    const { "api-reference.html": _drop, ...appOnly } = healthy;
    const r = analyze(dist(appOnly));
    expect(r.pages["api-reference.html"]).toBeUndefined();
    expect(violations(r)).toEqual([]);
  });
});
