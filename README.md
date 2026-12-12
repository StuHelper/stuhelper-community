---
type: overview
status: Draft
updated: 2026-12-12
---

# stuhelper-community

StuHelper 公开社交模块仓库，包含校园墙（`posts/`）与站内实时群聊（`chat/`）两个独立子域。

## 校园墙读取

每次读取都先校验当前用户的学校范围。帖子、评论和博雅材料按页读取本地状态，释放社区数据库连接后批量查询关联目标、图片引用和署名。关联目标不可见时，普通列表只显示不可用提示，搜索结果隐藏该项。条件请求命中强 `ETag` 时返回 `304`，错误和写操作使用 `no-store`。

客户端根据 `author.anonymous` 显示本地化匿名文案。匿名条目的 `display_name` 和 `display_id` 使用同一个仅对应此条内容的标识。已注销的署名保留随机昵称，两种情况均跳过资料查询。

## 博雅课程同步

`posts.NewBoyaSynchronizer` 接收按学校编号索引的 HTTPS 图片源站。同步器只使用当前学校的配置补全以 `/` 开头的图片路径。例如，`school-a` 配置 `https://images.example.org` 时，`/course.png` 保存为 `https://images.example.org/course.png`。未配置的学校只保留合法的绝对图片地址。

## 目录结构

- `community.go` / `ports.go`：模块入口、宿主依赖接口声明与生命周期装配。
- `posts/`：校园墙动态、分区、评论、点赞、引用卡片（课程/教师/资料）与匿名展示规则。
- `chat/`：站内群聊房间、成员准入、消息持久化、游标补拉与 WebSocket 实时分发。
- `httpapi/`：校园墙 HTTP 接口、条件缓存与统一错误响应。
- `posts/postgres/` 和 `chat/postgres/`：各子域独占的 PostgreSQL 18 schema、标准迁移脚本、审计记录与 Outbox 事件接入。

## 本地检查

```bash
make setup
make check
```
