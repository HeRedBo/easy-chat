package msgTransfer

import (
	"context"

	"github.com/HeRedBo/easy-chat/apps/im/ws/ws"
	"github.com/HeRedBo/easy-chat/apps/social/rpc/socialclient"
	"github.com/HeRedBo/easy-chat/apps/task/mq/internal/svc"
	"github.com/HeRedBo/easy-chat/apps/task/mq/mq"
	"github.com/HeRedBo/easy-chat/pkg/constants"
	"github.com/zeromicro/go-zero/core/logx"
)

type BaseMsgTransfer struct {
	logx.Logger
	svcCtx *svc.ServiceContext
}

func NewBaseMsgTransfer(svc *svc.ServiceContext) *BaseMsgTransfer {
	return &BaseMsgTransfer{
		Logger: logx.WithContext(context.Background()),
		svcCtx: svc,
	}
}

func (m *BaseMsgTransfer) Transfer(ctx context.Context, data *ws.Push) error {
	var err error
	switch data.ChatType {
	case constants.SingleChatType:
		err = m.single(ctx, data)
	case constants.GroupChatType:
		err = m.group(ctx, data)
	}
	return err
}

func (m *BaseMsgTransfer) single(ctx context.Context, data *ws.Push) error {
	// 出口由「直连 im/ws」改为写 msgPush，由各 ws 节点各自消费投递
	return m.svcCtx.MsgPush.Push(newMsgPush(data))
}

func (m *BaseMsgTransfer) group(ctx context.Context, data *ws.Push) error {
	// 查询群用户
	res, err := m.svcCtx.Social.GroupUsers(ctx, &socialclient.GroupUsersReq{
		GroupId: data.RecvId,
	})
	if err != nil {
		return err
	}

	data.RecvIds = make([]string, 0, len(res.List))
	for _, member := range res.List {
		if member.UserId == data.SendId {
			continue
		}
		data.RecvIds = append(data.RecvIds, member.UserId)
	}
	// 群成员已查好并填进 RecvIds，同样改走 msgPush
	return m.svcCtx.MsgPush.Push(newMsgPush(data))
}

// newMsgPush 把 ws.Push 的推送语义转成 Kafka 消息体，字段一一对应，不改任何业务含义
func newMsgPush(data *ws.Push) *mq.MsgPush {
	return &mq.MsgPush{
		ConversationId: data.ConversationId,
		ChatType:       data.ChatType,
		SendId:         data.SendId,
		RecvId:         data.RecvId,
		RecvIds:        data.RecvIds,
		MType:          data.MType,
		MsgId:          data.MsgId,
		MsgKind:        data.MsgKind,
		ContentType:    data.ContentType,
		Content:        data.Content,
		SendTime:       data.SendTime,
		ReadRecords:    data.ReadRecords,
	}
}
