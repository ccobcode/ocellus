import readline from "node:readline";

/**
 * Ocellus 插件边车运行时: stdio NDJSON/JSON-RPC (见 @docs/runtime/plugin-protocol.md).
 * 读循环异步分派宿主调用以支持嵌套 capability.call (带 parent 绑定调用上下文); stdout 专走协议, 日志写 stderr.
 */
export async function startRuntime({
    manifest,
    tools = {},
    automators = {},
    routes = {},
    mentions = {},
    teams = {},
    layers,
    committed = () => 0,
}) {
    const rl = readline.createInterface({ input: process.stdin });
    const pending = new Map();
    let sequence = 0;
    const write = (message) => process.stdout.write(`${JSON.stringify(message)}\n`);

    function call(capability, args, parent) {
        const id = `js-${++sequence}`;
        return new Promise((resolve, reject) => {
            pending.set(id, { resolve, reject });
            write({ id, method: "capability.call", params: { capability, args, ...(parent ? { parent } : {}) } });
        });
    }

    async function invoke({ id, method, params = {} }) {
        const ctx = { call: (capability, args) => call(capability, args, id) };
        switch (method) {
            case "plugin.manifest":
                return manifest();
            case "tool.call": {
                const tool = tools[params.name];
                if (!tool) throw new Error(`Unknown tool ${params.name}`);
                const value = await tool.call(ctx, params.input ?? {}, params.env ?? {});
                return typeof value === "object" && value !== null ? value : { output: String(value ?? "") };
            }
            case "automator.invoke": {
                const handler = automators[params.automator]?.[params.rule];
                if (!handler) throw new Error(`Unknown Automator rule ${params.automator}/${params.rule}`);
                return handler(ctx, {
                    event: params.event ?? {},
                    team: params.team ?? {},
                    sessions: params.sessions ?? [],
                });
            }
            case "http.handle": {
                const handler = routes[params.route];
                if (!handler) throw new Error(`Unknown HTTP handler ${params.route}`);
                return handler(ctx, params);
            }
            case "mention.search":
            case "mention.resolve": {
                const handler = mentions[params.kind]?.[method.slice("mention.".length)];
                if (!handler) throw new Error(`Unknown reference kind ${params.kind}`);
                return handler(ctx, params);
            }
            case "team.templates":
            case "team.skills":
            case "team.template.get":
            case "team.template.save":
            case "team.template.delete":
            case "team.template.copy": {
                const handler = teams[params.automator]?.[method.slice("team.".length)];
                if (!handler) throw new Error(`Automator ${params.automator} has no team template`);
                return handler(ctx, params);
            }
            case "role.layers":
                return layers(ctx, params);
            case "plugin.shutdown":
                setImmediate(() => rl.close());
                return null;
            default:
                throw new Error(`Unknown host method ${method}`);
        }
    }

    /** 调用期间有写事务提交 (含部分提交后抛错) 时, 在返回前发出 data.changed 通知宿主刷新控制台. */
    async function answer(msg) {
        const before = committed();
        try {
            return await invoke(msg);
        } finally {
            if (committed() !== before) await call("data.changed", {}, msg.id).catch(() => {});
        }
    }

    for await (const line of rl) {
        if (!line.trim()) continue;
        let msg;
        try {
            msg = JSON.parse(line);
        } catch (err) {
            console.error(`invalid host JSON: ${err.message}`);
            continue;
        }
        if (!msg.method) {
            const waiter = pending.get(msg.id);
            if (!waiter) continue;
            pending.delete(msg.id);
            if (msg.error) waiter.reject(new Error(msg.error.message || "Host capability call failed"));
            else waiter.resolve(msg.result);
            continue;
        }
        void (async () => {
            try {
                write({ id: msg.id, result: (await answer(msg)) ?? null });
            } catch (err) {
                write({
                    id: msg.id,
                    error: {
                        message: err?.message || String(err),
                        ...(Number.isInteger(err?.code) ? { code: err.code } : {}),
                    },
                });
            }
        })();
    }
}
