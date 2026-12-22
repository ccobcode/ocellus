import test from "node:test";
import assert from "node:assert/strict";
import { filterBoard, matchesSearch, searchQuery, searchText, titleStarts } from "../web/motive/search-model.js";

const libraryEntry = { kind: "library", id: "8f1c-uuid", short_id: "n12", title: "Login locks after 5 failures" };
const finding = { kind: "finding", id: "a07d-uuid", short_id: "f3", title: "验证码开关在 settings 表" };
const task = { kind: "task", id: "c55e-uuid", short_id: "t7", title: "核对锁定时长" };

test("match: title, id, short code, and kind name, case-insensitive; the query is first normalized to lowercase without whitespace", () => {
    assert.equal(searchQuery("  N12 "), "n12");
    assert.equal(searchQuery(undefined), "");
    assert.ok(matchesSearch(libraryEntry, searchQuery("N12")), "短编号, 大写也算");
    assert.ok(matchesSearch(libraryEntry, searchQuery("locks AFTER")), "标题片段");
    assert.ok(matchesSearch(libraryEntry, searchQuery("8f1c")), "id");
    assert.ok(matchesSearch(finding, searchQuery("漏洞")), "种类名");
    assert.ok(matchesSearch(finding, searchQuery("验证码")), "中文标题");
    assert.equal(matchesSearch(task, searchQuery("n12")), false);
    assert.ok(matchesSearch({ kind: "log", id: "x" }, searchQuery("日志")), "没有标题与编号的节点照样按种类名认");
    assert.ok(titleStarts(task, "核对"));
    assert.equal(titleStarts(task, "锁定"), false);
});

test("blackboard filter: unchanged when not searching; while searching each category keeps only matches, and categories with no hits are empty arrays (count 0)", () => {
    const lists = { library: [libraryEntry], finding: [finding], task: [task], resource: [] };
    assert.equal(filterBoard(lists, ""), lists, "空查询原样返回");
    assert.equal(filterBoard(lists, "   "), lists, "只有空白也算没在搜");
    const hits = filterBoard(lists, "T7");
    assert.deepEqual(Object.fromEntries(Object.entries(hits).map(([kind, nodes]) => [kind, nodes.length])), {
        library: 0,
        finding: 0,
        task: 1,
        resource: 0,
    });
    assert.equal(hits.task[0], task, "留下的是原来的节点");
    assert.deepEqual(filterBoard(lists, "锁").library, [], "知识库的标题是英文, 不中");
    assert.deepEqual(filterBoard(lists, "锁").task, [task]);
});

test("blackboard filter matches like the ledgers: any word hits, more hits first, the dropdown stays a whole-string substring", () => {
    const both = { kind: "library", id: "k-both", short_id: "n20", title: "Login lockout after failures" };
    const login = { kind: "library", id: "k-login", short_id: "n21", title: "Login page layout" };
    const lockout = { kind: "library", id: "k-lock", short_id: "n22", title: "Account lockout policy" };
    const none = { kind: "library", id: "k-none", short_id: "n23", title: "Unrelated note" };
    const lists = { library: [none, login, lockout, both], task: [task] };
    assert.deepEqual(
        filterBoard(lists, "login lockout").library,
        [both, login, lockout],
        "任一词命中, 命中词多的在前, 同数保持原序",
    );
    assert.deepEqual(
        filterBoard(lists, "  LOCKOUT   login ").library,
        [both, login, lockout],
        "大小写与多余空白不影响",
    );
    assert.deepEqual(filterBoard(lists, "login nothing").library, [login, both], "未命中的词不拦住别的词");
    assert.deepEqual(filterBoard(lists, "zzz").library, [], "一个词都没中则为空");
    assert.ok(searchText(both).includes("n20"), "短编号在可搜文字里");
    assert.equal(matchesSearch(both, "login page"), false, "联想下拉不分词: 整串必须连续出现");
    assert.equal(matchesSearch(login, "login page"), true);
});
