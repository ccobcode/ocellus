// 语言的认法 (languages.ts, CodeMirror 的 language-data): node --test 直接跑.
import assert from "node:assert/strict";
import { test } from "node:test";
import { languageNamed, languageOfFile } from "./languages.ts";

const file = (path) => languageOfFile(path)?.name;
const named = (name) => languageNamed(name)?.name;

test("files are known by name first, then by extension", () => {
    assert.equal(file("docker/sandbox/Dockerfile"), "Dockerfile");
    assert.equal(file("CMakeLists.txt"), "CMake");
    assert.equal(file("Jenkinsfile"), "Groovy");
    assert.equal(file("Gemfile"), "Ruby");
    assert.equal(file("nginx.conf"), "Nginx");
    assert.equal(file("a.ts"), "TypeScript");
    assert.equal(file("a.d.ts"), "TypeScript");
    assert.equal(file("a.rs"), "Rust");
    assert.equal(file("a.cs"), "C#");
    assert.equal(file("a.h"), "C");
    assert.equal(file("README.MD"), "Markdown");
    assert.equal(file("notes.unknownext"), undefined);
});

test("Markdown files load the variant that understands YAML frontmatter", async () => {
    const markdown = languageOfFile("docs/a.md");
    assert.equal(markdown, languageNamed("markdown"));
    const support = await markdown.load();
    const tree = support.language.parser.parse("---\ntitle: x\n---\n# Heading\n");
    assert.match(tree.toString(), /Frontmatter/);
});

test("fence names are known by language name and alias, then as an extension", () => {
    assert.equal(named("go"), "Go");
    assert.equal(named("Dockerfile"), "Dockerfile");
    assert.equal(named("bash"), "Shell");
    assert.equal(named("py"), "Python");
    assert.equal(named("yml"), "YAML");
    assert.equal(named("patch"), "diff");
    assert.equal(named("nosuchlang"), undefined);
});
