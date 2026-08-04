# EasyChat 渐进式多服务器部署设计文档

## 1. 概述

### 1.1 文档目的

本文档基于 EasyChat 现有架构，设计一套**渐进式多服务器部署方案**，使 WebSocket 模块从单服务器架构平滑演进到支持多节点水平扩展的分布式架构。文档面向全体后端团队成员，旨在对齐技术方案、明确实施路径、提前识别风险。

### 1.2 背景

EasyChat 是基于 Go-Zero 的分布式 IM 系统，当前各微服务（User、Social、IM）的 API/RPC 层已通过 etcd 实现服务发现，具备多实例部署能力。但 **WS（WebSocket）模块** 仍为单服务器架构，成为整个系统水平扩展的唯一瓶颈。

### 1.3 当前单服务器限制

| 限制点 | 说明 |
|--------|------|
| **连接映射纯内存** | `connToUser` / `userToConn` 存储在 WS Server 进程内存中（`apps/im/ws/websocket/server.go`），无法跨节点共享 |
| **Task/MQ 硬编码单地址** | Task/MQ 通过 WebSocket 客户端硬编码回连到 `127.0.0.1:8093`（`apps/task/mq/etc/task.yaml`），只能向单一 WS 节点推送消息 |
| **无用户-节点映射** | 系统无法感知某用户连接在哪个 WS 节点上，无法实现精准跨节点推送 |
| **单点故障风险** | WS 节点宕机即导致全部在线用户断连，无故障转移能力 |
| **容量天花板** | 单节点连接数受限于单机 CPU/内存/文件描述符上限 |

---

## 2. 当前架构分析

### 2.1 单服务器架构图

```mermaid
graph TB
    subgraph 客户端
        C1[客户端A]
        C2[客户端B]
        C3[客户端C]
    end

    subgraph WS单节点
        WS[WS Server :8093]
        MEM[内存连接映射<br/>connToUser / userToConn]
    end

    subgraph 消息中间件
        KAFKA[Kafka]
        REDIS[Redis]
    end

    subgraph 微服务层
        IM_API[IM API]
        IM_RPC[IM RPC]
        SOCIAL_RPC[Social RPC]
    end

    subgraph Task/MQ
        MQ[Task MQ Consumer]
        WS_CLIENT[WS Client<br/>硬编码 127.0.0.1:8093]
    end

    subgraph 存储
        MONGO[(MongoDB)]
        MYSQL[(MySQL)]
        ETCD[etcd]
    end

    C1 -->|WebSocket| WS
    C2 -->|WebSocket| WS
    C3 -->|WebSocket| WS
    WS --- MEM

    IM_API --> IM_RPC
    IM_API -->|发送消息到 Kafka| KAFKA
    KAFKA -->|msgChatTransfer| MQ
    KAFKA -->|msgReadTransfer| MQ
    MQ --> WS_CLIENT
    WS_CLIENT -->|单地址回连| WS
    WS --> MONGO
    MQ --> MONGO
    MQ --> SOCIAL_RPC

    ETCD -.->|RPC 服务发现| IM_API
    ETCD -.->|RPC 服务发现| IM_RPC
    ETCD -.->|RPC 服务发现| SOCIAL_RPC

    style MEM fill:#ff6b6b,color:#fff
    style WS_CLIENT fill:#ff6b6b,color:#fff
```

### 2.2 核心瓶颈标注

1. **内存连接映射（红色标注）**：`Server` 结构体中的 `connToUser map[*Conn]string` 和 `userToConn map[string]*Conn` 是进程级数据结构，无法跨进程/节点访问。
2. **Task/MQ 硬编码回连（红色标注）**：`ServiceContext` 初始化时通过 `websocket.NewClient(c.Ws.Host, ...)` 创建单一 WS 客户端连接，`Ws.Host` 硬编码为 `127.0.0.1:8093`。
3. **无用户-节点映射**：系统没有全局视图记录用户连接在哪个 WS 节点上，导致跨节点消息推送无从实现。

---

## 3. 多服务器部署架构设计

### 3.1 目标架构图

