# im/ws 广播推送设计：Kafka 单 topic + 每节点独立 consumer group

> **状态：目标设计，代码尚未改造。**
> 本文描述"改完之后应该长什么样"。文中出现的 `mq.MsgPush`、`msgPush` topic、`MsgPush` 配置段，当前仓库里都还不存在；反过来，文中引用的现有函数、结构体、配置字段均已对照代码核对过，可直接按名索引。
>
> **取代关系：** 本文取代 [multi-server-deployment-design.md](./multi-server-deployment-design.md) 第 5 章（5.2 Redis Pub/Sub、5.3 Kafka 按节点 topic、5.4 gRPC 直连、5.5 多 WsClient）的选型结论，以及 5.9 的演进路线。旧文档保留作为历史记录，不再按其路线演进。
>
> **一句话理由：** 不维护 uid→节点路由表，就不存在 TTL、脏数据、节点下线清理这一整套问题。

## 1. 一页速览

### 1.1 方案名

**Kafka 单 topic 广播消费 + 每 ws 节点独立 consumer group + 本地过滤。**

- 新增一个 Kafka topic：`msgPush`（只装"要推给谁"的指令，不装连接细节）。
- task/mq 处理完业务（落库、更新会话）后，把推送指令写进 `msgPush`，**不再直连任何 ws 地址**。
- 每个 im/ws 进程用**自己的** consumer group 读 `msgPush` —— consumer group（Kafka 的"消费组"概念，同组内的成员会瓜分分区，不同组之间互不影响，LinkedIn 发明 Kafka 时就有）不同，意味着每个节点都能拿到**全量消息**，谁也不需要抢。
- 节点拿到消息后只查本进程内存里的连接表 `userToConn`：本机有这个 uid 就写帧，没有就**静默丢弃**。

### 1.2 解决什么 / 不解决什么

| | 内容 |
|---|---|
| **要解决** | 1. im/ws 能水平扩容：起第二个节点不需要改任何代码<br>2. task/mq 与 ws 解耦：不再持有"某一个 ws"的长连接，ws 重启不再影响 task/mq<br>3. 推送出口不再硬编码地址：`Ws.Host: 127.0.0.1:8093` 这种配置随之作废 |
| **明确不解决** | 1. APISIX 静态 upstream 的自动化（加节点仍要手工改网关）<br>2. ws 重启导致的连接中断（客户端需自己重连）<br>3. 在线状态的全局查询（"这个用户在线吗、在哪个节点"仍然查不到）<br>4. 比 at-least-once 更强的可靠性（不保证不重、不保证不丢） |

### 1.3 与旧文档的关系

旧文档 5.x 结论**全部不采用**：多 WsClient（要为每个节点维持一条长连接）、Kafka 按节点 topic（要动态建 topic 并维护节点↔topic 映射）、gRPC 直连（要维护节点地址表）、Redis Pub/Sub（引入新中间件且丢持久化）。这四条的共同前提都是**必须先知道"用户在哪个节点"**，也就是必须先有一张路由表。本方案把这个问题绕过去了：不查路由表，让所有节点都收到，各查各的内存。

## 2. 现状与问题

### 2.1 现有链路

```
 客户端A --chat 帧--> APISIX --转发--> im-ws(单节点) --produce--> Kafka(msgChatTransfer)
                                                                        |
                                                  task/mq <--consume ---+
                                                     |
                                                     |  落库 MongoDB / 更新 conversation
                                                     v
                        im-ws <-- WsClient 直连 127.0.0.1:8093 -- "push" 帧（反向连接）
                          |
                          +--> push.Push -> srv.GetConn(recvId) -> 命中写帧 / 未命中丢弃
```

关键点：**task/mq 是"反过来连 ws"的**。它在 `NewServiceContext` 里用 `websocket.NewClient(c.Ws.Host, ...)` 主动拨一条 WebSocket 到 im/ws，然后以 `Method: "push"` 的身份给 ws 发指令。所以链路上有两个方向相反的连接。

### 2.2 三个已存在的限制

| # | 限制 | 代码证据（只到文件） |
|---|---|---|
| 1 | task/mq 的 ws 地址是配置写死的**单节点**，`NewClient` 拨号失败直接 panic，所以 task/mq 与 im/ws 有启动顺序耦合 | `apps/task/mq/etc/task.yaml`（`Ws: Host: 127.0.0.1:8093`）<br>`apps/task/mq/internal/config/config.go`（`Ws struct{ Host string }`）<br>`apps/task/mq/internal/svc/servicecontext.go`（`websocket.NewClient`）<br>`apps/im/ws/websocket/client.go`（dial 失败 `panic`） |
| 2 | im/ws 的 push 只查**本进程内存连接表**，跨节点消息被当成"目标离线"静默丢弃 | `apps/im/ws/internal/handler/push/push.go`（`srv.GetConn(recvId)` 为 nil 直接 `return nil`，注释 `todo: 目标离线`）<br>`apps/im/ws/websocket/server.go`（`userToConn` 进程内 map） |
| 3 | task/mq 两个业务 topic **共用一个 group id** = `kafka`，起多副本会瓜分分区；而每个副本又各自推自己那条硬编码地址，所以现在**不能**水平扩容 | `apps/task/mq/etc/task.yaml`（`MsgChatTransfer.Group` 与 `MsgReadTransfer.Group` 都是 `kafka`） |

