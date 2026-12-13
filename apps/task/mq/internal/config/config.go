package config

import (
	"github.com/zeromicro/go-queue/kq"
	"github.com/zeromicro/go-zero/core/service"
	"github.com/zeromicro/go-zero/core/stores/cache"
	"github.com/zeromicro/go-zero/core/stores/redis"
	"github.com/zeromicro/go-zero/zrpc"
)

type Config struct {
	service.ServiceConf

	SocialRpc zrpc.RpcClientConf

	ListenOn string

	MsgChatTransfer kq.KqConf
	MsgReadTransfer kq.KqConf

	// 推送指令 topic：task/mq 只负责生产，消费在每个 im/ws 节点
	MsgPush struct {
		Brokers []string
		Topic   string
	}

	MsgReadHandler struct {
		GroupMsgReadHandler          int
		GroupMsgReadRecordDelayTime  int64
		GroupMsgReadRecordDelayCount int
	}

	Redisx redis.RedisConf

	Mongo struct {
		Url string
		Db  string
	}

	Mysql struct {
		DataSource string
	}

	Cache cache.CacheConf

	Ws struct {
		Host string
	}
}
