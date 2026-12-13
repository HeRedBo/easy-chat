package push

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"sync"

	"github.com/HeRedBo/easy-chat/apps/im/ws/internal/config"
	"github.com/HeRedBo/easy-chat/apps/im/ws/websocket"
	"github.com/HeRedBo/easy-chat/apps/im/ws/ws"
	"github.com/HeRedBo/easy-chat/apps/task/mq/mq"
	"github.com/zeromicro/go-queue/kq"
	"github.com/zeromicro/go-zero/core/logx"
	"github.com/zeromicro/go-zero/core/queue"
	"github.com/zeromicro/go-zero/core/service"
)

// Consumer 消费 msgPush topic：每个 im/ws 节点用自己的 consumer group 拿到全量推送指令，
// 只把命中本进程连接表的目标写出去，其余静默跳过。
type Consumer struct {
	queue    queue.MessageQueue
	done     chan struct{}
	stopOnce sync.Once
}

// NewConsumer 构造 msgPush 消费者。group 由 hostname + ListenOn 端口派生：
// 同 group 的成员会瓜分分区，只有部分节点能收到消息，所以不能写成固定值，也不做成配置项。
func NewConsumer(srv *websocket.Server, c config.Config) *Consumer {
	// 手工构造 kq.KqConf：Conns/Consumers/Processors 这几个值是 kq 从配置文件加载时的默认值，
	// 必须显式补上，否则 Consumers/Processors 为 0 会出现「进程起来了但一条消息都不拉」的静默故障。
	// ServiceConf 只留 Name 用于日志，不启用 devserver/prometheus 等附加服务
	kqConf := kq.KqConf{
		ServiceConf: service.ServiceConf{Name: "msgPush"},
		Brokers:     c.MsgPush.Brokers,
		Group:       groupName(c.ListenOn),
		Topic:       c.MsgPush.Topic,
		// 显式写 last：新节点=新 group=没有历史位点，从最新开始收，不回放历史推送
		Offset:     "last",
		Conns:      1,
		Consumers:  8,
		Processors: 8,
		MinBytes:   10240,    // 10K
		MaxBytes:   10485760, // 10M
		// go-queue v1.2.2 的默认值，显式写出以免误以为 handler 返回 error 会重投
		ForceCommit: true,
	}

	return &Consumer{
		queue: kq.MustNewQueue(kqConf, &consumerHandler{
			srv:    srv,
			Logger: logx.WithContext(context.Background()),
		}),
		done: make(chan struct{}),
	}
}

// Start 阻塞拉取消息，Stop 之后才返回；返回即代表在途的 Consume 都已执行完
func (c *Consumer) Start() {
	c.queue.Start()
	close(c.done)
}

// Stop 关闭 reader，停止拉新消息。kq 的 Stop 内部会关掉 logx，只能在进程退出阶段调用，
// 不能拿它做「重启消费者」；重复调用无副作用。
func (c *Consumer) Stop() {
	c.stopOnce.Do(c.queue.Stop)
}

// Wait 等 Start 返回，优雅退出时用于确认消息已排空
func (c *Consumer) Wait() {
	<-c.done
}

// groupName 派生 consumer group：im-ws-push-{hostname}-{port}
// 同一台机起两个节点时端口不同，group 天然区分；容器 hostname 变了等于换新 group，只收新消息
func groupName(listenOn string) string {
	hostname, err := os.Hostname()
	if err != nil {
		panic(err)
	}

	_, port, err := net.SplitHostPort(listenOn)
	if err != nil {
		panic(fmt.Sprintf("invalid ListenOn %q: %v", listenOn, err))
	}

	return fmt.Sprintf("im-ws-push-%s-%s", hostname, port)
}

type consumerHandler struct {
	srv *websocket.Server
	logx.Logger
}

// Consume 把 msgPush 消息体解出来，再逐字段构造成 ws.Push 交给 Deliver。
// 不能用 mapstructure.Decode：mq.MsgPush 是 json tag，ws.Push 是 mapstructure tag，两边字段名对不上。
func (h *consumerHandler) Consume(ctx context.Context, key, value string) error {
	var data mq.MsgPush
	if err := json.Unmarshal([]byte(value), &data); err != nil {
		// 消息体格式错误属于致命错误：kq 的 ForceCommit 默认为 true，返回 error 照样提交位点，
		// 记录后丢弃，避免同一条坏消息反复重试
		h.Errorf("msgPush unmarshal err %v, key %s, value %s", err, key, value)
		return nil
	}

	// 构造出的内容与 task/mq 直连时推给客户端的结构完全一致，客户端无感知
	return Deliver(h.srv, &ws.Push{
		ChatType:       data.ChatType,
		ConversationId: data.ConversationId,
		SendId:         data.SendId,
		RecvId:         data.RecvId,
		RecvIds:        data.RecvIds,
		SendTime:       data.SendTime,
		MType:          data.MType,
		MsgId:          data.MsgId,
		ReadRecords:    data.ReadRecords,
		ContentType:    data.ContentType,
		MsgKind:        data.MsgKind,
		Content:        data.Content,
	})
}
