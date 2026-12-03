// 地址栏里写的东西读成网址还是工作空间里的路径 (address.ts): node --test 直接跑 (Node 去掉类型).
import assert from "node:assert/strict";
import { test } from "node:test";
import {
    absoluteWorkspacePath,
    besidePath,
    completionOf,
    readAddress,
    splitPath,
    typedURL,
    workspacePath,
} from "./address.ts";

const ORIGIN = "http://localhost:10400";

test("anything written with http(s):// is a URL; other protocols and the console's own address do not open", () => {
    assert.deepEqual(readAddress("https://example.com/a?b=1"), { kind: "web", url: "https://example.com/a?b=1" });
    assert.deepEqual(readAddress("  HTTP://Example.com  "), { kind: "web", url: "http://example.com/" });
    assert.deepEqual(readAddress("ftp://example.com/x"), { kind: "invalid" });
    assert.deepEqual(readAddress("file:///etc/hosts"), { kind: "invalid" });
    assert.deepEqual(readAddress("http://localhost:10400/workspaces", "", ORIGIN), { kind: "invalid" });
    assert.equal(readAddress("   "), null);
});

test("without a protocol only something that looks like a host name gets a URL: domains use https, localhost, IPs and host names with a port use http", () => {
    assert.equal(typedURL("example.com"), "https://example.com/");
    assert.equal(typedURL("docs.example.co.uk/guide#top"), "https://docs.example.co.uk/guide#top");
    assert.equal(typedURL("localhost:3000"), "http://localhost:3000/");
    assert.equal(typedURL("localhost"), "http://localhost/");
    assert.equal(typedURL("127.0.0.1:8080/x"), "http://127.0.0.1:8080/x");
    assert.equal(typedURL("devbox:9000"), "http://devbox:9000/");
    assert.equal(typedURL("localhost:10400", ORIGIN), null);
    for (const text of [
        "src/main.go",
        "notes",
        "Makefile",
        "my file.txt",
        "a/b.c/d",
        "./x.com",
        "mailto:a@example.com",
    ])
        assert.equal(typedURL(text), null, text);
});

test("everything else is a path in the workspace; one that looks like a host name also carries a URL, used when the path is not found", () => {
    assert.deepEqual(readAddress("src/main.go"), { kind: "path", path: "src/main.go", url: null });
    assert.deepEqual(readAddress("README.md"), { kind: "path", path: "README.md", url: "https://readme.md/" });
    assert.deepEqual(readAddress("example.com"), { kind: "path", path: "example.com", url: "https://example.com/" });
    assert.deepEqual(readAddress("localhost:3000"), {
        kind: "path",
        path: "localhost:3000",
        url: "http://localhost:3000/",
    });
});

test("paths are normalized relative to the workspace root", () => {
    const root = "/Users/me/.ocellus/workspaces/9/files";
    assert.equal(workspacePath("/Users/me/.ocellus/workspaces/9/files/src/a.go", root), "src/a.go");
    assert.equal(workspacePath("/Users/me/.ocellus/workspaces/9/files", root), "");
    assert.equal(
        workspacePath("/Users/me/.ocellus/workspaces/9/files2/a.go", root),
        "/Users/me/.ocellus/workspaces/9/files2/a.go",
    );
    assert.equal(
        workspacePath("/Users/me/.ocellus/workspaces/9/shells/3.output", root),
        "/Users/me/.ocellus/workspaces/9/shells/3.output",
    );
    assert.equal(workspacePath("C:\\ws\\docs\\a.md", "C:\\ws"), "docs/a.md");
    assert.equal(workspacePath("./docs//guide/"), "docs/guide");
    assert.equal(workspacePath("/src/a.go"), "/src/a.go");
    assert.equal(workspacePath("/etc//../etc/hosts"), "/etc/hosts");
    assert.equal(workspacePath("/.."), "/");
    assert.equal(workspacePath("~/notes/./a.md"), "~/notes/a.md");
    assert.equal(workspacePath("~"), "~");
    assert.equal(workspacePath("C:\\data\\a.md"), "C:/data/a.md");
    assert.equal(workspacePath('"my notes/a b.txt"'), "my notes/a b.txt");
    assert.equal(workspacePath("src/../docs/a.md"), "docs/a.md");
    assert.equal(workspacePath("../outside"), "../outside");
    assert.equal(workspacePath("src/../../x"), "../x");
    assert.equal(workspacePath("."), "");
});

test("completion: what ends at / is a directory and the last segment is the name being typed; anything with a protocol is not completed", () => {
    assert.deepEqual(completionOf("src/ma"), { dir: "src", prefix: "ma" });
    assert.deepEqual(completionOf("src/"), { dir: "src", prefix: "" });
    assert.deepEqual(completionOf("rea"), { dir: "", prefix: "rea" });
    assert.deepEqual(completionOf("/"), { dir: "/", prefix: "" });
    assert.deepEqual(completionOf("/et"), { dir: "/", prefix: "et" });
    assert.deepEqual(completionOf("/etc/ho"), { dir: "/etc", prefix: "ho" });
    assert.deepEqual(completionOf("~/no"), { dir: "~", prefix: "no" });
    assert.deepEqual(completionOf("/ws/docs/gu", "/ws"), { dir: "docs", prefix: "gu" });
    assert.equal(completionOf("https://exa"), null);
    assert.deepEqual(completionOf("../x"), { dir: "..", prefix: "x" });
    assert.equal(completionOf(""), null);
});

test("splitPath: the directory and the last name; a root directory keeps its slash", () => {
    assert.deepEqual(splitPath("a.go"), { dir: "", name: "a.go" });
    assert.deepEqual(splitPath("src/a.go"), { dir: "src", name: "a.go" });
    assert.deepEqual(splitPath("/etc"), { dir: "/", name: "etc" });
    assert.deepEqual(splitPath("/etc/hosts"), { dir: "/etc", name: "hosts" });
    assert.deepEqual(splitPath("C:/data"), { dir: "C:/", name: "data" });
});

test("file identities and copied paths are absolute and normalized", () => {
    assert.equal(absoluteWorkspacePath("docs/../a.txt", "/project"), "/project/a.txt");
    assert.equal(absoluteWorkspacePath("../a.txt", "/project"), "/a.txt");
    assert.equal(absoluteWorkspacePath("/outside/a.txt", "/project"), "/outside/a.txt");
    assert.equal(absoluteWorkspacePath("~/a.txt", "/project", "/Users/me"), "/Users/me/a.txt");
    assert.equal(absoluteWorkspacePath("a.txt", "C:\\project"), "C:/project/a.txt");
    // the workspace directory (attachments, command output) lies beside the working directory, not under it
    assert.equal(
        absoluteWorkspacePath(
            "/Users/me/.ocellus/workspaces/9/uploads/20261120-120000/a.png",
            "/Users/me/.ocellus/workspaces/9/files",
        ),
        "/Users/me/.ocellus/workspaces/9/uploads/20261120-120000/a.png",
    );
});

test("besidePath: a relative path written in a file resolves against the file's directory", () => {
    assert.equal(besidePath("/w/docs/README.md", "img/logo.png"), "/w/docs/img/logo.png");
    assert.equal(besidePath("/w/docs/README.md", "./a b.svg"), "/w/docs/a b.svg");
    assert.equal(besidePath("/w/docs/README.md", "../site/art.svg"), "/w/site/art.svg");
    assert.equal(besidePath("docs/README.md", "../x.png"), "x.png");
    assert.equal(besidePath("C:/w/README.md", "img/x.png"), "C:/w/img/x.png");
});