```mermaid
graph TB
    subgraph 客户端
        C1[客户端A]
        C2[客户端B]
        C3[客户端C]
        C4[客户端D]
    end

    subgraph 负载均衡层
        LB[Nginx / APISIX<br/>WebSocket 负载均衡]
    end

    subgraph WS 集群
        WS1[WS Node 1 :8093]
        WS2[WS Node 2 :8093]
        WS3[WS Node 3 :8093]
    end

    subgraph 注册中心
        ETCD[etcd<br/>WS 节点注册/心跳]
    end

    subgraph 路由与消息总线
        REDIS[Redis<br/>用户路由表 uid→node_addr]
        PUBSUB[Redis Pub/Sub<br/>跨节点消息广播]
    end

    subgraph 消息中间件
        KAFKA[Kafka<br/>msgChatTransfer / msgReadTransfer]
    end

    subgraph Task/MQ 集群
        MQ1[Task MQ Instance 1]
        MQ2[Task MQ Instance 2]
    end

    subgraph 微服务层
        IM_API[IM API]
        IM_RPC[IM RPC]
        SOCIAL_RPC[Social RPC]
    end

    subgraph 存储
        MONGO[(MongoDB)]
        MYSQL[(MySQL)]
    end

    C1 -->|WS| LB
    C2 -->|WS| LB
    C3 -->|WS| LB
    C4 -->|WS| LB
    LB --> WS1
    LB --> WS2
    LB --> WS3

    WS1 -->|注册/心跳| ETCD
    WS2 -->|注册/心跳| ETCD
    WS3 -->|注册/心跳| ETCD

    WS1 -->|写入路由| REDIS
    WS2 -->|写入路由| REDIS
    WS3 -->|写入路由| REDIS

    WS1 -->|订阅| PUBSUB
    WS2 -->|订阅| PUBSUB
    WS3 -->|订阅| PUBSUB

    IM_API -->|推送消息| KAFKA
    KAFKA -->|消费| MQ1
    KAFKA -->|消费| MQ2
    MQ1 -->|查询路由| REDIS
    MQ2 -->|查询路由| REDIS
    MQ1 -->|广播推送| PUBSUB
    MQ2 -->|广播推送| PUBSUB

    MQ1 --> SOCIAL_RPC
    MQ1 --> MONGO
    IM_API --> IM_RPC
    ETCD -.->|RPC 服务发现| IM_API

    style LB fill:#4ecdc4,color:#fff
    style REDIS fill:#f9a825,color:#000
    style PUBSUB fill:#f9a825,color:#000
    style ETCD fill:#6c5ce7,color:#fff
```

### 3.2 组件职责说明

| 组件 | 职责 |
|------|------|
| **负载均衡层（Nginx/APISIX）** | 对 WebSocket 长连接做负载均衡，支持 IP Hash 或 Least Connections 策略；处理 TLS 终结；健康检查 |
| **WS 集群** | 多个 WS 节点实例，各自维护本地连接映射；启动时注册到 etcd；连接建立/断开时更新 Redis 路由表；订阅 Redis Pub/Sub 频道处理跨节点消息 |
| **etcd** | WS 节点服务注册中心，节点通过 TTL 心跳维持注册状态，下线后自动注销；Go-Zero 内置支持 |
| **Redis 路由表** | Hash 结构存储 `uid → ws_node_addr` 映射，用于查询用户连接在哪个 WS 节点上 |
| **Redis Pub/Sub** | 跨节点消息广播通道（Phase 1-2）；Task/MQ 将消息发布到指定频道，所有 WS 节点订阅后过滤处理本地用户消息 |
| **Kafka** | 消息持久化队列，保证消息不丢失；IM API 写入，Task/MQ 消费 |
| **Task/MQ** | 消费 Kafka 消息，执行消息存储（MongoDB）、会话更新、已读回执等业务逻辑；查询 Redis 路由表确定目标节点；通过 Redis Pub/Sub 广播推送指令 |

### 3.3 核心设计决策

#### 3.3.1 服务注册（etcd）

- WS 节点启动时，利用 Go-Zero 的 `service.ServiceConf` 内置 etcd 注册能力，将自身地址注册到 etcd。
- 注册 Key 格式：`/ws/node/{host:port}`，Value 为节点元信息（JSON）。
- 通过 TTL 心跳（默认 10s）维持存活，节点宕机后 TTL 过期自动注销。
- 其他组件（如 Task/MQ）可通过 etcd 发现所有 WS 节点地址，替代硬编码。

#### 3.3.2 用户路由表（Redis Hash）

- Key：`im:ws:route`
- 类型：Hash
- Field：用户 UID
- Value：WS 节点地址（`host:port`）
- 连接建立时写入（`HSET`），连接断开时删除（`HDEL`）。
- 设置 TTL 兜底过期（如 24h），防止异常断连导致残留数据。
- 查询时通过 `HGET im:ws:route {uid}` 获取用户所在节点地址。

#### 3.3.3 跨节点消息推送（Redis Pub/Sub 广播模式）

- **初期方案（Phase 1-2）**：采用 Redis Pub/Sub 广播模式。
  - Task/MQ 处理完消息后，将推送指令发布到 Redis 频道（如 `im:push:{uid}` 或按节点分频道 `im:push:node:{addr}`）。
  - 所有 WS 节点订阅自己负责的频道，收到消息后检查目标用户是否在本地节点，是则推送，否则忽略。
  - 优点：实现简单，利用现有 Redis 基础设施，无需引入新中间件。
  - 缺点：消息会被所有节点接收，存在一定网络浪费，但实现成本低。
- **演进方案（Phase 3-4）**：Kafka 分区精准投递。
  - 通过 Redis 路由表查询目标用户所在节点，将消息以节点地址为 Key 推送到 Kafka 对应分区。
  - 每个 WS 节点作为独立 Consumer Group 只消费分配给自己的消息。
  - 优点：精准投递，无广播浪费。
  - 缺点：需要管理 Kafka 分区与 WS 节点的映射关系，复杂度较高。

