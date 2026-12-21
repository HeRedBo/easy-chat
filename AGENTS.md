# AGENTS.md — easy-chat 项目协作约定

## 项目概览
EasyChat 是基于 go-zero 的分布式 IM 系统（Go 1.25.0，module `github.com/HeRedBo/easy-chat`，go-zero v1.10.1）：gRPC 负责服务间调用，WebSocket 维护长连接，Kafka 处理异步消息，MySQL / Redis / MongoDB 存储数据，etcd 做服务注册，Jaeger / OpenTelemetry 做链路追踪。

## 目录结构
| 路径 | 作用 |
|------|------|
| `apps/user/{api,rpc}` | 用户服务：HTTP 接口（注册/登录/详情）+ gRPC 服务 |
| `apps/social/{api,rpc}` | 社交服务：好友、群组等关系管理 |
| `apps/im/{api,rpc,ws}` | IM 服务：HTTP 接口、gRPC 服务、WebSocket 网关与消息收发 |
| `apps/task/mq` | 异步任务：Kafka 消息消费 |
| `pkg/` | 公共组件：bitmap、constants、ctxdata、interceptor、xerr、respx、wuid 等 |
| `deploy/` | Dockerfile、make 构建脚本、部署脚本、SQL |
| `scripts/` | 本地启动脚本（air 热加载，按服务/模块拆分） |
| `docs/` | 架构与专题设计文档 |

## 常用命令
- 编译全部包：`go build ./...`
- 单元测试：`go test ./...`；涉及并发时 `go test -race ./...`
- 静态检查：`go vet ./...`
- 格式化：`gofmt -w .`
- 构建镜像：`make -f deploy/make/build.mk build SVR=user MOD=rpc ENV=dev`（先 `info` 可看端口与产物；SVR=user|im|social|task，MOD=rpc|api|mq|ws，ENV=dev|test|prv|prod）
- 旧版单服务脚本：`make -f deploy/make/user-api.mk build-test`、`make -f deploy/make/user-rpc.mk build-test`

## 编码规范红线
1. 分层职责：handler 只做参数解析与响应封装，业务逻辑放 logic；RPC、DB、Redis 等依赖统一经 `svcCtx` 获取，不跨层直接操作。
2. 错误不吞：返回前用 `fmt.Errorf("...: %w", err)` 或 `errors.Wrapf(xerr.NewXxxErr(), "...")` 包装；确需忽略的错误显式 `_ =` 并注明原因。
3. 注释：导出的类型、函数、方法必须有注释，说明用途；新增业务逻辑补充「做什么、为什么」。
4. 命名：包名小写单词、不用下划线；缩写保持一致（`ID`、`URL`、`RPC`）；不用无意义单字母变量（循环下标除外）。
5. context：第一个参数为 `context.Context` 时命名 `ctx` 并向下传递；已有 `ctx` 时不用 `context.Background()` 顶替。
6. 资源释放：查询结果、响应体、文件句柄、锁等用完即关；`defer` 写在错误判断之后。
7. 性能习惯：循环内拼接字符串用 `strings.Builder`（或 `strings.Join`），不在循环里重复查库或重复创建客户端。
8. 范围与安全：不提交密钥、token 与本地配置；不改 `*_gen.go`、`*.pb.go` 等生成代码（改源文件重新生成）；不顺手重构无关代码。

## AI 协作约定
- 改完 Go 代码必须依次执行 `gofmt -w .`、`go vet ./...`、`go test ./...`，并在回复中贴出实际输出。
- 规范自查用 `code-style` skill；写或改单元测试用 `unit-test` skill。
- 小步改动：一次只解决当前任务，改完用 `git diff` 确认改动范围。
- 完成定义：相关测试通过并贴出命令输出；有失败如实说明，不跳过、不伪造结果。
