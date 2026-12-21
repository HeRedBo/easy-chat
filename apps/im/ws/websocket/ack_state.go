package websocket

import "time"

type inflightAck struct {
	msg        *Message
	actTime    time.Time // 首次发确认的时间,用于判断总超时
	lastSendAt time.Time // 最近一次发送的确认时间, 用于判断重发
	confirmed  bool      // 客户端已确认
}

type ackState struct {
	order    []*inflightAck          // 按到达顺序保存，保证业务投递顺序
	inflight map[string]*inflightAck // id 到在途记录，精确匹配客户端确认
}

func NewAckState() *ackState {
	return &ackState{inflight: make(map[string]*inflightAck)}
}

// add 登记一条在途消息，同一个 id 已在途时 放回 fale (消息重复)
func (st *ackState) add(msg *Message, now time.Time) (*inflightAck, bool) {

	if msg == nil || msg.Id == "" {
		return nil, false // 状态不变量：在途消息必须有 id
	}

	if _, ok := st.inflight[msg.Id]; ok {
		return nil, false
	}

	entry := &inflightAck{msg: msg, actTime: now, lastSendAt: now}
	st.inflight[msg.Id] = entry
	st.order = append(st.order, entry)
	return entry, true
}

// confirm 按ID 匹配客户端匹配 命中切序号大于才有效
func (st *ackState) confirm(ack *Message) bool {
	if ack == nil || ack.Id == "" {
		return false
	}

	entry, ok := st.inflight[ack.Id]
	if !ok || entry.confirmed {
		return false //查不到 或已经确认过 重复确认 过期确认
	}

	if ack.AckSeq <= entry.msg.AckSeq {
		return false // 序号没有变大 ， 重复确认
	}
	entry.confirmed = true
	return true
}

func (st *ackState) popConfirmed() []*Message {
	var out []*Message
	for len(st.order) > 0 && st.order[0].confirmed {
		entry := st.order[0]
		st.order = st.order[1:]
		delete(st.inflight, entry.msg.Id)
		out = append(out, entry.msg)
	}
	return out
}

func (st *ackState) remove(id string) {
	delete(st.inflight, id)
	for i, entry := range st.order {
		if entry.msg.Id == id {
			st.order = append(st.order[:i], st.order[i+1:]...)
			return
		}
	}
}