#### 3.3.4 负载均衡策略

- 使用 Nginx 或 APISIX 作为 WebSocket 负载均衡器。
- 推荐策略：
  - **IP Hash**：保证同一客户端 IP 始终连接到同一 WS 节点，有利于连接亲和性。
  - **Least Connections**：将新连接分配给当前连接数最少的节点，均衡负载。
- 需配置 WebSocket 升级支持（`Upgrade` / `Connection` 头）和较长的超时时间。

---

## 4. 消息流转全链路设计

### 4.1 私聊消息流（多服务器模式）

```mermaid
sequenceDiagram
    participant CA as 客户端A(发送方)
    participant LB as 负载均衡
    participant WS1 as WS Node 1
    participant API as IM API
    participant KAFKA as Kafka
    participant MQ as Task/MQ
    participant REDIS as Redis(路由表)
    participant PUBSUB as Redis Pub/Sub
    participant WS2 as WS Node 2
    participant CB as 客户端B(接收方)

    CA->>LB: 发送私聊消息(WebSocket)
    LB->>WS1: 转发到 WS Node 1
    WS1->>API: HTTP 调用 IM API
    API->>KAFKA: 生产消息到 msgChatTransfer
    API-->>WS1: 响应成功
    WS1-->>CA: 发送确认(ACK)

    KAFKA->>MQ: 消费消息
    MQ->>MQ: 存储消息到 MongoDB
    MQ->>MQ: 更新会话列表
    MQ->>REDIS: 查询接收方B所在节点 HGET
    REDIS-->>MQ: 返回节点地址(WS Node 2)

    alt 接收方在本节点
        MQ->>WS1: 直接推送
    else 接收方在 other 节点
        MQ->>PUBSUB: 发布推送指令到频道
        WS1->>WS1: 收到但用户不在本地,忽略
        WS2->>WS2: 收到,用户在本地
        WS2->>CB: 推送消息给客户端B
    end
```

### 4.2 群聊消息流（多服务器模式）

```mermaid
sequenceDiagram
    participant CA as 发送方
    participant WS1 as WS Node 1
    participant API as IM API
    participant KAFKA as Kafka
    participant MQ as Task/MQ
    participant REDIS as Redis(路由表)
    participant PUBSUB as Redis Pub/Sub
    participant WS1b as WS Node 1
    participant WS2 as WS Node 2
    participant WS3 as WS Node 3

    CA->>WS1: 发送群聊消息
    WS1->>API: HTTP 调用 IM API
    API->>KAFKA: 生产消息到 msgChatTransfer
    API-->>WS1: 响应成功

    KAFKA->>MQ: 消费消息
    MQ->>MQ: 存储消息到 MongoDB
    MQ->>REDIS: 查询群成员所在节点
    REDIS-->>MQ: 返回节点列表

    MQ->>PUBSUB: 按节点分组广播推送指令

    WS1b->>WS1b: 过滤本地用户并推送
    WS2->>WS2: 过滤本地用户并推送
    WS3->>WS3: 过滤本地用户并推送
```

### 4.3 已读回执流（多服务器模式）

```mermaid
sequenceDiagram
    participant CA as 客户端A(已读方)
    participant WS1 as WS Node 1
    participant API as IM API
    participant KAFKA as Kafka
    participant MQ as Task/MQ
    participant REDIS as Redis(路由表)
    participant PUBSUB as Redis Pub/Sub
    participant WS2 as WS Node 2
    participant CB as 客户端B(消息发送方)

    CA->>WS1: 发送已读回执
    WS1->>API: HTTP 调用 IM API
    API->>KAFKA: 生产消息到 msgReadTransfer

    KAFKA->>MQ: 消费消息
    MQ->>MQ: 更新已读状态(MongoDB)
    MQ->>REDIS: 查询消息发送方B所在节点
    REDIS-->>MQ: 返回节点地址

    MQ->>PUBSUB: 发布已读回执推送指令
    WS2->>WS2: 用户在本地
    WS2->>CB: 推送已读回执通知
```

### 4.4 跨节点推送两种模式对比

| 维度 | Phase 1-2: Redis Pub/Sub 广播 | Phase 3-4: Kafka 分区精准投递 |
|------|-------------------------------|-------------------------------|
| **原理** | Task/MQ 发布消息到 Redis 频道，所有 WS 节点订阅，各节点自行过滤本地用户 | Task/MQ 查询路由表后，以节点地址为 Key 推送到 Kafka 分区，节点只消费自己的消息 |
| **网络开销** | 所有节点都收到消息，存在冗余传输 | 精准投递，无冗余 |
| **实现复杂度** | 低，Redis 原生支持 | 高，需管理分区与节点映射 |
| **可靠性** | Redis Pub/Sub 无持久化，消息可能丢失（但有 MongoDB 兜底） | Kafka 有持久化，可靠性更高 |
| **适用阶段** | 初期快速落地（WS 节点数 < 10） | 中后期大规模部署（WS 节点数 > 10） |
| **消息延迟** | 极低（Redis 内存级） | 较低（Kafka 磁盘顺序写） |

