---
name: expkit
description: Expkit 容器化 PoC/EXP 规则的检索, 规格查阅, 同步执行与通用漏洞规则录入指南.
---

## 检索与执行

1. **检索适用规则**: 查看 `ocellus__asset_get` 返回的 `matched_expkit_rules`, 或调 `ocellus__expkit_search` 按 `asset` (自动按资产指纹匹配), `query`, `scheme`, `category`, `severity` 查找已安装规则.
2. **查阅规格**: 执行前调用 `ocellus__expkit_info(id=...)` 确认规则的 `target.schemes`, 环境变量 (`env`), 载荷结构 (`payload.schema`), 外带端口 (`ports`) 与默认 `timeout`.
3. **运行规则 (`ocellus__expkit_run`)**:
    - `target` 传入带主机名的完整 URL, 与规则声明的 `target.schemes` 对应.
    - 需要认证资源或运行配置时直接通过 `env` 传入规则声明的环境变量名与对应值 (已有资源的口令可用 `ocellus__resource_get` 读取).
    - 文本或 JSON 载荷传 `payload`, 文件或二进制载荷传 `payload_file` (工作空间文件路径, 挂载至容器 `/payload`).
4. **消费结果**:
    - 退出码 `0` (`vulnerable`): 整理 stdout/stderr 实测证据写入 Knowledge 与 Finding (关联 `expkit_rule_id`), 并沿突破口继续推进下游权限与数据.
    - 退出码 `2` (`not_vulnerable`) 或其他非零 (`error`): 结合现场版本, 路径与认证前提继续手动排查或调整参数验证.

## 沉淀通用规则 (`ocellus__expkit_intake_create`)

- 规划者 (`cp-planner`) 在调查确认了通用产品, 开源组件, 中间件或协议层可复用漏洞后, 先用 `ocellus__expkit_search` 查重, 再创建录入交由审阅与编写入库.
- 填写规范的 `expkit_rule_id` (小写字母数字连字符, 如 `cve-2026-1234`), `title`, `vulnerability` (受影响产品/版本, 漏洞机制与判定标准), 并补齐 `fingerprint_hint` (布尔资产 DSL), 通用化的 `reproduction_md` (请求/响应特征与复现步骤, 以占位地址与通用样例表述), `target_hint`, `finding_id` 与 `asset_refs`.
- 执行者在验证过程中把清晰的漏洞机制, 复现步骤与触发条件完整写入 Knowledge 与 Finding, 便于 planner 提炼录入; `cp-writer` 成稿时核对并保留关联的 `expkit_rule_id`.
