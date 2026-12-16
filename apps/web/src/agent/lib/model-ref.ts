import type { AgentModel, AgentProvider } from "./types";

/** 选中的模型连同它所属的供应商 (同一模型 id 可配在多个供应商下, 如同一模型的多个账号). */
export interface ModelChoice {
    provider: AgentProvider;
    model: AgentModel;
}

/** 会话, 偏好与 Role 覆盖所存的模型引用 `<供应商 id>:<模型 id>` (与后端 store.ModelRef 一致). */
export function modelRef(c: ModelChoice): string {
    return `${c.provider.id}:${c.model.id}`;
}

/** 解析模型引用 (与后端 store.ModelByRef 一致): 限定引用取该供应商下的模型; 裸模型 id 与失效的限定引用取首个列出该模型的供应商. */
export function findModel(providers: AgentProvider[], ref: string): ModelChoice | undefined {
    const qualified = /^(\d+):(.+)$/s.exec(ref);
    const id = qualified ? qualified[2] : ref;
    let fallback: ModelChoice | undefined;
    for (const provider of providers) {
        const model = provider.models.find((m) => m.id === id);
        if (!model) continue;
        if (qualified && provider.id === Number(qualified[1])) return { provider, model };
        fallback ??= { provider, model };
    }
    return fallback;
}

/** 按模型优先级 (运行设置 model_priority, 模型引用从高到低) 排列全部模型, 与后端 modelport.order 一致:
 * 未列出的按供应商与模型的配置顺序排在其后, 失效与重复引用忽略. 首项即默认模型. */
export function orderModels(providers: AgentProvider[], priority: readonly string[]): ModelChoice[] {
    const byRef = new Map<string, ModelChoice>();
    for (const provider of providers)
        for (const model of provider.models) {
            const c = { provider, model };
            if (!byRef.has(modelRef(c))) byRef.set(modelRef(c), c);
        }
    const out: ModelChoice[] = [];
    for (const ref of priority) {
        const c = byRef.get(ref);
        if (c && !out.includes(c)) out.push(c);
    }
    for (const c of byRef.values()) if (!out.includes(c)) out.push(c);
    return out;
}

/** 默认模型: 模型优先级首项. */
export function defaultModel(providers: AgentProvider[], priority: readonly string[]): ModelChoice | undefined {
    return orderModels(providers, priority)[0];
}