---

## 5. 精准推送方案设计

### 5.1 核心问题

多服务器部署后，消息推送面临一个核心挑战：**Kafka 消费消息后，如何把消息精准送到用户所在的 WS 节点**。

当前单节点架构下，Task/MQ 通过硬编码的 WsClient 直连 `127.0.0.1:8093`，所有消息天然推送到唯一节点，不存在路由问题。多节点部署后，用户可能连接在任意 WS 节点上，Task/MQ 消费 Kafka 消息后必须先确定目标用户所在节点，再将消息定向投递到该节点完成推送。

**与 WorkermanGateway 的对比：**

| 维度 | WorkermanGateway | Go 精准推送 |
|------|------------------|-------------|
| **路由存储** | Register 进程内存存储 uid→Gateway 映射 | Redis 存储 uid→ws-node 映射 |
| **推送触发** | BusinessWorker 调用 `Gateway::sendToUid()` | Task/MQ 查 Redis 获取目标节点 |
| **消息路由** | Register 通过内部 TCP 转发到目标 Gateway | 通过 Kafka 按节点 topic / gRPC 直连 / 多 WsClient 定向投递 |
| **推送执行** | 目标 Gateway 本地推送 | 目标 WS 节点本地推送 |
| **本质特征** | Register 是有状态的 TCP 路由代理（隐式转发） | 显式查路由表再定向发送 |

WorkermanGateway 的 Register 进程充当了一个**有状态的 TCP 路由代理**：BusinessWorker 只需调用 `sendToUid()`，Register 自动完成路由查找和内部 TCP 转发，业务层完全无感知。而 Go 生态中，更倾向于**显式查路由表 + 定向发送**的模式——Task/MQ 主动查询 Redis 路由表获取目标节点地址，再通过某种机制将消息投递到该节点。

### 5.2 方案一：Redis Pub/Sub 广播（非精准，兜底方案）

**核心思路：** Task/MQ 将消息发布到 Redis 频道，所有 WS 节点订阅并收到消息，各节点检查目标用户是否在本地，是则推送，否则忽略。

```mermaid
graph LR
    MQ[Task/MQ] -->|PUBLISH im:push:broadcast| RS[Redis Pub/Sub]
    RS -->|订阅| WS1[WS Node 1]
    RS -->|订阅| WS2[WS Node 2]
    RS -->|订阅| WS3[WS Node 3]
    WS1 -->|用户在本地 → 推送| C1[客户端]
    WS2 -->|用户不在本地 → 忽略| X1[丢弃]
    WS3 -->|用户不在本地 → 忽略| X2[丢弃]
```

**流程：**
1. Task/MQ 消费 Kafka 消息后，执行 `Redis PUBLISH im:push:broadcast {target_uid, msg}`
2. 所有 WS 节点订阅该频道并收到消息
3. 各节点检查 `target_uid` 是否在本地连接映射中，是则推送，否则忽略

| 优点 | 缺点 |
|------|------|
| 实现简单，零额外依赖 | 所有节点都收到消息，带宽浪费 |
| 利用现有 Redis 基础设施 | 不是真正的精准推送 |
| 延迟低（Redis 内存级） | 节点越多浪费越大 |

**适用场景：** 节点数 ≤ 3 的小规模部署

### 5.3 方案二：Kafka 按节点 Topic 投递（精准推送）

**核心思路：** 每个 WS 节点启动时创建自己的 topic（`im.push.{node-id}`），Task/MQ 消费原始消息后查 Redis 路由表，将消息发送到对应节点的 Kafka topic，只有目标节点消费该 topic。

```mermaid
graph LR
    MQ[Task/MQ] -->|1.查Redis路由| RD[Redis]
    RD -->|返回 ws-node-1| MQ
    MQ -->|2.发送到 im.push.node-1| K1[Kafka: im.push.node-1]
    MQ -->|2.发送到 im.push.node-2| K2[Kafka: im.push.node-2]
    K1 -->|3.仅 Node-1 消费| WS1[WS Node 1]
    K2 -->|3.仅 Node-2 消费| WS2[WS Node 2]
```

**流程：**
1. 每个 WS 节点启动时创建自己的 topic：`im.push.{node-id}`
2. Task/MQ 消费原始消息后，查 Redis 获取目标节点（如 `uid → ws-node-1`）
3. 发送到 Kafka topic：`im.push.node-1`
4. 只有 WS-Node-1 消费该 topic → 精准推送

| 优点 | 缺点 |
|------|------|
| 精准投递，无广播浪费 | 需为每个节点维护独立 topic |
| 消息持久化，高可靠 | 节点扩缩容时需创建/删除 topic |
| Kafka 天然支持分区消费 | 运维复杂度中等 |

