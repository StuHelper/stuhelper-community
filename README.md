---
type: overview
status: Draft
updated: 2026-12-09
---

# stuhelper-community

StuHelper 公开社交模块仓库，包含校园墙（`posts/`）与站内实时群聊（`chat/`）两个独立子域。

## 仓库状态

当前为框架骨架阶段（`0.0.1`），尚未实现具体业务逻辑。规划、协议设计与分阶段任务登记在本仓库 GitHub Issues 中。

## 规划目录结构

- `community.go` / `ports.go`：模块入口、宿主依赖接口声明与生命周期装配。
- `posts/`：校园墙动态、分区、评论、点赞、引用卡片（课程/教师/资料）与匿名展示规则。
- `chat/`：站内群聊房间、成员准入、消息持久化、游标补拉与 WebSocket 实时分发。
- `httpapi/`：HTTP REST 与 WebSocket 升级处理器（先维护 OpenAPI 契约再生成服务端代码）。
- `postgres/`：各子域独占的 PostgreSQL 18 schema、标准迁移脚本、审计记录与 Outbox 事件接入。

## 本地检查

```bash
make setup
make check
```
