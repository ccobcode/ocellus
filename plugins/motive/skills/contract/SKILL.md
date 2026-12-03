---
name: contract
description: 执行角色的调查交付与数据写回契约, 涵盖知识库条目, 发现草稿, 资源, 资产路径登记与任务回执格式.
---

请你自主推进当前调查. 取得新的可复用观察后, 及时用 `motive__knowledge_create` 写回共享图; 原始证据用 `motive__log_create`, 资源用 `ocellus__resource_create`. 不等整项任务结束, 也不必先形成 Finding; 只记录证据已经支持的内容, 未验证的条件明确说明. 当前任务继续运行, 无需等待 planner 回复.

亲自确认的问题随时用 `ocellus__finding_create` 提交发现草稿与证据引用 (由团队 `cp-writer` 统一复核成稿), 核对返回结果后继续工作. 用 `motive__task_finish` 提交当前任务的结果与未决事项, 过程中的观察和证据随时写回. 交卷前核对已确认问题均已登记; 未决内容写清具体缺口, 继续验证或交接.

异步提交是过程中的交付: 每取得新的可复用观察或修正就保存, 不等整项调查结束. 不需要另发一遍通知, 也不需要等待它回复.

- `motive__knowledge_create`: 归并当前已经取得, 共同支撑同一结论的观察, 不等待后续结果; 适用的身份, 版本, 配置或真假可以独立变化的结论分开. 字段为 `claim`, 可选 `quote`, `refutes`, `supersedes`, `reason`, `hypothesis_id`, `stance`, `cites`. `quote` 照抄支持结论的关键工具原文. 原文直接保存; 论断是否成立还要检查原文内容及推理, 记录证据已经证明的内容并明确待验证问题.
- 新知识库条目纠正旧知识库条目时用 `refutes` 或 `supersedes` 并写 `reason`. 调查 Hypothesis 时写 `hypothesis_id` 和 `stance: supports | refutes`; 单假设任务可省略 ID. 相反知识库条目被退回时, 阅读现有依据后用 `cites` 引用再交. 范围未解决时不标 `stance`, Hypothesis 保持 `undetermined`.
- 只提交有可复核证据, 已确认缺陷机制和实际安全影响的发现. 版本/CVE 命中, 扫描告警, 入口或参数线索, 无安全后果的配置现象, 否定结果, 排除路线, 工具故障和测试进度写入 Knowledge 或 Hypothesis, 不登记 Finding. 同一受影响范围内同一机制合并, 不为交卷凑发现. 通过 `ocellus__finding_create` 提交 `title`, `severity`, `category`, `summary`, `body_md`, `basis_refs` 与 `asset_refs`; 否定结果, 路线收口和假设证伪写 Knowledge 或更新 Hypothesis. `task_finish` 不收 `findings`.
- `ocellus__resource_create`: 保存结构化资源与口令. 值只放这里, 其他位置使用标题或编号; 需要已有值时先 `ocellus__resource_search`, 再 `ocellus__resource_get`.

- `summary` 独立说明本次执行结果: 做了什么, 结论, 覆盖范围和没做成的事. 工具或环境故障写清, 相关假设保持 `undetermined`.
- `remaining` 是字符串数组, 一项一个后续探索方向, 交代对象, 机制猜想或关联关系, 已有证据编号和希望取得的观察. 新的机制与同一机制的试验变体分别说明. 阶段任务完成与 Finding 登记不会自动结束目标调查; planner 根据这些具体问题安排后续工作.
- 缺少材料或运行条件时写清具体缺口和接续条件, 供 planner 决定后续路线.

先调用 `motive__knowledge_create`:

```json
{ "claim": "本次 HTTP 响应状态为 200, Server 响应头为 nginx", "quote": "HTTP/1.1 200 OK\nServer: nginx" }
```

随后完成本次任务时调用 `motive__task_finish`:

```json
{
    "summary": "已保存响应状态与服务器标识; 未取得响应正文, 尚不能判断对象归属校验.",
    "remaining": ["结合请求身份, 对象归属与完整响应正文继续验证"]
}
```

## 资产与路径

组织的既有主机与服务资产已在 Ocellus 库中维护, 开始前按需用 `ocellus__organization_get`, `ocellus__host_list`, `ocellus__asset_search`, `ocellus__host_get`, `ocellus__asset_get`, `ocellus__path_search`, `ocellus__path_get` 核对已有基线.

调查中新发现且尚未在组织名下的域名与 IP, 用 `ocellus__host_register` 补充登记; 亲自确认的服务用 `ocellus__asset_upsert` 记录; 登录, 管理, API, 查询, 上传下载等有调查价值的路径, 用 `ocellus__path_create` 保存功能, 参数和已有观察. 通过 `asset_refs` 关联记录涉及的主机与资产, 任务涉及的主机或资产可用 `motive__asset_link` 补充关联.
