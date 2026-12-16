---
name: fingerprint
description: 资产指纹布尔 DSL 规则的检索, 表达式编写与通用产品指纹录入指南.
---

## 检索与核对

- 使用 `ocellus__fingerprint_search` 按 `name` 或 `category` 查阅已有指纹规则的命名, 分类与布尔 DSL 表达式, 用于核对资产识别依据或录入前查重.

## 布尔资产 DSL 写法

- 对象命名空间: `host.*`, `service.*`, `http.*` (`http.header`, `http.body.title`, `http.body.content`, `http.status`), `tls.*`, `cert.*`, `asset.*`.
- 逻辑组合: 使用 `&&`, `||`, `!` 与括号组合多个高区分度特征 (例如专有响应头 + `<title>` 或特征静态资源路径), 提升跨目标识别准确度.

## 沉淀通用指纹 (`ocellus__fingerprint_intake_upsert`)

- 规划者 (`cp-planner`) 在调查识别出通用产品, 中间件, 框架, CMS, 协议或常见开源应用且现有指纹库尚未覆盖时, 先用 `ocellus__fingerprint_search` 参考已有命名与分类 (`protocol`, `service`, `server`, `database`, `network`, `middleware`, `framework`, `cms`, `devops`, `app`, `other`), 再创建指纹录入.
- 填写 `name` (1-64 字符清晰技术名, 如 `Apache Tomcat`), `category`, `rationale` (组件特点及与已有规则的区分点), 通用化的 `evidence_md` (HTTP 响应头, HTML `<title>`/正文片段, 协议 Banner 或 TLS 证书属性), 建议的 `dsl_hint` 与 `asset_refs`.
- 执行者在测绘与探测时把识别组件所依据的响应头, 页面标题, 协议 Banner 或证书特征记录进 Knowledge, 方便 planner 汇总提炼录入.