> 补充事实：`kq`（go-queue v1.2.2）每个进程只创建 **1 个** `kafka.Reader`（`Conns` 默认 1；`Consumers` 只是同一个 Reader 上的并发 `FetchMessage` 协程数），所以**一个进程 = 一个 consumer group 成员**。这条事实正好是广播方案成立的基础。

## 3. 目标架构

### 3.1 分层

```
                +--------------------------------------------+
                | APISIX：静态 upstream，节点列表人工维护    |
                +----------------------+---------------------+
         +-----------------------------+-----------------------------+
         |                             |                             |
 +----------------+            +----------------+            +----------------+
 | im-ws :8093    |            | im-ws :8095    |            | im-ws :8097    |
 | userToConn     |            | userToConn     |            | userToConn     |
 | 只投本机连接   |            | 只投本机连接   |            | 只投本机连接   |
 +----------------+            +----------------+            +----------------+
         |                             |                             |
         +-----------------------------+-----------------------------+
                                       |  各自独立 consumer group：互不抢分区，人人全量（广播）
                    +------------------+-----------------+
                    |   Kafka  msgPush                   |
                    |   8 分区，key=ConversationId       |
                    +------------------------------------+
                                       |
                    +------------------+-----------------+
                    |   task/mq（可多副本）              |
                    |   落库 + 生产推送指令 msgPush      |
                    +------------------------------------+
                                       |
         +-----------------------------+-----------------------------+
         |                             |                             |
 +--------------+              +--------------+              +--------------+
 | im/rpc       |              | MongoDB      |              | Redis        |
 | 会话/历史    |              | chat_log     |              | 缓存/令牌    |
 +--------------+              +--------------+              +--------------+
```

一句话分工：**连接层只管连接和写帧，业务层只管业务，中间用 Kafka 当传送带**。

### 3.2 能力底座对照（GatewayWorker → 本方案）

| GatewayWorker 的四个底座 | 本方案的对应物 |
|---|---|
| 进程间**扇出通道**（Gateway 之间转发） | Kafka `msgPush` + **每节点独立 consumer group**（= 广播） |
| 各 Gateway 的**本地分片表**（uid→连接） | `websocket.Server.userToConn`，对外 `GetConn` / `GetCons` / `SendByUserId` |
| **业务与连接分离**（BusinessWorker 不碰 socket） | 业务全在 task/mq，连接层只做 `Deliver` |
| Register **只存地址、不存业务** | 本方案**连地址表都不需要**（没有路由表，就没有一致性问题） |

### 3.3 为什么"广播"在这里不是浪费

先算真实成本。设消息速率 R（条/秒）、消息体 B（字节）、节点数 N：

| 成本项 | 公式 | 举例：R=1000, B=1KB, N=10 |
|---|---|---|
| Kafka 出口流量 | R × N × B | 10 MB/s（每个节点各读一份） |
| 每节点查表次数 | R × M（M=群成员数） | 一条 500 人群消息 × 1000 条/秒 = 50 万次 map 查找/秒/节点 |
| 实际写 socket 次数 | 只对命中本机的连接写 | 与节点数无关，总量不变 |

再算省下的东西：定向推送需要一张 uid→节点 路由表，它至少带来四件事——写放大（每次连接/断开都要写）、TTL 过期策略、进程崩溃后的脏数据清理、节点上下线时的全表迁移。**广播用 N 倍流量换掉了这四件事。**在 N ≤ 10、推送不是带宽瓶颈的 IM 场景里，这笔买卖划算；N 再大就要另议（见 4.6）。

### 3.4 为什么不用 Redis 路由表 / 什么时候才需要

Redis 路由表 = 在 Redis 里存一张「uid → 节点地址」的映射（这个人在哪台机器上），推送时先查表、只发那一个节点。听着比广播省，但它是一份**有状态的共享数据**，得一直养。

**① 采用路由表就必须长期维护的六件事**

| # | 要维护的事 | 不做会怎样 |
|---|---|---|
| 1 | 连接建立时写入 | 用户明明在线，表里却没有 → 推送直接落空 |
| 2 | 连接断开时删除 | 表里留着幽灵记录 → 一直往已关掉的连接推 |
| 3 | 同一用户重连到新节点时覆盖 | 覆盖漏了 → 永远推错节点，而且不报错 |
| 4 | 进程被 kill、来不及删时的残留清理 | 崩一次脏一条，只能靠 TTL 兜底 |
| 5 | 节点下线时批量清理该节点全部 uid | 下线节点的 uid 全都"看起来在线"，定向推送全打空 |
| 6 | 并发保护：旧连接退出不能删掉新连接的路由 | 与 `apps/im/ws/websocket/server.go` 的 `addConn` 修过的那个竞态同源（那里是先摘旧表项、再关旧连接）；换成 Redis 后问题跨进程，更难查 |

**② 状态的生命周期 = 连接的生命周期**

