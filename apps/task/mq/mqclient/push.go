package mqclient

import (
	"context"
	"encoding/json"

	"github.com/HeRedBo/easy-chat/apps/task/mq/mq"
	"github.com/zeromicro/go-queue/kq"
)

type MsgPushClient interface {
	Push(msg *mq.MsgPush) error
}

type msgPushClient struct {
	pusher *kq.Pusher
}

func NewMsgPushClient(addr []string, topic string, opts ...kq.PushOption) MsgPushClient {
	return &msgPushClient{
		pusher: kq.NewPusher(addr, topic, opts...),
	}
}

func (c *msgPushClient) Push(msg *mq.MsgPush) error {
	body, err := json.Marshal(msg)
	if err != nil {
		return err
	}

	// 使用 ConversationId 作为 key，保证同一会话的推送指令进同一 partition；
	// 只保证「进入 Kafka 的顺序」，消费端是多协程并发处理，投递阶段不保证严格顺序。
	// 另：pusher 内部是批处理异步写（默认 1s flush），返回值不代表 Kafka 已经收下
	return c.pusher.PushWithKey(context.Background(), msg.ConversationId, string(body))
}
