import assert from "node:assert/strict";
import { test } from "node:test";
import { codeLanguage, detectCodeLanguage } from "./code-language.ts";

test("complete JSON objects and arrays are JSON; fragments, logs and scalars are not", () => {
    assert.equal(detectCodeLanguage(' \n{"enabled": true}\n'), "json");
    assert.equal(detectCodeLanguage('[false, {"id": 5}]'), "json");
    for (const text of ['{"enabled":', 'log: {"enabled": true}', '{"ok": true}\n{"ok": false}', "true", "42"])
        assert.equal(detectCodeLanguage(text), undefined);
    assert.equal(detectCodeLanguage(JSON.stringify(["a".repeat(128 * 1024)])), undefined);
});

test("HTTP messages, shell, SQL, Python and markup are recognised from their first lines", () => {
    const cases = [
        ["GET /publicWin/meun.aspx HTTP/1.1\nHost: 198.51.100.31:8018", "http"],
        ["GET http://example.test/api/mobile/code?mobile=1\nHTTP/1.1 200 application/json\n{}", "http"],
        ['HTTP/1.1 200\n{"resultCode":500}', "http"],
        ['curl -sk -H "Host: a.example" \\\n  https://198.51.100.112/actuator/heapdump -o x.hprof\n# -> 200', "bash"],
        ["# 判断用户名是否有效\nfor u in admin test probe; do\n  printf '%s -> ' \"$u\"\ndone", "bash"],
        ["$ python3 - <<'PY'\nimport zipfile\nPY", "bash"],
        ["   curl -s -o /dev/null -w '%{http_code}\\n' http://198.51.100.105:8767/actuator\n   # 200", "bash"],
        ["PGPASSWORD=x psql -h 10.0.0.1 -U postgres", "bash"],
        ["root@web-01:~# id", "bash"],
        ["#!/bin/sh\nset -e", "bash"],
        ["SHOW GRANTS", "sql"],
        ["-- 读库版本\nSELECT VERSION(), CURRENT_USER();", "sql"],
        ["select name from users where id = 1", "sql"],
        ["# 口令占位\nimport pymysql\nc = pymysql.connect(host='198.51.100.25')", "python"],
        ["from requests import get\nprint(get('http://x').status_code)", "python"],
        ['<?xml version="1.0"?>\n<a/>', "xml"],
        ["<!DOCTYPE html>\n<html></html>", "html"],
    ];
    for (const [code, lang] of cases) assert.equal(detectCodeLanguage(code), lang, code);
});

test("command output, annotated transcripts and prose stay plain text", () => {
    for (const code of [
        "uid=33(www-data) gid=33(www-data) groups=33(www-data)\niZsimccad5739f7Z\nwww-data",
        "GET /prod-api/api/login/getMealList?storeId=1 -> 200, 4 条 (早餐/午餐/晚餐/宵夜)",
        "POST https://sandbox.example/ai/mcp   Authorization: Bearer <key>\n{}",
        "RunCommand(Type=RunShellScript, Username=root)\n-> InvokeId=t-gz074",
        "aliyun 邮件:\n  oss: ok",
        "use the admin account to log in",
        "show the page to the user",
        "# 只有注释",
        "",
    ])
        assert.equal(detectCodeLanguage(code), undefined, code);
});

test("a written language is kept; plain labels are guessed and kept when nothing matches", () => {
    assert.equal(codeLanguage("python", "curl -s http://x"), "python");
    assert.equal(codeLanguage("text", "curl -s http://x"), "bash");
    assert.equal(codeLanguage("TEXT", "SHOW GRANTS"), "sql");
    assert.equal(codeLanguage("plaintext", "GET / HTTP/1.1"), "http");
    assert.equal(codeLanguage(undefined, "curl -s http://x"), "bash");
    assert.equal(codeLanguage("text", "uid=0(root)"), "text");
    assert.equal(codeLanguage(undefined, "uid=0(root)"), undefined);
});