```
内存表 userToConn：连接在，表项在；进程崩，表项跟着一起没 —— 天然自愈，零清理代码
Redis 路由表    ：连接没了，key 还在 —— 必须靠 TTL / 心跳续期 / 定时清理 去模拟"一起消失"
```

进程崩溃时，内存里的「谁在我这儿」随进程一起消失，不存在"表说在、实际不在"。Redis 里的记录不会消失，要让一份外置数据表现得像跟着连接走，只能靠 TTL（给 key 设过期时间）、心跳（连接定期续期）、清理任务（定时扫残留）三件套。任何一环出错——TTL 设太长、心跳卡住、清理没跑——就产生"标记在线、实际已下线"的脏路由，而且**它不报错**，只在用户说"我收不到消息"时才暴露。

**③ 可靠性对比**

| 维度 | 本方案（广播 + 本地过滤） | Redis 路由表 + 定向投递 |
|---|---|---|
| 会不会丢 | 不会（节点长期离线、超出保留期才会） | 路由不准就静默丢 |
| 会不会误投 | 不会（只推给本机真实连接） | 会（脏路由发给已断开的连接） |
| 会不会重复 | 会（at-least-once，见 4.5） | 一样会，切换路由时更多 |
| 同会话顺序 | 靠分区 key 保 Kafka 内有序 | 多一次查表跳转，更难保证 |
| 单节点故障 | 该节点用户重连即可，其他节点无感 | 该节点路由要清理，否则持续误投 |
| 能否发现出问题 | 能（本地有没有连接一查就知道，没有中间态） | 难（表和事实不一致时没有任何信号） |
| Redis 挂了的影响 | 无（推送链路不依赖 Redis） | 推送整体不可用 |

结论：**"不丢、不误投、能自愈"三件事本方案更强；"全局查询、定向操作"两件事路由表方案更强。** 当前需求只需要前者。

**④ 什么时候才真的有理由引入路由表**

| 触发条件 | 为什么广播做不到 |
|---|---|
| 要查「某用户是否在线 / 在线总数」 | 没有任何节点知道全局答案，在线数只能各节点各数各的 |
| 管理端要定向操作（踢人下线） | 不知道该让哪个节点去关这条连接；只能广播"踢人指令"让所有节点自查，成本随节点数涨 |
| 节点数超过 10 个左右、广播放大明显 | 出口流量按 R × N × B 线性涨（见 3.3） |
| 要做定向推送 / 单聊免广播 | "只发给 B 所在的那一个节点"的前提，就是先知道 B 在哪 |

**这四个条件成立之前不引入。** 一旦引入，就要连带接受 ① 的六项维护成本——不是加一个 Redis key，是接手一份有状态数据的整个生命周期。

## 4. 核心设计

### 4.1 topic 设计

| 项 | 取值 | 说明 |
|---|---|---|
| 名称 | `msgPush` | 与 `msgChatTransfer` / `msgReadTransfer` 平级，不做按节点区分 |
| 分区数 | 8（与现有 topic 一致，**以 broker 实际值为准**） | `scripts/check-kafka-topics.sh` 用的是 `PARTITIONS=8`，但该脚本目前只处理两个业务 topic，`msgPush` 需手工创建；broker 若开了 `auto.create.topics.enable`，分区数由 broker 默认值决定 —— **待实施时确认** |
| 分区 key | `ConversationId` | 同一会话进同一分区，只保证**进入 Kafka 的顺序**；消费端多协程并发处理，投递到客户端不保证严格顺序（见第 8 章「顺序错乱」）；与 `mqclient` 现有 `PushWithKey(ctx, msg.ConversationId, body)` 的做法一致 |
| 保留时长 | 建议 1 小时（3600s） | 决定"节点宕机后最多能补回多久的推送"；推送本身不保证不丢，不必留太长 |

### 4.2 消息体

**不要**把 `websocket.Message`（帧信封：`FrameType` / `Method` / `FormId` / `Data`）塞进 Kafka。帧是连接层概念，换个协议就要改 Kafka 契约。Kafka 里只放"业务上要推什么"。

字段与现有 `ws.Push` 一一对应（`ws.Push` 是 mapstructure 标签，Kafka 体用 json 标签）：

| JSON 字段 | 类型 | 作用 | 备注 |
|---|---|---|---|
| `conversation_id` | string | 会话 ID，兼作分区 key | 私聊是双 uid 拼接（`wuid.CombineId`），群聊是群 ID |
| `chat_type` | int | 1=群聊、2=私聊（`constants.ChatType`） | 消费端据此走 single / group 分支 |
| `send_id` | string | 发送者 uid | 群聊合并推送前会被清空（`MsgReadTransfer` 里 `push.SendId = ""`），私聊保留 |
| `recv_id` | string | 私聊接收者 | 群聊为空；`push.single` 用的就是它 |
| `recv_ids` | []string | 群聊目标成员（已剔除发送者） | task/mq 的 `group()` 已经查好 `social.rpc` 并填进去 |
| `m_type` | int | 消息内容类型（当前只有文本 0） | 对应 `ws.Push.MType` |
| `msg_id` | string | MongoDB `chat_log` 的 `_id`（`bson.ObjectID.Hex()`） | 客户端去重依据 |
| `msg_kind` | int | 0=聊天、1=已读回执、2=撤回、3=系统 | **取代需求里的 `isAck` 布尔**，原因见下 |
| `content_type` | int | 0=聊天内容、1=已读通知（`constants.ContentType`） | 与 `ws.Push.ContentType` 对齐 |
| `content` | string | 文本内容 | 已读回执为空 |
| `send_time` | int64 | 纳秒时间戳 | im/ws 生产 `mq.MsgChatTransfer` 时填的 |
| `read_records` | map[string]string | 群已读位图：msgId → base64 位图 | 仅已读回执携带；单聊位图恒为 `[]byte{1}` |

