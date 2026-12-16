// 模型引用 (model-ref.ts): 同一模型 id 配在两个供应商下时, 引用带上供应商, 选哪家就是哪家; node --test 直接跑 (Node 去掉类型).
import assert from "node:assert/strict";
import { test } from "node:test";
import { defaultModel, findModel, modelRef, orderModels } from "./model-ref.ts";

const provider = (id, name, models) => ({ id, name, kind: "openai", base_url: "", has_key: true, models });
const providers = [
    provider(3, "账号 A", [
        { id: "gpt-x", name: "GPT-X" },
        { id: "llama3:8b", name: "Llama" },
    ]),
    provider(5, "账号 B", [
        { id: "gpt-x", name: "GPT-X" },
        { id: "llama3:8b", name: "Llama" },
    ]),
];
const pick = (ref) => {
    const c = findModel(providers, ref);
    return c && `${c.provider.name}/${c.model.id}`;
};

test("a qualified reference keeps its provider when two providers list the same model id", () => {
    assert.equal(pick("3:gpt-x"), "账号 A/gpt-x");
    assert.equal(pick("5:gpt-x"), "账号 B/gpt-x");
    assert.equal(pick("5:llama3:8b"), "账号 B/llama3:8b", "模型 id 自身可含冒号");
    assert.equal(modelRef(findModel(providers, "5:gpt-x")), "5:gpt-x", "解析结果拼回原引用");
});

test("a bare model id or a reference to a removed provider takes the first provider listing the model", () => {
    assert.equal(pick("gpt-x"), "账号 A/gpt-x");
    assert.equal(pick("llama3:8b"), "账号 A/llama3:8b");
    assert.equal(pick("9:gpt-x"), "账号 A/gpt-x");
    assert.equal(pick("3:nope"), undefined);
});

test("the model priority orders every model and its first entry is the default", () => {
    const refs = (priority) => orderModels(providers, priority).map(modelRef);
    assert.deepEqual(
        refs(["5:gpt-x", "9:gone", "3:llama3:8b", "5:gpt-x"]),
        ["5:gpt-x", "3:llama3:8b", "3:gpt-x", "5:llama3:8b"],
        "失效与重复的引用忽略, 未列出的按配置顺序排在后面",
    );
    assert.equal(modelRef(defaultModel(providers, ["5:gpt-x"])), "5:gpt-x");
    assert.equal(modelRef(defaultModel(providers, [])), "3:gpt-x", "没排优先级时取首个供应商的首个模型");
    assert.equal(defaultModel([], ["5:gpt-x"]), undefined);
});
