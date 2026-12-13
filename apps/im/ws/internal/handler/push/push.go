package push

import (
	"github.com/HeRedBo/easy-chat/apps/im/ws/internal/svc"
	"github.com/HeRedBo/easy-chat/apps/im/ws/websocket"
	"github.com/HeRedBo/easy-chat/apps/im/ws/ws"
	"github.com/HeRedBo/easy-chat/pkg/constants"
	"github.com/HeRedBo/easy-chat/pkg/mapstructure"
)

func Push(svc *svc.ServiceContext) websocket.HandlerFunc {
	return func(srv *websocket.Server, conn *websocket.Conn, msg *websocket.Message) {
		var data ws.Push

		// 使用公共包的 Decode 函数
		if err := mapstructure.Decode(msg.Data, &data); err != nil {
			_ = srv.Send(websocket.NewErrMessage("", err), conn)
			return
		}

		_ = Deliver(srv, &data)
	}
}

// Deliver 按 ChatType 把推送内容投递给本进程存活的连接，供 push 帧入口与 msgPush 消费者复用。
// 目标不在本机是正常路径（广播消费时每个节点都会拿到全量消息），静默跳过。
func Deliver(srv *websocket.Server, data *ws.Push) error {
	// 发送的目标
	switch data.ChatType {
	case constants.SingleChatType:
		return single(srv, data, data.RecvId)
	case constants.GroupChatType:
		return group(srv, data)
	}
	return nil
}

func single(srv *websocket.Server, data *ws.Push, recvId string) error {
	rconn := srv.GetConn(recvId)
	if rconn == nil {
		// todo: 目标离线
		return nil
	}
	srv.Infof("push msg %v", data)
	return srv.Send(websocket.NewMessage(data.SendId, &ws.Chat{
		ConversationId: data.ConversationId,
		ChatType:       data.ChatType,
		SendTime:       data.SendTime,
		MsgKind:        data.MsgKind,
		Msg: ws.Msg{
			MType:       data.MType,
			Content:     data.Content,
			MsgId:       data.MsgId,
			ReadRecords: data.ReadRecords,
		},
	}), rconn)
}

// 基于并发发送
func group(srv *websocket.Server, data *ws.Push) error {
	for _, id := range data.RecvIds {
		func(id string) {
			srv.Schedule(func() {
				err := single(srv, data, id)
				if err != nil {
					return
				}
			})
		}(id)
	}
	return nil
}