> 为什么不用 `isAck` 布尔：`MsgReadTransfer` 的推送出口**也走同一个 `Transfer`**（`ContentType: constants.ContentMakeRead`、`MsgKind: constants.MsgKindReadAck`、携带 `ReadRecords`）。只发聊天消息、不发已读回执，跨节点时 B 就收不到 A 的已读。所以契约必须是"能表达多种推送内容"的，用一个 `msg_kind` 枚举比一个布尔更贴现有代码，也不额外增加概念。

> **已读回执的真实字段（改造前既有行为，本次原样保留）：** 已读回执**没有 `msg_id`、没有 `send_time`**（两项都是零值）；群已读合并后 `send_id` 会被清空、`recv_ids` 会包含本人。这不是新引入的缺陷，只说明消费端别假设 `msg_id` 一定非空——按 `msg_id` 去重时必须跳过空值，否则所有已读回执会被判成「同一条」。

### 4.3 consumer group 派生规则

```
group = "im-ws-push-" + hostname + "-" + port        // 例：im-ws-push-macbook-8093
```

| 问题 | 答案 |
|---|---|
| 为什么不能用固定 group | 同 group 的成员会**瓜分** 8 个分区，一个分区同一时刻只给一个成员 —— 消息只会到 1 个节点，跨节点推送回到原点；而且成员增减会导致分区漂移，行为不可预测 |
| 为什么不用配置项 | 端口已经在 `ListenOn` 里，主机名 `os.Hostname()` 现成可取，拼一下即可；多一个配置项就多一个"配置错了但没人发现"的坑 |
| 同一台机两个节点怎么区分 | 端口不同 → group 不同，天然区分 |
| 容器里 hostname 变了怎么办 | 等于换了个新 group（无历史位点）→ 因为 offset 是 `last`，只收新消息、不回放，代价仅是停机窗口内的推送不补（本来就靠拉取接口补） |
| 会不会撑爆 Kafka | 每个节点一个 group，group 数 = 节点数，Kafka 对此无压力 |

### 4.4 offset 策略

**必须 `last`。**

`offset`（消费位点，Kafka 记录"这个 group 读到第几条"的游标）只在 group **没有历史提交位点**时才由 `StartOffset` 决定。新节点 = 新 group = 没位点，于是：

| 取值 | 新节点上线时发生什么 |
|---|---|
| `first`（现有 task.yaml 就是 first） | 从保留期开头全量重放 → 每个新节点上线都会给客户端灌一遍历史推送，等于自造一次推送风暴 |
| `last` ✅ | 从最新开始，只收上线之后的消息 |

> 注意：`apps/task/mq/etc/task.yaml` 里 `MsgChatTransfer.Offset` 和 `MsgReadTransfer.Offset` 都是 `first`。那是业务落库 topic（重放只是重复落库，尚可接受），**`msgPush` 不能照抄**。

> **同节点重启 ≠ 新 group：** `last` 只对**新建 group** 生效。同一个 `hostname:port` 重启后沿用原 group 与已提交位点，从上次提交处继续读，**停机窗口内积压在 topic 里的推送会被回放**（正是想要的补偿；重不重由客户端按 `msgId` 去重）。只有换 hostname / 端口才等价于新节点、只收新消息。

### 4.5 投递语义

名义上是 **at-least-once**（至少一次，Kafka 消费位点的通用语义）。重复的三个来源：

| 来源 | 会发生吗 | 处置 |
|---|---|---|
| 节点崩溃/重启后重读未提交位点 | 会 | 客户端按 `msgId` 去重；服务端不做去重表（不引入新组件） |
| 消费 handler 返回 error 后重投 | **默认不会** | `kq.KqConf.ForceCommit` 默认 `true`：handler 返回 error 也照常 commit。所以消费端不要指望"返回 error 会重试"，推送失败就记日志 |
| 上游重投（`msgChatTransfer` 本身重复） | 可能 | 同上，按 `msgId` 去重 |

结论：**能保证"不静默丢在不该丢的地方"，但不保证不重、不保证不丢。**推送失败时消息已经落在 MongoDB，客户端下次拉取仍能看到——这是与现状一致的降级口径。顺带提醒：`msgChatTransfer.go` / `msgReadTransfer.go` 里"返回 error，消息会重新消费"的注释，在 `ForceCommit` 默认 `true` 的情况下不成立，别据此设计重试。

### 4.6 群聊放大

一条群消息写进 `msgPush` 后，N 个节点各读一次，每次都要遍历 `recv_ids` 做 N×M 次 map 查找（M=群成员数），但只有命中本机的才真正写 socket。

