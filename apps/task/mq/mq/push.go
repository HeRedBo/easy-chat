package mq

import "github.com/HeRedBo/easy-chat/pkg/constants"

// MsgPush 推送指令：task/mq 落库后写入 msgPush topic，由每个 im/ws 节点各自消费。
// 这里只放"业务上要推什么"，不放 websocket 帧信封（FrameType/Method/FormId/Data），
// 帧是连接层概念，换个协议就不该跟着改 Kafka 契约。
// 消费端必须逐字段转换成 ws.Push：本结构体是 json tag，ws.Push 是 mapstructure tag，
// 两边字段名对不上，不能用 mapstructure.Decode 直接解。
type MsgPush struct {
	// 会话ID，同时作为 Kafka 分区 key，保证同一会话的消息进同一分区
	ConversationId string `json:"conversation_id,omitempty"`
	// 会话类型 1、群聊 2、私聊
	constants.ChatType `json:"chat_type,omitempty"`
	// 发送者
	SendId string `json:"send_id,omitempty"`
	// 私聊接收者
	RecvId string `json:"recv_id,omitempty"`
	// 群聊接收者集合（已剔除发送者）
	RecvIds []string `json:"recv_ids,omitempty"`
	// 消息内容类型
	constants.MType `json:"m_type,omitempty"`
	// 消息ID，客户端去重依据
	MsgId string `json:"msg_id,omitempty"`
	// 消息种类 0、聊天 1、已读回执 2、撤回 3、系统
	constants.MsgKind `json:"msg_kind,omitempty"`
	// 内容类型 0、聊天内容 1、已读通知
	constants.ContentType `json:"content_type,omitempty"`
	// 消息内容
	Content string `json:"content,omitempty"`
	// 发送时间
	SendTime int64 `json:"send_time,omitempty"`
	// 已读记录 msgId -> base64 位图，仅已读回执携带
	ReadRecords map[string]string `json:"read_records,omitempty"`
}