**适用场景：** 节点数 5-20 的中等规模

### 5.4 方案三：gRPC 直连目标节点（精准推送）

**核心思路：** Task/MQ 消费消息后查 Redis 路由表获取目标节点，再通过 etcd 获取该节点的 gRPC 地址，直接 gRPC 调用目标 WS 节点的 Push 接口完成精准推送。

```mermaid
graph LR
    MQ[Task/MQ] -->|1.查Redis路由| RD[Redis]
    RD -->|返回 ws-node-1| MQ
    MQ -->|2.查etcd获取gRPC地址| ETCD[etcd]
    ETCD -->|返回 gRPC addr| MQ
    MQ -->|3.gRPC Push 直连| WS1[WS Node 1]
```

**流程：**
1. Task/MQ 消费消息后，查 Redis 获取目标节点（`uid → ws-node-1`）
2. 通过 etcd 获取 ws-node-1 的 gRPC 地址
3. gRPC 直接调用 ws-node-1 的 Push 接口
4. WS-Node-1 本地推送 → 精准推送

| 优点 | 缺点 |
|------|------|
| 延迟最低，点对点直连 | 需 WS 模块额外暴露 gRPC 接口 |
| 无中间环节，无中间件依赖 | 增加开发量 |
| 适合大规模节点管理 | gRPC 连接管理有额外复杂度 |

**适用场景：** 节点数 > 20 的大规模部署

### 5.5 方案四：多 WsClient 连接（精准推送，最接近现有架构）

**核心思路：** 将现有单一 WsClient 扩展为多个 WsClient，每个连接到不同的 WS 节点。消费消息后查路由表，选择对应节点的 WsClient 发送推送。

**当前架构 vs 改造后：**

```
当前：  Task/MQ → 一个 WsClient → 固定连 127.0.0.1:8093

改造后：Task/MQ → WsClient-1 → WS-Node-1 (:8093)
              → WsClient-2 → WS-Node-2 (:8094)
              → WsClient-3 → WS-Node-3 (:8095)
```

```mermaid
graph LR
    MQ[Task/MQ] -->|1.查Redis路由| RD[Redis]
    RD -->|返回 ws-node-1| MQ
    MQ -->|2.选择 WsClient-1| WC1[WsClient-1]
    MQ -->|保留| WC2[WsClient-2]
    MQ -->|保留| WC3[WsClient-3]
    WC1 -->|WebSocket| WS1[WS Node 1]
    WC2 -->|WebSocket| WS2[WS Node 2]
    WC3 -->|WebSocket| WS3[WS Node 3]
```

**流程：**
1. Task/MQ 消费消息后，查 Redis 获取目标节点（`uid → ws-node-1`）
2. 选择 WsClient-1 发送 push 消息
3. WS-Node-1 收到后本地推送 → 精准推送

| 优点 | 缺点 |
|------|------|
| 最接近现有架构，改动最小 | 连接数随节点数线性增长 |
| 理解成本低，复用现有 WsClient | 需维护到所有 WS 节点的连接 |
| 无需引入新中间件 | 节点地址变更时需重建连接 |

**适用场景：** 节点数 ≤ 5 的小规模部署

### 5.6 方案对比总览

| 维度 | 方案一（广播） | 方案二（Kafka） | 方案三（gRPC） | 方案四（多WsClient） |
|------|----------------|-----------------|----------------|----------------------|
| **精准度** | 非精准 | 精准 | 精准 | 精准 |
| **延迟** | 低 | 中 | 极低 | 低 |
| **可靠性** | 低 | 高 | 中 | 中 |
| **复杂度** | 低 | 中 | 中高 | 低 |
| **适用规模** | ≤ 3 节点 | 5-20 节点 | > 20 节点 | ≤ 5 节点 |
| **额外依赖** | 无 | Kafka topic 管理 | gRPC 接口 | 多连接管理 |

### 5.7 精准推送完整消息流转时序图

以方案二（Kafka 按节点 Topic）为例，展示从用户发送消息到精准推送的完整链路：

```mermaid
sequenceDiagram
    participant CA as 客户端A(发送方)
    participant WS1 as WS Node 1
    participant KAFKA1 as Kafka(msgChatTransfer)
    participant MQ as Task/MQ
    participant REDIS as Redis(路由表)
    participant KAFKA2 as Kafka(im.push.node-1)
    participant WS1b as WS Node 1
    participant CB as 客户端B(接收方)

    CA->>WS1: 发送私聊消息(WebSocket)
    WS1->>KAFKA1: 生产消息到 msgChatTransfer
    KAFKA1->>MQ: 消费消息
    MQ->>MQ: 存储消息到 MongoDB
    MQ->>REDIS: 查询接收方B所在节点(HGET)
    REDIS-->>MQ: 返回 ws-node-1
    MQ->>KAFKA2: 发送到 im.push.node-1
    KAFKA2->>WS1b: 仅 WS Node 1 消费
    WS1b->>CB: 推送消息给客户端B
```

