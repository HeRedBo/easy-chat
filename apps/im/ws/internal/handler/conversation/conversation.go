package conversation

import (
	"time"

	"github.com/HeRedBo/easy-chat/apps/im/ws/internal/svc"
	"github.com/HeRedBo/easy-chat/apps/im/ws/websocket"
	"github.com/HeRedBo/easy-chat/apps/im/ws/ws"
	"github.com/HeRedBo/easy-chat/apps/task/mq/mq"
	"github.com/HeRedBo/easy-chat/pkg/constants"
	"github.com/HeRedBo/easy-chat/pkg/wuid"
	"github.com/mitchellh/mapstructure"
)

// Chat 针对用户处理的消息
func Chat(srvCtx *svc.ServiceContext) websocket.HandlerFunc {
	return func(srv *websocket.Server, conn *websocket.Conn, msg *websocket.Message) {
		var data ws.Chat
		if err := mapstructure.Decode(msg.Data, &data); err != nil {
			_ = srv.Send(websocket.NewErrMessage(msg.Id, err), conn)
			return
		}

		if data.ConversationId == "" {
			switch data.ChatType {
			case constants.SingleChatType:
				userId := srv.GetUser(conn)
				data.ConversationId = wuid.CombineId(data.RecvId, userId)
			case constants.GroupChatType:
				data.ConversationId = data.RecvId
			}
		}

		err := srvCtx.MsgChatTransfer.Push(&mq.MsgChatTransfer{
			ChatType:       data.ChatType,
			ConversationId: data.ConversationId,
			SendId:         conn.Uid,
			RecvId:         data.RecvId,
			MType:          data.MType,
			Content:        data.Content,
			SendTime:       time.Now().UnixNano(),
		})

		if err != nil {
			err := srv.Send(websocket.NewErrMessage(msg.Id, err), conn)
			if err != nil {
				return
			}
		}

		//// 处理私聊信息
		//switch data.ChatType {
		//case constants.SingleChatType:
		//	err := logic.NewConversation(context.Background(), srv, srvCtx).SingleChat(&data, conn.Uid)
		//	if err != nil {
		//		err = srv.Send(websocket.NewErrMessage(err), conn)
		//		return
		//	}
		//
		//	err = srv.SendByUserId(websocket.NewMessage(conn.Uid, ws.Chat{
		//		ConversationId: data.ConversationId,
		//		ChatType:       data.ChatType,
		//		SendId:         conn.Uid,
		//		RecvId:         data.RecvId,
		//		SendTime:       time.Now().UnixMilli(),
		//		Msg:            data.Msg,
		//	}), data.RecvId)
		//	if err != nil {
		//		return
		//	}
		//}

	}
}

func MarkRead(srvCtx *svc.ServiceContext) websocket.HandlerFunc {
	return func(srv *websocket.Server, conn *websocket.Conn, msg *websocket.Message) {
		// 标记未读处理
		var data ws.MarkRead
		if err := mapstructure.Decode(msg.Data, &data); err != nil {
			err := srv.Send(websocket.NewErrMessage(msg.Id, err), conn)
			if err != nil {
				return
			}
			return
		}

		err := srvCtx.MsgReadChatTransfer.Push(&mq.MsgMarkRead{
			ChatType:       data.ChatType,
			ConversationId: data.ConversationId,
			SendId:         conn.Uid,
			RecvId:         data.RecvId,
			MsgIds:         data.MsgIds,
		})

		if err != nil {
			err := srv.Send(websocket.NewErrMessage(msg.Id, err), conn)
			if err != nil {
				return
			}
		}
	}
}
