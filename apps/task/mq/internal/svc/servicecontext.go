package svc

import (
	"github.com/HeRedBo/easy-chat/apps/im/immodels"
	// 回滚用，当前已改走 Kafka：恢复直连 im/ws 时把下面两个 import 一起打开
	// "net/http"
	// "github.com/HeRedBo/easy-chat/apps/im/ws/websocket"
	"github.com/HeRedBo/easy-chat/apps/social/rpc/socialclient"
	"github.com/HeRedBo/easy-chat/apps/task/mq/internal/config"
	"github.com/HeRedBo/easy-chat/apps/task/mq/mqclient"
	"github.com/zeromicro/go-zero/core/stores/redis"
	"github.com/zeromicro/go-zero/zrpc"
)

type ServiceContext struct {
	config.Config
	socialclient.Social

	// 回滚用，当前已改走 Kafka：WsClient 是反向直连 im/ws 的客户端，
	// 它的 NewClient 拨号失败会直接 panic，启用后 task/mq 必须等 im/ws 先启动
	// WsClient websocket.Client
	// 推送指令生产者：推送出口已改为写 msgPush topic，由各 ws 节点自行消费投递
	MsgPush mqclient.MsgPushClient

	*redis.Redis

	immodels.ChatLogModel
	immodels.ConversationModel
}

func NewServiceContext(c config.Config) *ServiceContext {
	svc := &ServiceContext{
		Config:            c,
		Redis:             redis.MustNewRedis(c.Redisx),
		ChatLogModel:      immodels.NewChatLogModel(c.Mongo.Url, c.Mongo.Db, "chat_log"),
		ConversationModel: immodels.NewConversationModel(c.Mongo.Url, c.Mongo.Db, "conversation"),
		Social:            socialclient.NewSocial(zrpc.MustNewClient(c.SocialRpc)),
		MsgPush:           mqclient.NewMsgPushClient(c.MsgPush.Brokers, c.MsgPush.Topic),
	}

	// 回滚用，当前已改走 Kafka：恢复下面这段即回到「task/mq 反向直连 im/ws」的老链路。
	// GetSystemToken 依赖 Redis 里的 system token，NewClient 依赖 im/ws 已启动，两者都会 panic，
	// 所以改造后默认不执行，task/mq 才能在 im/ws 完全没启动时照样起来。
	// token, err := svc.GetSystemToken()
	// if err != nil {
	// 	panic(err)
	// }
	// header := http.Header{}
	// header.Set("Authorization", token)
	// svc.WsClient = websocket.NewClient(c.Ws.Host, websocket.WithClientHeader(header))
	return svc
}

// 回滚用，当前已改走 Kafka：直连模式取 system token 用，恢复时连同 constants import 一起打开
// func (svc *ServiceContext) GetSystemToken() (string, error) {
// 	return svc.Redis.Get(constants.REDIS_SYSTEM_ROOT_TOKEN)
// }
