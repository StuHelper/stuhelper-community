# 工程约定

更新日期：2026-12-09。

遵循 [StuHelper 根仓工程约定](https://github.com/StuHelper/stuhelper/blob/develop/AGENTS.md)。本仓库统一承接 StuHelper 公开社交模块，涵盖校园墙（`posts/`）与站内实时群聊（`chat/`），两个子域保持独立代码边界与独立 PostgreSQL 18 schema。

## 专属边界与约束

- 子域内部按 `httpapi/ → 子域包 Service → postgres/` 单向分层；数据访问采用 `pgx/v5` + `sqlc` 与标准迁移工具；校园墙与群聊共享本仓运行账号与连接池（审计与清理走独立维护账号）。
- 所有业务校验、发帖/消息频控、内容状态流转、审核联动与持久化均在本仓完成；`stuhelper-backend` 仅注入身份、资格、审核与媒体端口并挂载路由。
- 帖子/评论上限、图片配额、频控与保留期纳入动态配置中心；常规受保护读接口在实时鉴权后支持 `private, no-cache` + 强 `ETag` 协商。
- 业务开发先在 `contracts/` 定义 OpenAPI 与实时消息协议，再生成 `oapi-codegen v2` Strict Server 并同步 `@stuhelper/sdk`。

## 本地验证

- 正式检查设置 `GOWORK=off`；使用合成账号与内容运行隔离 PostgreSQL 检查，并在各子域 `module.yaml` 的 `scenario_tests` 登记真实测试函数名。
