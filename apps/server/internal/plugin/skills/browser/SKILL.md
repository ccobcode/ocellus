---
name: browser
description: Ocellus 受管浏览器服务的操作指南, 涵盖会话管理, 实时 Playwright JS 操控, 多标签切换与登录态跨工具导出.
---

## 会话管理

- `ocellus__browser_list`: 查看当前组织的浏览器会话列表, 状态 (`active`, `hibernated`, `closed`) 与已持有 Cookie 名称 (`cookie_names`).
- `ocellus__browser_open`: 创建或按 `name` 幂等复用当前组织的受管浏览器会话; 可配置 `origin`, `ttl_sec` (`30-1800`, 默认 `300`), `restore_from` (从同组织既有会话克隆状态) 以及 `context_options` (`viewport: { width, height }`, `user_agent`, `locale`, `timezone_id`).
- `ocellus__browser_hibernate` / `ocellus__browser_close`: 需要保留登录态留待后续自动唤醒时执行休眠; 一次性会话用完直接关闭.

## 实时 Playwright 操控 (`ocellus__browser_eval`)

以异步 JS 函数体直接操控浏览器, 注入 `(page, context, session, files, console)`:

- **页面与交互**: 直接使用 Playwright API 完成导航 (`page.goto`), 定位与填表 (`page.locator`, `page.fill`, `page.click`), 拖拽与滑块 (`page.mouse.move/down/up`), 键盘输入 (`page.keyboard`), 视口调整 (`page.setViewportSize`), 页面脚本 (`page.evaluate`), 多标签与请求拦截 (`context.newPage`, `context.route`, `context.request`).
- **`session` 助手**:
    - `session.tabs()` / `session.usePage(p)`: 查看并切换活动标签页.
    - `session.recreate(options)`: 保留现有 Cookie, 原地按新 `viewport`, `user_agent`, `locale`, `timezone_id` 重建上下文.
    - `session.network(filter?)` / `session.consoleLogs(filter?)`: 读取近期网络响应记录与控制台输出.
    - `session.save(bufOrStr)`: 配合入参 `save_to` 把截图, 响应体或文本保存至工作空间.
- **文件上传**: 传入 `files: { key: "<工作空间路径>" }` 后自动注入 `files[key] = { name, mimeType, buffer }`, 可直接交给 `locator.setInputFiles(files.key)`.
- **编排技巧**: 将连贯的多步探测与表单交互合并在单次 `eval` 中执行, 返回精简结构化 JSON (URL, 状态码, 关键 DOM 与接口数据) 以减少往返轮次; 需要人工协助完成验证码或 MFA 时保持会话活跃, 待操作员在控制台接管完成后直接续跑.

## 跨工具复用状态 (`ocellus__browser_export`)

- 传入 `browser_session_id` 与 `target_path`, 将当前会话 Cookie 导出为工作空间 Netscape Cookie 文件, 供 `curl`, `ffuf`, `nuclei`, `sqlmap` 等命令行工具复用.