### 5.8 与 WorkermanGateway 的架构映射

| WorkermanGateway | Go 精准推送等价实现 |
|---|---|
| Register 进程内存 uid→Gateway | Redis Hash uid→ws-node |
| BusinessWorker 调用 `sendToUid()` | Task/MQ 查 Redis 获取目标节点 |
| Register 内部 TCP 转发 | Kafka 按节点 topic / gRPC 直连 / 多 WsClient |
| 自动路由，业务层无感知 | 业务层显式查路由表再定向发送 |

### 5.9 推荐策略与演进路线

根据集群规模渐进式选择推送方案：

- **起步阶段（≤ 5 节点）**：方案四（多 WsClient），改动最小，复用现有 WsClient 架构
- **成长阶段（5-20 节点）**：演进到方案二（Kafka 按节点 topic），精准投递 + 消息持久化
- **大规模阶段（> 20 节点）**：演进到方案三（gRPC 直连），最低延迟，点对点直连

```mermaid
graph LR
    S1[起步阶段 ≤5节点<br/>方案四: 多WsClient] --> S2[成长阶段 5-20节点<br/>方案二: Kafka按节点topic]
    S2 --> S3[大规模阶段 >20节点<br/>方案三: gRPC直连]
```

演进过程中保留方案一（Redis Pub/Sub 广播）作为兜底降级方案，当精准推送链路异常时可快速回退到广播模式。

---

## 6. 核心数据结构设计

### 6.1 Redis Key 设计

#### 用户路由表

| Key | 类型 | 说明 | TTL |
|-----|------|------|-----|
| `im:ws:route` | Hash | 全局用户路由表，field=uid, value=ws_node_addr | 24h（兜底过期） |

**示例：**

```
HSET im:ws:route "user_1001" "192.168.1.10:8093"
HSET im:ws:route "user_1002" "192.168.1.11:8093"
HSET im:ws:route "user_1003" "192.168.1.10:8093"

HGET im:ws:route "user_1001"
=> "192.168.1.10:8093"

HDEL im:ws:route "user_1001"   # 用户断开连接时删除
```

#### 节点在线状态

| Key | 类型 | 说明 | TTL |
|-----|------|------|-----|
| `im:ws:nodes` | Set | 当前所有在线 WS 节点地址集合 | 无（由节点主动维护） |
| `im:ws:node:{addr}:status` | String | 单节点状态信息（JSON：连接数、启动时间等） | 30s（心跳续期） |

**示例：**

```
SADD im:ws:nodes "192.168.1.10:8093"
SADD im:ws:nodes "192.168.1.11:8093"

SET im:ws:node:192.168.1.10:8093:status '{"connections":1523,"started_at":"2026-08-05T10:00:00Z"}' EX 30
```

#### 推送频道（Redis Pub/Sub）

| 频道模式 | 说明 |
|----------|------|
| `im:push:node:{addr}` | 按节点分频道，每个 WS 节点只订阅自己的频道 |
| `im:push:all` | 全局广播频道（备用，用于系统通知等场景） |

**推送消息格式示例：**

```json
{
    "type": "chat",
    "uids": ["user_1001", "user_1003"],
    "data": {
        "msgId": "msg_abc123",
        "conversationId": "conv_xyz",
        "content": "Hello!",
        "senderId": "user_1002"
    }
}
```

### 6.2 etcd Key 设计

#### WS 节点注册

| Key 模式 | Value | TTL |
|----------|-------|-----|
| `/ws/nodes/{host}:{port}` | 节点元信息 JSON | 10s（心跳续期） |

**Key 示例：**

```
/ws/nodes/192.168.1.10:8093
/ws/nodes/192.168.1.11:8093
/ws/nodes/192.168.1.12:8093
```

**Value 示例：**

```json
{
    "addr": "192.168.1.10:8093",
    "hostname": "ws-node-1",
    "started_at": "2026-08-05T10:00:00Z",
    "max_connections": 10000,
    "version": "1.0.0"
}
```

**生命周期：**
- 节点启动 → `PUT` Key + Lease TTL=10s
- 运行中 → 定期 `KeepAlive` 续期 Lease
- 节点宕机 → Lease 过期 → Key 自动删除
- 节点主动下线 → 撤销 Lease → Key 立即删除

---

## 7. 分阶段实施路线

### 7.1 Phase 1：WS 节点接入 etcd 注册 + Redis 路由表

**目标：** WS 节点具备服务注册能力和用户连接全局可查能力，为后续跨节点推送奠定基础。

**关键改动：**
- WS 节点启动时注册到 etcd（利用 Go-Zero `ServiceConf` 内置能力）
- 配置 etcd 心跳续期，节点下线自动注销
- 连接建立时写入 Redis 路由表（`HSET im:ws:route {uid} {addr}`）
- 连接断开时删除 Redis 路由表记录（`HDEL im:ws:route {uid}`）
- 路由表记录设置 TTL 兜底过期