| 节点数 | 判定 |
|---|---|
| ≤ 10 | 可接受，查表是微秒级内存操作，不构成瓶颈 |
| > 10 | 再考虑"按 uid 定向投递"（就需要引入路由表，回到旧文档那套问题），或对超大群做成员分片 |

### 4.7 失败场景

| 场景 | 会发生什么 | 要不要处理 |
|---|---|---|
| 某 ws 节点宕机 | 该节点 group 停止消费，位点停在最后提交处；节点上的用户连接全部断开（客户端需重连到别的节点） | 不处理。但如果 APISIX 的静态 upstream 里还留着这个死节点，新连接会被打到死地址 —— 这是网关侧人工操作，本文不解决 |
| Kafka 不可用 | 生产端 `Push` **不报错**（异步批处理，错误只在 pusher 内部打日志）；消息已在 MongoDB，不影响落库。消费端 `FetchMessage` 会自动重连重试 | 不处理，降级可接受 |
| 消费滞后（lag 堆积） | 用户收到消息的延迟从毫秒涨到秒级 | 观察 lag；节点数增加会线性放大总读取量 |
| 新节点上线 | 新 group 无位点 + `offset: last` → 只收新消息 | 符合预期 |
| 消息体格式变更 | 老节点 json 解析失败 → 该条丢弃并记日志 | 字段只加不改；改字段必须整批发布 |

> **生产端是异步的，设计里「生产失败返回错误」这条不成立：** `kq.Pusher` 走 `ChunkExecutor` 批处理（默认 1s flush），`PushWithKey` 只是把消息塞进执行器就返回，**拿不到 Kafka 错误**。后果两条：① Kafka 不可用时 task/mq 不会立刻报错，只在内部打日志；② task/mq 重启会丢掉最多约 1 秒的待发消息。兜底依然是客户端拉取接口。

## 5. 时序

### 5.1 单聊跨节点（A 在 node1，B 在 node2）

```
客户端A    APISIX    im-ws(node1)          Kafka                 task/mq    im-ws(node2)   客户端B
 1 |--chat-->|            |                  |                     |            |            |
   |          |--转发----->|                  |                     |            |            |
 2 |          |            |--produce------->| msgChatTransfer     |            |            |
   |          |            |  key=会话ID      |                     |            |            |
 3 |          |            |                  |--consume---------->|            |            |
 4 |          |            |                  |   落库 chat_log / 更新 conversation|            |
 5 |          |            |                  |<--produce----------| msgPush    |            |
   |          |            |                  |    key=会话ID        |            |            |
 6 |          |            |<--consume-------|                     |            |            |
   |          |            |  group=im-ws-push-node1-8093          |            |            |
 7 |          |            | GetConn(B)=nil → 本地没有 B，正常丢弃（不是错误） |            |
 8 |          |            |                  |---------------------|-----------consume------->|
   |          |            |                  |                     |  group=im-ws-push-node2-8095
 9 |          |            |                  |                     |            | GetConn(B) 命中
10 |          |            |                  |                     |            |--push 帧-->|
```

第 7 步是关键：**node1 拿到消息却不投递，属于正常路径**，日志级别不要打成 error。

### 5.2 群聊（一条消息，两个节点各命中一部分成员）

```
客户端A   im-ws(node1)         Kafka(msgPush)            im-ws(node2)
 1 |--chat-->|                     |                        |
 2 |          |--produce msgChatTransfer(key=群ID)-->        |
 3 |          |                     |<--task/mq 消费后生产 msgPush(key=群ID，recv_ids=全部成员)--
 4 |          |<--consume-----------|                        |
   |          | 遍历 recv_ids：                                |
 5 |          | 命中 B、D → 写帧；C、E 不在本机 → 跳过            |
   |          |                     |---consume------------->|
   |          |                     |  遍历 recv_ids：        |
 6 |          |                     |  命中 C、E → 写帧；B、D → 跳过
```

### 5.3 启动与优雅退出

```
 [启动]
  1. 读配置（etc/local/im.yaml 或 etc/im.yaml），ListenOn 决定端口
  2. svc.NewServiceContext(c)
  3. websocket.NewServer(c.ListenOn, ...)          <- 连接层先就绪
  4. handler.RegisterHandlers(srv, ctx)
  5. 构造 push consumer：
       group  = im-ws-push-{hostname}-{port}
       kq.KqConf{Brokers, Topic:"msgPush", Group, Offset:"last",
                 Conns: 1, Consumers: 8, Processors: 8,
                 MinBytes: 10240, MaxBytes: 10485760, ForceCommit: true}   <- 默认值不会自动注入，见下
  6. go consumer.Start()                            <- 后台拉消息，主线程继续
  7. proc.AddShutdownListener(统一退出函数)
  8. srv.Start()                                    <- 阻塞在 HTTP 服务上

 [退出]（收到 SIGTERM / 退出信号）
  1. consumer.Stop()  关闭 reader，停止拉新消息
  2. 等 consumer.Start() 返回（channel 排空）—— 这时才代表在途的 Consume 都执行完了
  3. srv.Stop()       停止接新连接，关闭存量连接，并等在途推送（已有 5s 上限）
  4. 进程退出
```

