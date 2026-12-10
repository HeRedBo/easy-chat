package validator

import (
	"fmt"

	"github.com/HeRedBo/easy-chat/pkg/mapstructure"
	"github.com/go-playground/validator/v10"
)

// validate 包级单例：validator.New() 内部要构建并缓存 tag 解析结果，每次请求都新建纯属浪费
var validate = validator.New()

func init() {
	RegisterDataValidator("conversation.chat", ChatSendValidator{})
	RegisterDataValidator("conversation.markChat", MarkReadValidator{})
}

// ==================== conversation.chat ====================

// ChatSendMsg conversation.chat 的 Data 里嵌套的 msg，对应线上报文 data.msg
// mapstructure 标签必须与客户端 JSON key 逐字一致：pkg/mapstructure 的 MatchName 只按
// 「精确相等 / snake_case 归一化 / 大小写不敏感」匹配，标签缺失仍可能对不上，字段会被静默丢弃
type ChatSendMsg struct {
	MType   int    `mapstructure:"m_type" validate:"oneof=0"`           // 消息类型：0=文本，0 是合法值，不能用 required
	Content string `mapstructure:"content" validate:"required,max=500"` // 消息内容，最长500
}

// ChatSendReq conversation.chat 方法的 Data 请求结构体
type ChatSendReq struct {
	ConversationId string       `mapstructure:"conversation_id" validate:"omitempty"`    // 会话ID，为空由服务端生成
	ChatType       int          `mapstructure:"chat_type" validate:"required,oneof=1 2"` // 1:群聊 2:私聊
	RecvId         string       `mapstructure:"recv_id" validate:"required"`             // 接收者ID
	Msg            *ChatSendMsg `mapstructure:"msg" validate:"required"`                 // 用指针：validator 对非指针嵌套结构体不会报 required，msg 整体缺失就会被放过
}

// ChatSendValidator conversation.chat 的 Data 验证器
type ChatSendValidator struct{}

func (ChatSendValidator) Validate(data interface{}) error {
	req := &ChatSendReq{}
	if err := mapstructure.Decode(data, req); err != nil {
		return fmt.Errorf("data decode failed: %w", err)
	}
	return validate.Struct(req)
}

// ==================== conversation.markChat ====================

// MarkReadReq conversation.markChat 方法的 Data 请求结构体
type MarkReadReq struct {
	ChatType       int      `mapstructure:"chat_type" validate:"required,oneof=1 2"`         // 1:群聊 2:私聊
	RecvId         string   `mapstructure:"recv_id" validate:"required"`                     // 接收者ID
	ConversationId string   `mapstructure:"conversation_id" validate:"omitempty"`            // 会话ID
	MsgIds         []string `mapstructure:"msg_ids" validate:"required,min=1,dive,required"` // 消息ID列表，至少1个
}

// MarkReadValidator conversation.markChat 的 Data 验证器
type MarkReadValidator struct{}

func (MarkReadValidator) Validate(data interface{}) error {
	req := &MarkReadReq{}
	if err := mapstructure.Decode(data, req); err != nil {
		return fmt.Errorf("data decode failed: %w", err)
	}
	return validate.Struct(req)
}
