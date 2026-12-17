// Markdown 的管线 (markdown-pipeline.ts) 照真实 README 的写法渲染: node --test 直接跑 (Node 去掉类型), 不经界面组件.
import assert from "node:assert/strict";
import { test } from "node:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import Markdown, { defaultUrlTransform } from "react-markdown";
import { rehypePluginsFor, remarkPluginsFor, resolveSrcset } from "./markdown-pipeline.ts";

/** 同 components/web-link 的 useContentUrls: 带协议与 # 的照缺省, 路径按 base 解析成工作空间的文件, 没有 base 时为空. */
const urls =
    (base = "/w/docs") =>
    (url) => {
        const safe = defaultUrlTransform(url);
        if (!safe || safe.startsWith("#") || /^[a-z][a-z\d+.-]*:/i.test(safe)) return safe;
        return base ? `/raw?path=${encodeURIComponent(`${base}/${safe}`)}` : "";
    };

const render = (source, text, resolve = urls()) =>
    renderToStaticMarkup(
        createElement(
            Markdown,
            {
                remarkPlugins: remarkPluginsFor(source),
                rehypePlugins: rehypePluginsFor(source, resolve),
                urlTransform: resolve,
            },
            text,
        ),
    );

const README = `<p align="center">
  <img src="img/logo.svg" width="112" alt="Ocellus">
</p>

<h1 align="center">Ocellus</h1>

<table><tr><td width="33.33%" align="center">
<picture>
  <source media="(prefers-color-scheme: dark)" srcset="shots/dark.png">
  <img src="shots/light.png" width="576" alt="Shot">
</picture>
</td></tr></table>

<details><summary>Install</summary>

Run \`make\` then open [the guide](guide.md) or [the site](https://example.com).

</details>

<script>alert(1)</script>
<img src="x.png" onerror="alert(2)">
`;

test("documents render README HTML as GitHub does: alignment, widths, details and pictures stay, scripts and handlers go", () => {
    const html = render("document", README);
    assert.match(html, /<p align="center">/);
    assert.match(html, /<h1 align="center">Ocellus<\/h1>/);
    // react-markdown 把单元格的 align 写成 text-align (缺省的 tableCellAlignToStyle)
    assert.match(html, /<td width="33.33%" style="text-align:center">/);
    assert.match(html, /<img src="[^"]*logo\.svg" width="112" alt="Ocellus"/);
    assert.match(html, /<details><summary>Install<\/summary>/);
    assert.doesNotMatch(html, /<script|onerror|alert/);
});

test("documents resolve every path where the content lives: links, images and picture srcset; web links stay", () => {
    const html = render("document", README);
    const raw = (path) => `/raw?path=${encodeURIComponent(`/w/docs/${path}`)}`.replaceAll("&", "&amp;");
    assert.ok(html.includes(`src="${raw("img/logo.svg")}"`), html);
    assert.ok(
        html.includes(`srcSet="${raw("shots/dark.png")}"`) || html.includes(`srcset="${raw("shots/dark.png")}"`),
        html,
    );
    assert.ok(html.includes(`src="${raw("shots/light.png")}"`), html);
    assert.ok(html.includes(`href="${raw("guide.md")}"`), html);
    assert.ok(html.includes('href="https://example.com"'), html);
});

test("without a base a path is not left for the browser to resolve against the console URL", () => {
    const html = render("document", README, urls(""));
    assert.doesNotMatch(html, /src="img\/|srcset="shots\/|srcSet="shots\/|href="guide\.md"/i);
    assert.match(html, /href="https:\/\/example\.com"/);
});

test("messages show raw HTML as text, keeping its line breaks", () => {
    const html = render("message", "<role>\nplanner\n</role>\n\nok <b>bold</b>");
    assert.match(html, /&lt;role&gt;/);
    assert.doesNotMatch(html, /<role>|<b>/);
    assert.match(html, /white-space|whitespace-pre-wrap/);
});

test("resolveSrcset keeps size descriptors and drops entries that do not resolve", () => {
    const resolve = (url) => (url.startsWith("ok/") ? `/raw/${url}` : "");
    assert.equal(resolveSrcset("ok/a.png 1x, ok/b.png 2x", resolve), "/raw/ok/a.png 1x, /raw/ok/b.png 2x");
    assert.equal(resolveSrcset("ok/a.png 480w, no/b.png 960w", resolve), "/raw/ok/a.png 480w");
    assert.equal(resolveSrcset("no/a.png", resolve), "");
});

test("terminal colors in a message color its text, stay out of links and reach code blocks untouched", () => {
    const E = "\u001b";
    const html = render(
        "message",
        `${E}[32m[ok]${E}[0m see https://a.test/x${E}[0m \`${E}[1mcode${E}[0m\`\n\n\`\`\`\n${E}[31mred\n\`\`\``,
    );
    assert.match(html, /<span style="color:var\(--term-green\)">\[ok\]<\/span> see <a href="https:\/\/a\.test\/x">/);
    assert.match(html, /<code>code<\/code>/);
    assert.ok(html.includes(`<pre><code>${E}[31mred`));
});