> **手写 `kq.KqConf` 的坑（实施中踩到）：** 那些"默认值"是 struct tag，**只在从 yaml 加载时由 conf 注入**，`kq.NewQueue` 不会补。只填 Brokers/Topic/Group/Offset 时 `Consumers`/`Processors` 是 0，消费者 goroutine 一个都不起——进程正常、不报错、一条消息都不消费。
> 必须显式补齐 Conns / Consumers / Processors / MinBytes / MaxBytes / ForceCommit（其中 `Conns` 代码里有 `<1 按 1` 兜底，另外两个没有兜底）。
> 也别图省事用 `conf.FillDefault`：它会把 `ServiceConf` 里的 `DevServer` 默认打开并占用 6060 端口，同机跑多节点直接冲突。

两个实现要点：

- **运行中**：consumer 拉 `msgPush` → `json.Unmarshal` → 构造 `ws.Push` → `Deliver`；`GetConn` 命中就写帧，未命中就跳过（正常路径，不打 error 日志）。
- `consumer.Stop()` 必须用 `sync.Once` 包一层保证幂等（`im.go` 里是 `defer shutdown()` + `proc.AddShutdownListener(shutdown)` 双保险，同一模式）。
- go-queue v1.2.2 的 `kafkaQueue.Stop()` 内部在关闭 reader 之后会调用 `logx.Close()`，**只允许在进程退出阶段调用**，不要拿它做"重启消费者"。

> **退出顺序在进程级拿不到保证（已知限制，不会 panic）：** `kq` 内部的 `ServiceGroup` 在 `Start()` 时就向 `proc` 注册了停止监听，而 `proc` 的多个监听器是**并发**执行的；所以"先停消费者、再停 srv"只在统一退出函数内部成立，跨监听器无先后保证。附带影响：`kq.Stop` 会调 `logx.Close()`，退出期日志可能被提前关掉，属预期现象。

## 6. 改造清单

### 阶段 1：定契约（只加类型，不改行为）

| 文件 | 改什么 | 完成判据 |
|---|---|---|
| `apps/task/mq/mq/push.go`（新增） | 定义 `MsgPush`，json tag 全 snake_case，字段见 4.2 | `go build ./...` 通过；字段与 `ws.Push` 逐项对得上 |

**放哪里？** 放 `apps/task/mq/mq`，不放 `apps/im/ws/types`：

- `apps/im/ws/types` 里现在只有 `frame.go`（`FrameType` 帧类型常量），是**连接层**概念，把业务推送体塞进去会把两层混在一起。
- `apps/task/mq/mq` 已经是 Kafka 消息体的家（`MsgChatTransfer`、`MsgMarkRead`），而且 `apps/im/ws/internal/handler/conversation/conversation.go` **已经在 import** `apps/task/mq/mq` 来生产消息 —— import 方向现成、无环、不新增包。
- 新建独立包也可行，但为此多一个目录收益为零。

> **回滚：** 删掉这个文件即可，没人引用。

### 阶段 2：task/mq 出口改造

| 文件 | 改什么 | 完成判据 |
|---|---|---|
| `apps/task/mq/etc/task.yaml` | 新增 `MsgPush` 段：`Brokers`（复用 127.0.0.1:9092）、`Topic: msgPush` | 启动无报错；用 console consumer 能在 `msgPush` 上看到消息 |
| `apps/task/mq/internal/config/config.go` | 新增 `MsgPush struct { Brokers []string; Topic string }`（与现有 `kq.KqConf` 的 `Brokers` 命名一致） | yaml 能解析，编译通过 |
| `apps/task/mq/mqclient/push.go`（新增） | `MsgPushClient` 接口 + `kq.Pusher` 实现，`PushWithKey(ctx, msg.ConversationId, body)`，照抄 `msgtransfer.go` 的写法 | 消息 key 是会话 ID（console consumer 里能看 key） |
| `apps/task/mq/internal/svc/servicecontext.go` | 增 `MsgPush mqclient.MsgPushClient` 字段并初始化；`WsClient` 字段、`websocket.NewClient(...)` 初始化、以及只为它服务的 `GetSystemToken()` 取 token + 拼 header 逻辑**注释保留**，各加一行"已被 msgPush 取代，回滚用" | 先停 im/ws（甚至 Redis 里没有 system token）再起 task/mq 也能启动（不再 panic） |
| `apps/task/mq/internal/handler/msgTransfer/msgTransfer.go` | `single()` 和 `group()` 的出口由 `m.svcCtx.WsClient.Send(websocket.Message{...})` 换成 `m.svcCtx.MsgPush.Push(&mq.MsgPush{...})`。**`Transfer` 的分发、`group()` 里 `Social.GroupUsers` 查询和 `RecvIds` 填充一行不动**。顺手删掉不再使用的 `websocket` import（`constants` 仍在用） | 单节点下前端行为与改造前完全一致（需阶段 3 已上线，见下） |

> **发布顺序（重要）：** 阶段 3（消费者）必须先于或同批于阶段 2（生产者）。反过来先发阶段 2，`msgPush` 没人消费，推送会**静默消失**——落库还在，但客户端实时收不到。消费者先上只是空转，无害。
>
> **回滚：** `git revert` 本阶段提交，`WsClient` 字段取消注释即恢复直连；`MsgPush` 配置段留着不影响。

