package config

import "github.com/zeromicro/go-zero/core/service"

type Config struct {
	service.ServiceConf

	ListenOn string

	Mongo struct {
		Url string
		Db  string
	}

	JwtAuth struct {
		AccessSecret string
	}

	MsgChatTransfer struct {
		Topic string
		Addrs []string
	}

	MsgMarkRead struct {
		Topic string
		Addrs []string
	}

	// 推送指令 topic：task/mq 生产，im/ws 每个节点用各自的 consumer group 广播消费
	// 字段名用 Brokers，与 kq.KqConf 保持一致
	MsgPush struct {
		Brokers []string
		Topic   string
	}
}
