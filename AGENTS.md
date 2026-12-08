# 工程约定

更新日期：2026-12-09。

遵循 [StuHelper 根仓工程约定](https://github.com/StuHelper/stuhelper/blob/develop/AGENTS.md)。本仓库包含 StuHelper 公开社交模块的两个业务子域：校园墙（`posts/`）与站内实时群聊（`chat/`），两个子域保持独立代码边界与独立 PostgreSQL 18 schema。

## 职责与技术约束

- 各子域内部按 `httpapi/ → 子域包 Service → postgres/` 单向调用；数据访问使用 `pgx/v5` + `sqlc` 与统一迁移工具；校园墙与群聊共用本仓数据库运行账号与连接池（审计和清理使用独立维护账号）。
- 业务校验、发帖与消息频控、状态流转、审核联动和数据持久化均在本仓内完成；`stuhelper-backend` 只负责注入身份、资格、审核与媒体接口并挂载路由。
- 帖子与评论字数上限、图片配额、发送频控和保留时长均注册到后台配置中心；常规受保护读接口在实时鉴权后返回 `private, no-cache` 与强 `ETag`。
- 开发接口前先在 `contracts/` 定义 OpenAPI 与实时消息协议，再生成 `oapi-codegen v2` Strict Server 代码并同步更新 `@stuhelper/sdk`。

## 本地验证

- 正式检查设置 `GOWORK=off`；使用合成账号与内容运行隔离 PostgreSQL 检查，并在各子域 `module.yaml` 的 `scenario_tests` 登记真实测试函数名。