### 阶段 3：im/ws 消费端

| 文件 | 改什么 | 完成判据 |
|---|---|---|
| `apps/im/ws/etc/im.yaml`、`apps/im/ws/etc/local/im.yaml` | **两个文件都加** `MsgPush` 段。注意这两个文件现有块用 `Addrs`，但 kq 的字段名是 `Brokers`，这里必须写 `Brokers`：<br>`MsgPush: {Brokers: ["127.0.0.1:9092"], Topic: msgPush}` | 两个入口（默认 `-f etc/local/im.yaml` 与 `-f etc/im.yaml`）都能启动 |
| `apps/im/ws/internal/config/Config.go` | 新增 `MsgPush struct { Brokers []string; Topic string }`（只存 Brokers/Topic，其余 kq 参数在代码里显式给，见 5.3） | yaml 解析通过 |
| `apps/im/ws/internal/handler/push/push.go` | 把 ChatType 分发抽成可复用函数 `Deliver(srv *websocket.Server, data *ws.Push)`，`Push` handler 只负责解码 + 调 `Deliver`。**纯等价重构，单独一次提交** | 单节点回归全绿，行为零差异（这次提交可以单独回滚） |
| `apps/im/ws/internal/handler/push/consumer.go`（新增） | `Consume(ctx, key, value) error`：`json.Unmarshal` → `mq.MsgPush` → 构造 `ws.Push` → `Deliver`。内部用 `kq.NewQueue` 构 queue，group 按 4.3 派生、`Offset: "last"`；**kq 参数必须逐项显式赋值（见 5.3 旁注），漏了 Consumers/Processors 就是 0，进程活着但一条消息都不消费**；外层包一层带 `sync.Once` 的 `Start/Stop` 以便等 `Start()` 返回 | 双节点验证通过；退出日志出现 `Consumer xxx is closed` |
| `apps/im/ws/im.go` | 创建 consumer；`go consumer.Start()`；把 `proc.AddShutdownListener(srv.Stop)` 换成统一退出函数（依次 `consumer.Stop()` → 等 `Start` 返回 → `srv.Stop()`）；`defer` 同样指到统一函数 | 见 5.3；`Ctrl-C` 后进程干净退出，不残留 goroutine |
| `apps/im/ws/websocket/server.go` | **零改动**，`Deliver` 只调用现有的 `GetConn` / `Send` / `Schedule` | `git diff` 对该文件为空 |

> **回滚：** 停掉 consumer（`git revert` 本阶段），im/ws 回到"只处理入站连接"的状态，此时 task/mq 若已改则需一起回滚到阶段 2 之前。

### 阶段 4：验证与清理

| 事项 | 完成判据 |
|---|---|
| 执行第 7 章全部 checklist | 全绿 |
| `WsClient` 注释观察满一个发布周期再删 | 删之前确认双节点已稳定跑过至少一轮完整回归 |
| `Ws.Host` 配置项**不要删** | 它是回滚路径的一部分 |
| 是否把 `msgPush` 加进 `scripts/check-kafka-topics.sh` | 待实施时确认（该脚本目前只处理两个业务 topic） |
| 回滚方式 | 阶段 4 本身不改变行为（只有验证与注释清理），无独立回滚动作；若验证发现硬伤，按阶段 3 → 阶段 2 顺序回滚 |

## 7. 验证方案

### 7.1 单节点回归（改造前后必须逐条对比行为）

| 链路 | 操作 | 判据（看行为，不是看日志不报错） |
|---|---|---|
| 私聊 | A 给 B 发消息（两个客户端都连 8093） | B 实时收到；`chat_log` 有记录；A 侧会话列表最后一条更新 |
| 群聊 | 三人群里 A 发消息 | B、C 都收到，A 自己收到一份（现有行为，不要变）；`conversation` 更新 |
| 已读回执 | B 打开会话标记已读 | A 侧该会话已读状态变化；群聊时走合并推送（`MsgReadHandler` 配置生效） |
| 离线降级 | 把 Kafka 停掉后发消息 | 生产失败但进程不崩；恢复后链路自动可用 |

### 7.2 双节点验证

| 步骤 | 操作 | 预期 |
|---|---|---|
| 1 | 复制一份临时 yaml（不入库），改 `ListenOn: 0.0.0.0:8095`，起第二个 im/ws | 启动日志里 group 是 `im-ws-push-{hostname}-8095` |
| 2 | APISIX upstream `im-ws` 加入 8095，**保持 roundrobin，不要开会话保持** | 两个节点都能被分到连接 |
| 3 | A 连 8093、B 连 8095（可按 IP/端口直接连，不经过网关） | 两个节点的 `userToConn` 各有一人 |
| 4 | A → B 私聊 | B 收到；node1 也会读到这条消息，但 `GetConn(B)` 为 nil → 直接跳过（如加日志，用 debug 级） |
| 5 | B → A 私聊 | A 收到（反向同样成立） |
| 6 | 三人群，成员分居两端 | 两端成员全部收到，且不重复（重复则看客户端 `msgId` 去重是否生效） |
| 7 | 已读回执跨节点 | 对端用户看到已读状态变化 |
| 8 | 杀掉 node2 再重启（同一 hostname/端口） | 沿用原 group 与提交位点，只回放**停机窗口内的积压**，不重放已消费过的历史 |
| 9 | 换 hostname（或改端口）起新节点 | 新 group，`last` 生效，只收新消息，不回放 |

