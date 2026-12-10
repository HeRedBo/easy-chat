package validator_test

// 注意：本文件使用外部测试包 validator_test。
// websocket 包依赖 validator 包，若用 package validator 会产生 import cycle。

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/HeRedBo/easy-chat/apps/im/ws/validator"
	"github.com/HeRedBo/easy-chat/apps/im/ws/websocket"
	"github.com/HeRedBo/easy-chat/pkg/mapstructure"
)

// chatFrame 客户端真实发送的 conversation.chat 完整帧（群聊，m_type=0 文本）
const chatFrame = `{"id":"1111","frame_type":0,"method":"conversation.chat","data":{"chat_type":1,"recv_id":"0x0000002000000001","msg":{"m_type":0,"content":"老师好啊 所有人好啊 同志们 我来了 "}}}`

// markReadFrame 文档中的 conversation.markChat 正常帧
const markReadFrame = `{"id":"client_msg_003","frame_type":0,"method":"conversation.markChat","data":{"chat_type":2,"recv_id":"user_10087","conversation_id":"user_10086_user_10087","msg_ids":["67f8a1b2c3d4e5f6a7b8c9d0"]}}`

// decodeFrame 模拟 websocket.Server.handlerConn 的解码路径：
// 原始 JSON → websocket.Message，Data 落在 interface{} 里（实际是 map[string]interface{}）。
// 必须从 JSON 起测，直接构造结构体会绕过 Data 这一层的类型转换问题。
func decodeFrame(t *testing.T, raw string) *websocket.Message {
	t.Helper()

	var msg websocket.Message
	if err := json.Unmarshal([]byte(raw), &msg); err != nil {
		t.Fatalf("unmarshal frame failed: %v", err)
	}
	return &msg
}

func TestValidatorValidateRawFrames(t *testing.T) {
	// content 501 字符：max=500 必须拦住
	longContentFrame := fmt.Sprintf(
		`{"id":"1111","frame_type":0,"method":"conversation.chat","data":{"chat_type":1,"recv_id":"0x0000002000000001","msg":{"m_type":0,"content":%q}}}`,
		strings.Repeat("a", 501),
	)

	tests := []struct {
		name       string
		raw        string
		wantErr    bool
		errContain string // 非空时校验错误信息需包含该子串（大小写不敏感）
	}{
		{
			name:    "conversation.chat 客户端完整帧 m_type=0 通过",
			raw:     chatFrame,
			wantErr: false,
		},
		{
			name:    "conversation.chat 私聊显式带 conversation_id/send_id 通过",
			raw:     `{"id":"1111","frame_type":0,"method":"conversation.chat","data":{"conversation_id":"0x0000002000000001_0x0000002000000002","chat_type":2,"send_id":"0x0000002000000002","recv_id":"0x0000002000000001","msg":{"m_type":0,"content":"老师好啊 所有人好啊 同志们 我来了 "}}}`,
			wantErr: false,
		},
		{
			name:    "conversation.chat chat_type=2 私聊 通过",
			raw:     strings.Replace(chatFrame, `"chat_type":1`, `"chat_type":2`, 1),
			wantErr: false,
		},
		{
			name:       "conversation.chat 缺少 data.msg 报错",
			raw:        `{"id":"1111","frame_type":0,"method":"conversation.chat","data":{"chat_type":1,"recv_id":"0x0000002000000001"}}`,
			wantErr:    true,
			errContain: "msg",
		},
		{
			name:    "conversation.chat content 501 字符 报错",
			raw:     longContentFrame,
			wantErr: true,
		},
		{
			name:    "conversation.chat chat_type=0 报错",
			raw:     strings.Replace(chatFrame, `"chat_type":1`, `"chat_type":0`, 1),
			wantErr: true,
		},
		{
			name:    "conversation.chat chat_type=3 报错",
			raw:     strings.Replace(chatFrame, `"chat_type":1`, `"chat_type":3`, 1),
			wantErr: true,
		},
		{
			name:    "conversation.chat m_type=1 非文本 报错",
			raw:     strings.Replace(chatFrame, `"m_type":0`, `"m_type":1`, 1),
			wantErr: true,
		},
		{
			name:    "conversation.chat content 为空 报错",
			raw:     strings.Replace(chatFrame, `"content":"老师好啊 所有人好啊 同志们 我来了 "`, `"content":""`, 1),
			wantErr: true,
		},
		{
			name:    "conversation.markChat 正常请求 通过",
			raw:     markReadFrame,
			wantErr: false,
		},
		{
			name:    "conversation.markChat 缺少 msg_ids 报错",
			raw:     `{"id":"client_msg_004","frame_type":0,"method":"conversation.markChat","data":{"chat_type":2,"recv_id":"user_10087","conversation_id":"user_10086_user_10087"}}`,
			wantErr: true,
		},
	}

	v := validator.NewValidator()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := v.Validate(decodeFrame(t, tt.raw))

			if !tt.wantErr {
				if err != nil {
					t.Fatalf("期望校验通过，实际失败: %v", err)
				}
				return
			}

			if err == nil {
				t.Fatalf("期望校验失败，实际通过")
			}
			if tt.errContain != "" {
				if got := strings.ToLower(err.Error()); !strings.Contains(got, strings.ToLower(tt.errContain)) {
					t.Fatalf("错误信息未包含 %q，实际: %v", tt.errContain, err)
				}
			}
		})
	}
}

// TestChatSendReqDecodeFromRawJSON 直接断言解码结果本身：
// 校验通过只能说明"有值"，这里要证明每个字段真的落到了结构体上。
func TestChatSendReqDecodeFromRawJSON(t *testing.T) {
	msg := decodeFrame(t, chatFrame)

	req := &validator.ChatSendReq{}
	if err := mapstructure.Decode(msg.Data, req); err != nil {
		t.Fatalf("decode failed: %v", err)
	}

	if req.ChatType != 1 {
		t.Errorf("ChatType = %d, want 1", req.ChatType)
	}
	if req.RecvId != "0x0000002000000001" {
		t.Errorf("RecvId = %q, want %q", req.RecvId, "0x0000002000000001")
	}
	if req.ConversationId != "" {
		t.Errorf("ConversationId = %q, want empty", req.ConversationId)
	}
	if req.Msg == nil {
		t.Fatal("Msg = nil, want non-nil")
	}
	if req.Msg.MType != 0 {
		t.Errorf("Msg.MType = %d, want 0", req.Msg.MType)
	}
	if want := "老师好啊 所有人好啊 同志们 我来了 "; req.Msg.Content != want {
		t.Errorf("Msg.Content = %q, want %q", req.Msg.Content, want)
	}
}

func TestNewErrMessageCarriesId(t *testing.T) {
	t.Run("id 被回填到错误帧", func(t *testing.T) {
		errMsg := websocket.NewErrMessage("1111", errors.New("boom"))
		if errMsg.Id != "1111" {
			t.Fatalf("Id = %q, want %q", errMsg.Id, "1111")
		}
		if errMsg.FrameType != websocket.FrameErr {
			t.Fatalf("FrameType = %d, want %d", errMsg.FrameType, websocket.FrameErr)
		}
	})
}
