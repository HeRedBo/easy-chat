# 基于 goim 经典分层架构的 EasyChat 改造设计

---

## 一、概述

### 1.1 文档目的

本文档旨在分析 **goim 经典分层架构**（Comet / Logic / Job）在 EasyChat 项目上的适用性，并与"渐进式多服务器改造"方案进行深度对比。帮助团队理解两种改造思路的本质区别、各自优劣，以及在不同业务规模下的最佳选择策略。

### 1.2 goim 项目简介

[goim](https://github.com/Terry-Mao/goim) 是 Go 语言生态中最早的经典 IM 分布式架构之一，由 Terry-Mao 开源。其核心贡献在于提出了**接入层与逻辑层彻底分离**的分层思想，深刻影响了后续几乎所有 Go IM 框架的设计。

goim 在 Go IM 生态中的地位：
- **开创性**：首次在 Go 生态中系统性地实践了 Comet/Logic/Job 三层分离架构
- **工业验证**：经过大规模生产环境验证，支撑过亿级消息推送
- **范式定义**：定义了 Go IM 分布式架构的基本范式——接入层无业务、逻辑层无状态、推送层精准投递
- **影响力**：后续诸多 IM 框架（如 gokitim、JZxing/im）均借鉴其分层思想

---

## 二、goim 经典分层架构解析

### 2.1 架构全景图

```mermaid
graph TB
    subgraph 客户端
        C1[客户端 1]
        C2[客户端 2]
        C3[客户端 N]
    end

    subgraph Comet 接入层
        COMET1[Comet Node 1]
        COMET2[Comet Node 2]
        COMET3[Comet Node N]
    end

    subgraph Logic 逻辑层
        LOGIC1[Logic Node 1]
        LOGIC2[Logic Node 2]
    end

    subgraph Job 推送层
        JOB1[Job Node 1]
        JOB2[Job Node 2]
    end

    subgraph 基础设施
        KAFKA[Kafka]
        REDIS[(Redis 路由表)]
        ETCD[etcd 服务发现]
    end

    C1 -->|WebSocket| COMET1
    C2 -->|WebSocket| COMET2
    C3 -->|WebSocket| COMET3

    COMET1 -->|gRPC| LOGIC1
    COMET2 -->|gRPC| LOGIC1
    COMET3 -->|gRPC| LOGIC2

    LOGIC1 -->|Push| KAFKA
    LOGIC2 -->|Push| KAFKA

    KAFKA -->|Consume| JOB1
    KAFKA -->|Consume| JOB2

    JOB1 -->|查询路由| REDIS
    JOB2 -->|查询路由| REDIS

    JOB1 -->|内部连接推送| COMET1
    JOB1 -->|内部连接推送| COMET2
    JOB2 -->|内部连接推送| COMET3

    COMET1 -->|注册| ETCD
    COMET2 -->|注册| ETCD
    COMET3 -->|注册| ETCD
    LOGIC1 -->|发现| ETCD
    LOGIC2 -->|发现| ETCD
```

### 2.2 各层职责详解

#### Comet（接入层）

Comet 是整个架构的长连接网关，职责极其单一：

| 职责 | 说明 |
|------|------|
| 连接管理 | 维护所有 WebSocket/TCP 长连接，管理连接的建立与断开 |
| 心跳保活 | 处理客户端心跳，检测连接存活状态 |
| 消息收发 | 接收客户端消息并转发给 Logic 层；将 Job 层推送的消息下发给客户端 |
| 服务注册 | 启动时向 etcd 注册自身地址，供 Logic/Job 层发现 |

**关键原则：Comet 不做任何业务逻辑处理**。不查数据库、不校验业务规则、不处理消息路由——它是一个纯粹的"管道"。

#### Logic（逻辑层）

Logic 层是无状态的业务处理中心：

| 职责 | 说明 |
|------|------|
| 认证鉴权 | 验证用户身份、Token 校验 |
| 消息路由 | 确定消息的接收者列表（单聊目标、群聊成员） |
| 业务处理 | 会话管理、消息持久化、已读状态更新 |
| 推送发起 | 将处理后的消息写入 Kafka，由 Job 层消费投递 |

**关键原则：Logic 完全无状态**，不持有任何连接信息。它可以自由水平扩展，通过负载均衡分发请求。Logic 通过 etcd 的 Discovery 机制感知所有 Comet 实例。

#### Job（推送层）

Job 层是消息的精准投递引擎：

| 职责 | 说明 |
|------|------|
| 消息消费 | 从 Kafka 消费待推送消息 |
| 路由查找 | 根据消息目标用户 ID，查询 Redis 路由表获取用户所在的 Comet 节点 |
| 精准推送 | 通过内部连接（非公网）将消息推送到目标 Comet 节点 |
| 批量优化 | 支持按 Comet 节点聚合消息，减少内部连接调用次数 |

**关键原则：Job 不维护客户端连接**，它只知道"哪个用户在哪个 Comet 节点上"，然后通过内部 RPC 将消息投递到正确的 Comet。

### 2.3 核心设计原则

1. **接入层与逻辑层分离**：Comet 只管连接，Logic 只管业务，两者通过 gRPC 通信
2. **无状态逻辑层**：Logic 不持有任何连接状态，可任意扩缩容
3. **基于路由表的精准投递**：Redis 存储 `userId → cometNodeId` 映射，Job 层据此将消息投递到正确的 Comet 节点
4. **内部连接与外部连接分离**：客户端到 Comet 是外部连接（WebSocket），Job 到 Comet 是内部连接（gRPC/TCP），互不干扰

---

## 三、EasyChat 现有架构与 goim 架构的对比

### 3.1 架构对比图

**EasyChat 现有架构：**

```mermaid
graph TB
    subgraph 客户端
        C1[客户端 A]
        C2[客户端 B]
    end

    subgraph WS Server 单节点
        WS[IM WS Server]
    end

    subgraph Task MQ
        TASK[Task MQ Consumer]
    end

    subgraph RPC 层
        IMRPC[IM RPC]
        SOCIALRPC[Social RPC]
        USERRPC[User RPC]
    end

    subgraph 基础设施
        KAFKA[Kafka]
        REDIS[(Redis)]
        MONGO[(MongoDB)]
        MYSQL[(MySQL)]
        ETCD[etcd]
    end

    C1 -->|WebSocket| WS
    C2 -->|WebSocket| WS

    WS -->|Push Msg| KAFKA
    KAFKA -->|Consume| TASK

    TASK -->|写入| MONGO
    TASK -->|查询成员| SOCIALRPC
    TASK -->|WS Client 回连| WS

    IMRPC --> ETCD
    SOCIALRPC --> ETCD
    IMRPC --> REDIS
    SOCIALRPC --> MYSQL
```

**goim 参考架构：**

```mermaid
graph TB
    subgraph 客户端
        C1[客户端 A]
        C2[客户端 B]
    end

    subgraph Comet 接入层 - 多节点
        COMET1[Comet 1]
        COMET2[Comet 2]
    end

    subgraph Logic 逻辑层
        LOGIC[Logic]
    end

    subgraph Job 推送层
        JOB[Job]
    end

    subgraph 基础设施
        KAFKA[Kafka]
        REDIS[(Redis 路由表)]
        ETCD[etcd]
        DB[(数据库)]
    end

    C1 -->|WebSocket| COMET1
    C2 -->|WebSocket| COMET2

    COMET1 -->|gRPC| LOGIC
    COMET2 -->|gRPC| LOGIC

    LOGIC -->|Push| KAFKA
    LOGIC --> DB

    KAFKA -->|Consume| JOB
    JOB -->|查路由| REDIS
    JOB -->|内部推送| COMET1
    JOB -->|内部推送| COMET2

    COMET1 -->|注册| ETCD
    COMET2 -->|注册| ETCD
```

### 3.2 映射关系与差异分析

| goim 组件 | EasyChat 对应 | 差异分析 |
|---|---|---|
| **Comet（接入层）** | WS Server（`apps/im/ws/`） | 当前 WS Server 混合了接入管理和业务路由逻辑（如 `handlerConn` 中直接分发消息、ACK 处理、路由查找），并非纯接入层 |
| **Logic（逻辑层）** | IM RPC + WS Handler 分散实现 | 业务逻辑分散在 WS handler（消息分类、路由）和 Task MQ（持久化、推送）中，没有统一的逻辑层 |
| **Job（推送层）** | Task/MQ Transfer（`apps/task/mq/`） | Task MQ 消费 Kafka 后，通过 WS Client **直连单一 WS 地址**回推，无路由查找能力，不支持多 Comet 节点 |
| **Redis 路由表** | **不存在** | 连接映射 `userToConn` 存储在 WS Server 进程内存中，无法跨节点感知 |
| **Discovery（服务发现）** | etcd（仅用于 RPC 层） | WS 层未接入 etcd，Task MQ 硬编码回连单一 WS 地址 |
| **内部连接（Job→Comet）** | WS Client（`websocket/client.go`） | Task MQ 作为 WS 客户端回连 WS Server，走的是**外部 WebSocket 协议**，而非内部高效通道 |

### 3.3 核心差距总结

1. **WS Server 不够"薄"**：goim 的 Comet 只做连接管理和消息收发，EasyChat 的 WS Server 还承担了消息分发、路由查找等业务逻辑
2. **缺少路由表**：EasyChat 的连接映射在进程内存中，无法支持多节点部署
3. **推送层直连单一 WS**：Task MQ 通过 WS Client 回连固定地址，无法感知多个 WS 节点
4. **Logic 层缺位**：没有独立的、无状态的业务逻辑层来统一处理消息路由和认证

---

## 四、基于 goim 思路的 EasyChat 改造方案

### 4.1 目标架构图

```mermaid
graph TB
    subgraph 客户端
        C1[客户端 A]
        C2[客户端 B]
        C3[客户端 N]
    end

    subgraph Comet 接入层 - WS Server 瘦身
        COMET1[Comet 1 - WS 节点]
        COMET2[Comet 2 - WS 节点]
        COMET3[Comet 3 - WS 节点]
    end

    subgraph Logic 逻辑层 - IM RPC 扩展
        LOGIC1[Logic 1 - IM RPC]
        LOGIC2[Logic 2 - IM RPC]
    end

    subgraph Job 推送层 - Task MQ 改造
        JOB1[Job 1 - Task MQ]
        JOB2[Job 2 - Task MQ]
    end

    subgraph 基础设施
        KAFKA[Kafka]
        REDIS[(Redis 路由表)]
        ETCD[etcd 服务发现]
        MONGO[(MongoDB)]
        SOCIAL[Social RPC]
    end

    C1 -->|WebSocket| COMET1
    C2 -->|WebSocket| COMET2
    C3 -->|WebSocket| COMET3

    COMET1 -->|gRPC 认证+路由| LOGIC1
    COMET2 -->|gRPC 认证+路由| LOGIC1
    COMET3 -->|gRPC 认证+路由| LOGIC2

    LOGIC1 -->|Push| KAFKA
    LOGIC2 -->|Push| KAFKA
    LOGIC1 --> SOCIAL
    LOGIC2 --> SOCIAL

    KAFKA -->|Consume| JOB1
    KAFKA -->|Consume| JOB2

    JOB1 -->|写入| MONGO
    JOB2 -->|写入| MONGO

    JOB1 -->|查路由| REDIS
    JOB2 -->|查路由| REDIS

    JOB1 -->|内部 gRPC 推送| COMET1
    JOB1 -->|内部 gRPC 推送| COMET2
    JOB2 -->|内部 gRPC 推送| COMET3

    COMET1 -->|注册 userId→cometId| REDIS
    COMET2 -->|注册 userId→cometId| REDIS
    COMET3 -->|注册 userId→cometId| REDIS

    COMET1 -->|服务注册| ETCD
    COMET2 -->|服务注册| ETCD
    COMET3 -->|服务注册| ETCD

    LOGIC1 -->|发现 Comet| ETCD
    LOGIC2 -->|发现 Comet| ETCD
```

### 4.2 接入层改造（WS Server → Comet）

**改造目标**：将 WS Server 瘦身为纯接入层，只负责连接管理和消息收发。

| 改造项 | 当前实现 | 改造后 |
|--------|---------|--------|
| 连接管理 | `userToConn` / `connToUser` 双映射 | 保留，但增加向 Redis 注册路由信息 |
| 认证 | WS 升级时 JWT 鉴权 | 保留基础鉴权，深度认证委托 Logic 层 |
| 消息处理 | `handlerConn` 中直接分发、路由 | 仅做协议解析，业务消息统一转发给 Logic 层 |
| ACK 处理 | 在 WS Server 内完成 | 保留协议层 ACK，业务层 ACK 由 Logic 控制 |
| 推送接收 | Task MQ 通过 WS Client 回连 | 改为内部 gRPC PushServer，接收 Job 层推送 |
| 服务注册 | 无 | 启动时向 etcd 注册，连接变更时更新 Redis 路由表 |

**改造后的 Comet 核心组件**：

```
Comet Node
├── ConnectionManager   // 连接管理（保留现有双映射）
├── HeartbeatHandler    // 心跳处理（保留现有 Ping/Pong）
├── ProtocolCodec       // 协议编解码（JSON → 内部消息）
├── RouteRegistry       // 路由注册（连接建立→写 Redis，断开→删 Redis）
├── LogicClient         // gRPC 客户端，转发消息到 Logic 层
└── PushServer          // gRPC 服务端，接收 Job 层的推送并下发给客户端
```

### 4.3 逻辑层改造（IM RPC → Logic）

**改造目标**：将 IM RPC 扩展为完整的逻辑层，统一处理所有业务逻辑。

| 改造项 | 当前实现 | 改造后 |
|--------|---------|--------|
| 消息路由 | 分散在 WS handler 和 Task MQ | Logic 层统一处理消息路由（单聊目标、群聊成员展开） |
| 认证 | WS 层 JWT + Task MQ 系统 Token | Logic 层统一认证，Comet 仅做基础 Token 校验 |
| 会话管理 | IM RPC 已有 | 保留并增强，纳入 Logic 层统一管理 |
| 消息持久化 | Task MQ 直接写 MongoDB | Logic 处理后写 MongoDB，或通过 Kafka 异步 |
| Comet 发现 | 无 | 通过 etcd Discovery 感知所有 Comet 实例 |

### 4.4 推送层改造（Task MQ → Job）

**改造目标**：将 Task MQ 改造为 Job 层，具备路由查找和精准投递能力。

| 改造项 | 当前实现 | 改造后 |
|--------|---------|--------|
| 消息消费 | Kafka 消费（保留） | 保留 Kafka 消费模式 |
| 推送方式 | WS Client 回连单一 WS 地址 | 查询 Redis 路由表，通过内部 gRPC 推送到目标 Comet 节点 |
| 路由查找 | 不存在 | 新增：查询 `userId → cometNodeId` 映射 |
| 批量推送 | `TaskRunner` 并发推送 | 按 Comet 节点聚合后批量推送，减少 RPC 调用 |
| 离线处理 | 无 | 用户不在线时，消息存入离线队列，用户上线后拉取 |

### 4.5 消息流转时序图

以下展示一条私聊消息从发送到接收的完整流程：

```mermaid
sequenceDiagram
    participant CA as 客户端 A
    participant COMET as Comet 接入层
    participant LOGIC as Logic 逻辑层
    participant KAFKA as Kafka
    participant JOB as Job 推送层
    participant REDIS as Redis 路由表
    participant COMET2 as Comet 接入层(目标)
    participant CB as 客户端 B

    Note over CA, CB: 发送阶段
    CA->>COMET: 1. WebSocket 发送消息
    COMET->>COMET: 2. 协议解析（不做业务）
    COMET->>LOGIC: 3. gRPC 转发消息
    LOGIC->>LOGIC: 4. 认证校验、消息路由
    LOGIC->>LOGIC: 5. 生成 MsgId、确定接收者
    LOGIC->>KAFKA: 6. 推送消息到 Kafka
    LOGIC-->>COMET: 7. 返回 ACK
    COMET-->>CA: 8. WebSocket 下发 ACK

    Note over JOB, CB: 推送阶段
    KAFKA->>JOB: 9. Job 消费消息
    JOB->>JOB: 10. 持久化到 MongoDB
    JOB->>REDIS: 11. 查询用户 B 所在 Comet 节点
    REDIS-->>JOB: 12. 返回 cometNodeId
    JOB->>COMET2: 13. 内部 gRPC 推送
    COMET2->>COMET2: 14. 查找用户 B 的连接
    COMET2->>CB: 15. WebSocket 下发消息
```

群聊消息的差异：
- 步骤 5：Logic 调用 Social RPC 获取群成员列表
- 步骤 11-12：Job 批量查询所有成员的路由信息
- 步骤 13：Job 按 Comet 节点聚合后批量推送（而非逐个推送）

---

## 五、两种方案的对比分析

### 5.1 方案定义

**方案 A：渐进式多服务器改造**

在现有架构上做增量改造，核心思路是：
- 保留现有 WS Server 结构不变
- 新增 WS 节点注册（etcd）
- 新增 Redis 路由表（`userId → wsNodeId`）
- 改造 Task MQ 支持按路由表推送到不同 WS 节点
- 引入跨节点消息总线（Redis Pub/Sub 或 Kafka）

**方案 B：goim 分层架构改造**

按 goim 的 Comet/Logic/Job 三层模型进行架构级重构：
- WS Server 瘦身为纯 Comet 接入层
- IM RPC 扩展为统一 Logic 逻辑层
- Task MQ 改造为 Job 推送层
- 全面引入服务发现、路由表、内部连接

### 5.2 多维度对比

| 维度 | 方案 A（渐进式） | 方案 B（goim 分层） |
|---|---|---|
| **改动幅度** | 小，增量改造，现有代码大部分保留 | 大，需要重构 WS Server 和 Task MQ 的职责边界 |
| **架构清晰度** | 中等，保留现有混合结构，WS Server 仍承担部分业务 | 高，接入层/逻辑层/推送层职责分离清晰 |
| **实施风险** | 低，逐步增加能力，可随时回退 | 中高，大范围重构可能引入回归问题 |
| **可扩展性** | 中等，受限于现有混合架构的天花板 | 高，每层可独立扩缩容 |
| **适用规模** | 万级在线（1~5 万） | 十万~百万级在线 |
| **实施周期** | 短（2~4 周） | 长（2~4 个月） |
| **学习成本** | 低，团队熟悉现有代码 | 中高，需理解 goim 分层思想及内部连接机制 |
| **运维复杂度** | 中等 | 较高（多一层内部通信、路由表维护） |
| **测试难度** | 低，增量测试 | 高，需全面回归测试 |
| **对现有功能的影响** | 无，纯增量 | 大，需要迁移所有现有功能 |

### 5.3 本质区别分析

两种方案**不是同一种思路**，虽然最终目标都是支持多服务器部署，但路径截然不同：

**方案 A 是在现有架构上做加法**：
- 不改变现有模块的职责划分
- 在 WS Server 上加注册能力、在 Task MQ 上加路由查找
- WS Server 仍然是"半接入半业务"的混合体
- 类似于给一辆家用车加装涡轮增压——发动机没换，只是增加了动力

**方案 B 是在架构层面做重构**：
- 重新划分职责边界，接入层/逻辑层/推送层彻底分离
- WS Server 被"削权"为纯管道，业务逻辑上移到 Logic 层
- Task MQ 从"直连回推"升级为"路由感知精准投递"
- 类似于把家用车拆了重新造一辆赛车——底盘、发动机、变速箱全部重新设计

**两者的关系**：
- 目标一致：都是为了解决单 WS 节点的扩展瓶颈
- 路径不同：方案 A 是"增量演进"，方案 B 是"架构重构"
- 可以衔接：方案 A 的中间产物（路由表、服务注册）是方案 B 的基础设施

### 5.4 适用场景分析

**方案 A 更适合**：
- 当前在线用户不超过 5 万
- 团队规模小（1~3 人），时间紧迫
- 需要快速上线多服务器能力
- 现有系统运行稳定，不希望大规模改动

**方案 B 更适合**：
- 目标支撑 10 万+ 在线用户
- 团队有一定规模，可以投入专人重构
- 追求长期架构清晰度和可维护性
- 有充裕的时间进行重构和测试

---

## 六、推荐策略与演进路线

### 6.1 策略选择

| 场景 | 推荐方案 | 理由 |
|------|---------|------|
| 团队小、时间紧、快速上线 | **方案 A** | 改动小、风险低、见效快 |
| 着眼长期、追求架构清晰 | **方案 B** | 职责分离彻底，扩展天花板高 |
| 折中方案 | **先 A 后 B** | 先用方案 A 快速上线解决燃眉之急，后续逐步向方案 B 演进 |

### 6.2 推荐：先 A 后 B 的渐进演进

**核心思路**：方案 A 和方案 B 不是非此即彼的关系。方案 A 的每一步建设（路由表、服务注册、消息总线）都是方案 B 的基础设施。可以先用方案 A 快速获得多服务器能力，再逐步将架构向方案 B 的理想形态演进。

### 6.3 演进路线图

```mermaid
graph LR
    subgraph 阶段一 - 方案A快速上线
        A1[WS节点注册etcd] --> A2[Redis路由表]
        A2 --> A3[Task MQ路由推送]
        A3 --> A4[跨节点消息总线]
    end

    subgraph 阶段二 - 逐步分离
        B1[WS业务逻辑外移] --> B2[Logic层统一认证]
        B2 --> B3[内部PushServer替换WS Client]
    end

    subgraph 阶段三 - 达成goim形态
        C1[Comet纯接入层] --> C2[Logic完整逻辑层]
        C2 --> C3[Job精准投递]
    end

    A4 --> B1
    B3 --> C1
```

**阶段一（2~4 周）—— 方案 A 快速上线**：
1. WS 节点启动时向 etcd 注册自身地址
2. 用户连接建立/断开时，更新 Redis 路由表（`userId → wsNodeId`）
3. Task MQ 消费消息后，查询 Redis 路由表，推送到目标 WS 节点
4. 引入 Redis Pub/Sub 实现跨节点广播（群聊场景）

**阶段二（1~2 个月）—— 逐步分离**：
1. 将 WS Server 中的业务逻辑（消息路由、会话管理）外移到 IM RPC
2. Logic 层（IM RPC）统一处理认证、消息路由
3. 用内部 gRPC PushServer 替换 Task MQ 的 WS Client 回连方式

**阶段三（1~2 个月）—— 达成 goim 形态**：
1. WS Server 彻底瘦身为 Comet 纯接入层
2. Logic 层成为完整的无状态业务处理中心
3. Task MQ 升级为 Job 层，具备路由感知和批量投递能力

---

## 七、关键设计决策

### 7.1 Comet 层与 Logic 层的通信协议选择

| 方案 | 优点 | 缺点 | 推荐场景 |
|------|------|------|---------|
| **gRPC（推荐）** | 高性能、强类型、支持流式、连接复用 | 需要定义 proto、调试稍复杂 | 长期方案，适合方案 B |
| 内部消息队列（Redis/Kafka） | 解耦彻底、天然异步 | 延迟较高、调试困难 | 极端解耦场景 |
| HTTP/REST | 简单、通用 | 性能差、无长连接 | 不推荐用于 IM |

**推荐选择 gRPC**：
- goim 原版使用 gRPC 作为 Comet↔Logic 的通信协议
- EasyChat 已经在使用 gRPC（go-zero zrpc），技术栈一致
- gRPC 的双向流（bidirectional streaming）适合 IM 的实时通信场景
- 连接复用和高效序列化（protobuf）满足高性能需求

### 7.2 Job 层的消费模式选择

| 模式 | 说明 | 优点 | 缺点 |
|------|------|------|------|
| **Kafka 分区消费（推荐）** | 按 ConversationId 分区，同一会话由同一 Job 消费 | 保证会话内消息有序、消费能力可水平扩展 | 需要合理设计分区策略 |
| Redis Pub/Sub 广播 | 所有 Job 节点收到所有消息，各自过滤 | 实现简单 | 浪费带宽、重复消费 |
| Kafka 广播消费 | 每个 Job 消费所有消息 | 灵活路由 | 每个 Job 都要处理所有消息 |

**推荐选择 Kafka 分区消费**：
- EasyChat 当前已使用 `PushWithKey(conversationId)` 保证同会话消息有序
- 改造后保持这一策略，Job 层按分区消费即可
- 群聊消息的 `RecvIds` 展开可在 Job 层完成

### 7.3 路由表存储方案

| 方案 | 数据结构 | 优点 | 缺点 | 推荐 |
|------|---------|------|------|------|
| **Redis Hash（推荐）** | `HSET user:route {userId} {cometNodeId}` | 查询 O(1)、支持批量、天然过期 | 需要维护一致性 | 首选 |
| Redis String | `SET route:{userId} {cometNodeId}` | 简单 | Key 数量大、不支持批量 | 备选 |
| etcd | Key-Value 存储 | 强一致、支持 Watch | 性能不如 Redis | 适合服务发现，不适合用户路由 |

**推荐 Redis Hash 存储用户路由表**：

```
# 路由表结构
HSET im:user:route user_10086 comet-node-1
HSET im:user:route user_10087 comet-node-2

# 查询用户所在节点
HGET im:user:route user_10086  →  "comet-node-1"

# 批量查询群成员路由
HMGET im:user:route member_1 member_2 member_3
```

**路由表一致性保障**：
- Comet 节点在用户连接建立时写入路由，断开时删除
- 使用 Redis 的 `EXPIRE` 设置 TTL，防止僵尸路由（Comet 崩溃时无法清理）
- Comet 节点定期刷新在线用户的路由 TTL

### 7.4 Comet 节点间通信

对于群聊场景，消息需要推送给分布在多个 Comet 节点上的用户。有两种策略：

| 策略 | 说明 | 适用场景 |
|------|------|---------|
| **Job 直推（推荐）** | Job 查路由后直接推送到目标 Comet | 用户分布分散、大群 |
| Comet 间转发 | 消息发到源 Comet，由源 Comet 转发到其他 Comet | 小群、Comet 节点少 |

**推荐 Job 直推**：与 goim 一致，Job 层查询 Redis 路由表后，按目标 Comet 节点聚合消息，通过内部 gRPC 批量推送。避免 Comet 节点间的横向通信，降低耦合。

---

## 八、总结

goim 的经典分层架构（Comet/Logic/Job）为 EasyChat 提供了一条**从单节点走向分布式**的清晰路径。它与"渐进式多服务器改造"方案的目标一致，但思路不同——前者是架构级重构，后者是增量演进。

对于当前阶段的 EasyChat，**推荐采用"先 A 后 B"的渐进策略**：
1. 先用方案 A 快速获得多服务器能力，解决扩展瓶颈
2. 在方案 A 的基础上逐步向方案 B 的理想形态演进
3. 最终达成 Comet/Logic/Job 三层分离的 goim 经典架构

这样既能快速解决当前的扩展需求，又为未来的大规模演进保留了清晰的路径。
