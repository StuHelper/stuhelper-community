---
type: guide
status: Accepted
updated: 2026-12-06
---

# 工程约定

更新日期：2026-12-06。

遵循 [主工作区工程约定](https://github.com/StuHelper/stuhelper/blob/develop/AGENTS.md)。本仓库统一承接 StuHelper 公开社交模块，涵盖校园墙（`posts/`）与站内实时群聊（`chat/`），各自维持清晰的子域边界与独立持久化模型。

所有业务校验、输入边界检查、内容状态流转和 SQL 均在本仓库完成，宿主 `stuhelper-backend` 仅负责注入身份、资格、审核与媒体端口并挂载路由，不在宿主中新增厚重胶水层。

后续进入业务开发前，先在 `contracts/` 下定义 OpenAPI 与实时消息协议，再生成服务端与 TypeScript SDK 类型。开发与测试使用合成账号与内容。