**复杂度：** ★★☆☆☆（低）

**验证标准：**
- 多 WS 节点启动后可在 etcd 中查看到注册信息
- 用户连接/断开时 Redis 路由表正确更新
- 节点下线后 etcd 中对应 Key 自动消失

### 7.2 Phase 2：跨节点推送（Redis Pub/Sub）

**目标：** 实现跨 WS 节点的消息推送能力，Task/MQ 不再硬编码回连单一 WS 地址。

**关键改动：**
- Task/MQ 通过 etcd 发现所有 WS 节点（替代硬编码 `Ws.Host`）
- Task/MQ 消费 Kafka 消息后，查询 Redis 路由表确定目标用户所在节点
- 通过 Redis Pub/Sub 按节点频道广播推送指令
- 各 WS 节点订阅自己的频道（`im:push:node:{addr}`），收到消息后过滤本地用户并推送
- Task/MQ 的 `ServiceContext` 中移除硬编码 `WsClient`，改为 Redis Pub/Sub 发布者

**复杂度：** ★★★☆☆（中）

**验证标准：**
- 用户 A 连接 WS Node 1，用户 B 连接 WS Node 2
- A 给 B 发消息，B 能成功收到
- 群聊消息能推送到分布在不同节点上的群成员

### 7.3 Phase 3：负载均衡 + 高可用

**目标：** 引入负载均衡层，实现 WS 连接的均匀分配和故障转移。

**关键改动：**
- 部署 Nginx/APISIX 作为 WebSocket 负载均衡器
- 配置 WebSocket 升级支持和长连接超时
- 配置健康检查，自动摘除故障节点
- 实现 WS 客户端（移动端/Web）的重连机制：断线后通过负载均衡器重新连接
- 可选：实现连接迁移通知（节点下线前通知客户端重连）

**复杂度：** ★★★☆☆（中）

**验证标准：**
- 新连接被均匀分配到各 WS 节点
- 手动关闭某 WS 节点后，负载均衡器自动摘除
- 客户端断线重连后能恢复到可用节点

### 7.4 Phase 4：演进到 Kafka 分区精准投递

**目标：** 替代 Redis Pub/Sub 广播模式，实现精准投递，消除广播浪费。

**关键改动：**
- 创建新的 Kafka Topic（如 `im:ws:push`），分区数与 WS 节点数对应
- Task/MQ 查询 Redis 路由表后，以目标 WS 节点地址为 Key 推送到 Kafka
- 每个 WS 节点作为独立 Consumer Group 消费分配给自己的分区
- 实现 WS 节点扩缩容时的分区再平衡机制
- 保留 Redis Pub/Sub 作为降级方案

**复杂度：** ★★★★★（高）

**验证标准：**
- 消息只被目标 WS 节点消费，无广播浪费
- WS 节点扩容后分区能重新平衡
- Kafka 消息持久化保证推送可靠性

### 7.5 阶段演进总览

```mermaid
graph LR
    P1[Phase 1<br/>etcd注册 + Redis路由表] --> P2[Phase 2<br/>Redis Pub/Sub跨节点推送]
    P2 --> P3[Phase 3<br/>负载均衡 + 高可用]
    P3 --> P4[Phase 4<br/>Kafka分区精准投递]

    P1 -.- ->|奠定基础| P2
    P2 -.- ->|解决推送| P3
    P3 -.- ->|规模化| P4
```

---

## 8. 需要改造的模块清单

| 文件路径 | 改动阶段 | 改动说明 |
|----------|----------|----------|
| `apps/im/ws/etc/local/im.yaml` | Phase 1 | 添加 etcd 注册配置（`Etcd.Hosts`、`Etcd.Key`）；添加 Redis 路由表相关配置 |
| `apps/im/ws/internal/config/config.go` | Phase 1 | Config 结构体添加 etcd 和 Redis 路由表配置字段 |
| `apps/im/ws/im.go` | Phase 1 | 利用 Go-Zero `ServiceConf` 启动 etcd 服务注册；初始化 Redis 路由管理器 |
| `apps/im/ws/websocket/server.go` | Phase 1 | `addConn()` 中增加写入 Redis 路由表逻辑；`Close()` 中增加删除 Redis 路由表逻辑 |
| `apps/task/mq/etc/task.yaml` | Phase 2 | 移除 `Ws.Host` 硬编码；添加 Redis Pub/Sub 配置；添加 etcd 配置用于发现 WS 节点 |
| `apps/task/mq/internal/config/config.go` | Phase 2 | 移除 `Ws` 配置字段；添加 Pub/Sub 和 etcd 相关配置字段 |
| `apps/task/mq/internal/svc/servicecontext.go` | Phase 2 | 移除 `WsClient` 字段；添加 Redis Pub/Sub 发布者；添加 etcd WS 节点发现能力 |
| `apps/task/mq/internal/handler/listen.go` | Phase 2 | 调整消息处理流程，消费后通过 Pub/Sub 推送而非 WS Client 直连 |
| `apps/task/mq/internal/handler/msgTransfer/` | Phase 2 | 消息处理逻辑增加路由查询：查 Redis 路由表确定目标节点，通过 Pub/Sub 发布推送指令 |
| `apps/im/ws/websocket/client.go` | Phase 2 | 可能重构或废弃，改为 Pub/Sub 发布者模式 |
| Nginx/APISIX 配置文件 | Phase 3 | 新增配置文件，WebSocket 负载均衡规则、健康检查、SSL 终结 |
| `apps/im/ws/websocket/server.go` | Phase 3 | 增加优雅关闭逻辑：节点下线前发送重连通知给所有本地连接 |
| `apps/im/ws/websocket/server.go` | Phase 4 | 增加 Kafka Consumer 能力，订阅分配给自己的推送分区 |
| `apps/task/mq/mqclient/msgtransfer.go` | Phase 4 | 推送消息时以节点地址为 Key 推送到 Kafka 对应分区 |