### 7.3 可直接照着做的 checklist

```
[ ] Kafka 里有 msgPush topic，分区数已记录：______
[ ] task/mq 启动不再是 im/ws 的前置条件（先停 ws 也能起）
[ ] 单节点：私聊 / 群聊 / 已读回执 三条链路与改造前行为一致
[ ] msgPush 上的消息 key = conversation_id
[ ] 单节点日志里没有 json 解析失败（字段名对不上会在这里暴露）
[ ] 双节点：8093 与 8095 各连一人，双向私聊可达
[ ] 双节点：三人群跨节点全员收到
[ ] 双节点：已读回执跨节点可见
[ ] 本地无该用户时按“正常跳过”处理：不报错、不计失败（如加日志用 debug 级）
[ ] 退出流程：SIGTERM 后无 goroutine 泄漏、无 "wait pending push timeout"
```

## 8. 风险与回滚

| 风险 | 表现 | 处置 |
|---|---|---|
| group id 写成固定值 | 表面一切正常，实际上两个节点只有其中一个拿到消息，另一端用户永远收不到 | 上线前确认 group 里带 hostname+port；验证方法：两个节点的启动日志里 group 不相同 |
| `offset` 用了 `first` | 新节点上线后客户端被历史消息刷屏，ws 写出压力暴涨 | 代码里**显式**写 `Offset: "last"`，不依赖 kq 默认值（默认值恰好也是 last，但别赌） |
| 重复投递 | 同一 `msgId` 到两次 | 客户端按 `msgId` 去重；服务端不建去重表 |
| 群聊放大 | 节点增多后 Kafka 出口流量线性上涨，大群消息 CPU 偏高 | ≤10 节点接受；超了再议定向投递（成本见 4.6） |
| 时延增加 | 多了一跳 Kafka（task/mq 生产 → ws 消费），本地通常个位数毫秒 | 观测端到端耗时；若成为问题，再考虑对同机用户走本地捷径（本文不做） |
| 顺序错乱 | 同一会话的消息偶发乱序 | 根因在 task/mq 的并发处理（`Consumers`/`Processors` 并发消费同一 topic），不在 msgPush。分区 key 只能保证"进 Kafka 的顺序"，不保证"业务处理的顺序"。强序需 `CommitInOrder`/单并发处理，属额外改造，本文不做 |
| 需要回滚 | 新链路有硬伤 | 阶段 2 单独 revert + 取消 `WsClient` 注释即恢复直连；阶段 3 单独 revert 不影响落库链路 |
| 消息体不兼容 | 老节点解析新字段失败，整条丢弃 | 字段只增不改；必须改就整批发布（同批上线，不留灰度窗口） |

**运维提醒（三条，别混）：**

1. 改完之后 task/mq **可以**多副本：出口不再依赖"我在哪台机器上"，多个副本共享 group `kafka` 分摊两个业务 topic 反而是好事。
2. 但 `MsgReadTransfer` 的群已读**合并状态在进程内**（`groupMses` map + `push` channel）。多副本会把同一会话的已读合并拆到不同进程，合并率下降、推送条数变多，**语义仍然正确**。知道这一点，别把"已读推送变多"误判成 bug。
3. `apps/im/ws/etc/im.yaml` 里的已读 topic 写的是 `msgReadChatTransfer`，而 task/mq 实际消费的是 `msgReadTransfer`（`etc/local/im.yaml` 是对的）。用这份配置起 ws，已读回执会**发出去没人消费**。本次改造未修正，作为已知问题记录。

## 9. 名词解释（附录）

| 名词 | 大白话 | 你需要关心的是 |
|---|---|---|
| **Kafka topic** | 一条有名有姓的消息队列，生产者往里写、消费者按名字取；Kafka 由 LinkedIn 开源、后归 Apache | 我们用 `msgPush` 这一条队列专门送"推送指令" |
| **分区（partition）** | topic 内部再切成 N 段，每段是一条有序的队；分区是 Kafka 做并行和有序的最小单位 | 现在都是 8 个分区；分区数决定并行度上限 |
| **分区 key** | 生产消息时带的一个值，Kafka 拿它哈希后决定这条消息进哪个分区 | 用 `ConversationId`，所以同一会话的消息一定同分区（分区内有序，投递到客户端不保证） |
| **consumer group** | 一组消费者的名字。**同名**的消费者会瓜分分区（每条消息只给组内一人）；**不同名**的组各自完整读一遍 | 本方案的核心：每个 ws 节点用自己的 group 名，所以每个节点都拿到全量消息 |
| **offset（位点）** | 某个 group 在一个分区上"读到第几条"的书签，由 Kafka 存在内部 topic 里，不用自己维护 | 只在新 group（无书签）时由 `first`/`last` 决定起点；我们必须用 `last`，否则新节点会重放历史 |
