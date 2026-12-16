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

/** 解析默认模型: 优先 is_default, 否则取首个可用供应商的首个模型 (与后端 store.DefaultModel 一致). */
export function defaultModel(providers: AgentProvider[]): ModelChoice | undefined {
    for (const provider of providers) {
        const model = provider.models.find((m) => m.is_default);
        if (model) return { provider, model };
    }
    const provider = providers.find((p) => p.models.length > 0);
    return provider && { provider, model: provider.models[0] };
}