---

## 9. 风险评估与应对

### 9.1 Redis Pub/Sub 可靠性

| 风险 | 说明 | 应对策略 |
|------|------|----------|
| **消息丢失** | Redis Pub/Sub 不持久化，订阅者不在线时消息丢失 | 1. MongoDB 已持久化所有消息，客户端可通过拉取历史消息补偿；2. Phase 4 演进到 Kafka 分区消费解决根本问题；3. WS 节点短暂不可用时，客户端重连后主动拉取离线消息 |
| **Redis 单点故障** | Redis 宕机导致 Pub/Sub 不可用 | 1. 部署 Redis Sentinel 或 Redis Cluster 保证高可用；2. Pub/Sub 故障时降级为客户端主动拉取模式 |

### 9.2 uid→node 映射一致性

| 风险 | 说明 | 应对策略 |
|------|------|----------|
| **路由表脏数据** | WS 节点异常宕机，未能及时清理路由表 | 1. 路由表记录设置 TTL 兜底过期（24h）；2. etcd 检测到 WS 节点下线后，主动清理该节点所有用户的路由记录；3. 用户重连时自动覆盖旧路由 |
| **并发写入冲突** | 用户快速重连导致路由表写入顺序问题 | 1. 使用 Redis 事务（`MULTI/EXEC`）保证原子性；2. 以最新连接为准，后写入的覆盖先写入的 |
| **路由缓存不一致** | 多副本 Redis 场景下主从延迟导致读到旧数据 | 1. 路由查询走 Redis 主节点；2. 推送失败时重试或降级为广播 |

### 9.3 群消息放大问题

| 风险 | 说明 | 应对策略 |
|------|------|----------|
| **广播风暴** | 大群消息（如 1000 人群）经 Pub/Sub 广播到所有节点，网络开销大 | 1. 按节点分频道（`im:push:node:{addr}`）而非全局广播，各节点只接收自己用户的推送指令；2. Task/MQ 侧预先按节点分组，减少重复消息；3. Phase 4 演进到 Kafka 精准投递 |
| **Redis 带宽瓶颈** | 大量 Pub/Sub 消息压垮 Redis | 1. 监控 Redis Pub/Sub 频道订阅数和消息吞吐；2. 大群消息走独立频道或批量推送；3. 必要时限流或降级 |

### 9.4 连接迁移问题

| 风险 | 说明 | 应对策略 |
|------|------|----------|
| **节点下线用户断连** | WS 节点维护或故障时，其上所有用户断连 | 1. 优雅关闭：节点下线前向所有本地连接发送重连指令，客户端收到后主动重连到负载均衡器；2. 客户端内置重连机制：断线后自动重连，由负载均衡器分配到新节点 |
| **重连风暴** | 节点故障后大量用户同时重连，冲击其他节点 | 1. 客户端重连加入随机退避（jitter）；2. 负载均衡器配置连接速率限制；3. 新节点扩容分担负载 |
| **消息丢失窗口** | 断连到重连期间可能有消息未送达 | 1. 所有消息持久化到 MongoDB，重连后客户端拉取离线消息；2. 客户端维护本地消息序号（seq），重连后请求增量消息 |

---

## 附录：技术选型参考

| 能力 | 选型 | 理由 |
|------|------|------|
| 服务注册 | etcd | 项目已有基础设施，Go-Zero 内置支持 |
| 用户路由表 | Redis Hash | 项目已有 Redis，读写性能满足需求 |
| 跨节点消息（初期） | Redis Pub/Sub | 零新中间件引入，实现简单快速 |
| 跨节点消息（后期） | Kafka 分区消费 | 项目已有 Kafka，持久化可靠，精准投递 |
| 负载均衡 | Nginx / APISIX | 成熟稳定，支持 WebSocket 协议 |
| 消息持久化 | MongoDB | 项目已有，ChatLog 存储 |
