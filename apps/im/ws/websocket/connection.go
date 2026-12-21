package websocket

import (
	"net/http"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

type Conn struct {
	*websocket.Conn
	s   *Server
	Uid string

	// writeMu 串行化网络写，gorilla 不允许并发写
	writeMu sync.Mutex
	// closeOnce 保证 close(done) 与关 socket 只执行一次，读超时和业务主动关可能同时到达
	closeOnce sync.Once
	// logCloseOnce 只用于关闭日志去重：心跳写失败与读循环报错可能先后触发同一连接的关闭
	logCloseOnce sync.Once

	// 消息队列
	messageMu      sync.Mutex
	readMessages   []*Message
	readMessageSeq map[string]*Message

	ackQueue  chan *Message
	clientAck chan *Message

	message chan *Message

	done chan struct{}
}

func NewConn(s *Server, w http.ResponseWriter, r *http.Request) *Conn {

	c, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		s.Errorf("upgrader err %v", err)
		return nil
	}

	conn := &Conn{
		Conn:           c,
		s:              s,
		done:           make(chan struct{}),
		ackQueue:       make(chan *Message, 64),
		clientAck:      make(chan *Message, 64),
		message:        make(chan *Message, 1),
		readMessageSeq: make(map[string]*Message),
	}

	// 建连后先挂读超时，PongWait 内收不到任何数据（含 Pong）就判定对端已失联
	if err := conn.SetReadDeadline(time.Now().Add(defaultPongWait)); err != nil {
		s.Errorf("set read deadline err %v", err)
		_ = c.Close()
		return nil
	}

	// 每个 Pong 续期一次读超时，只有真的在回 Pong 的连接才不会被关掉
	conn.SetPongHandler(func(string) error {
		return conn.SetReadDeadline(time.Now().Add(defaultPongWait))
	})

	// 定时给客户端发 Ping，驱动它回 Pong
	go conn.keepalive()
	return conn
}

func (c *Conn) WriteMessage(messageType int, p []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()

	// 慢客户端不能把写协程永久挂住，每次写都给一个上限
	if err := c.SetWriteDeadline(time.Now().Add(defaultWriteWait)); err != nil {
		return err
	}
	if err := c.Conn.WriteMessage(messageType, p); err != nil {
		// gorilla 写超时后会永久置住 writeErr，此后该连接所有写（含 Ping）都失败，
		// 只能走关闭路径；Close 不碰 writeMu，持锁关闭不会死锁
		c.s.closeWithReason(c, c.s.GetUser(c), "写消息失败", err)
		return err
	}
	return nil
}

func (c *Conn) Close() error {
	var err error
	c.closeOnce.Do(func() {
		close(c.done)
		err = c.Conn.Close()
	})
	return err
}

// 将消息记录到队列中
func (c *Conn) appendMsgMq(msg *Message) {
	c.messageMu.Lock()
	defer c.messageMu.Unlock()

	// 读队列
	if m, ok := c.readMessageSeq[msg.Id]; ok {
		// 客户端可能重复发送了消息， 或者收到了ack消息
		if len(c.readMessages) == 0 {
			// 数据已经被处理，顾属于重复处理
			return
		}

		if m.Id != msg.Id || m.AckSeq >= msg.AckSeq {
			// 数据处理已经存在，顾属于重复处理
			// ack 的消息内容还是一致或最大接收的序号说明也是重复了
			return
		}

		// 等于最新的消息
		c.readMessageSeq[msg.Id] = msg
		return
	}

	// 因为意外发送ack消息 直接过滤
	if msg.FrameType == FrameAck || msg.FrameType == FramePing || msg.Id == "" {
		return
	}

	c.readMessages = append(c.readMessages, msg)
	c.readMessageSeq[msg.Id] = msg
}

// keepalive 定时发 Ping 控制帧，对端回 Pong 才算活着。
// 对端不回 Pong 时读循环会先被读超时打断并走关闭路径，这里只兜住写失败的情况。
func (c *Conn) keepalive() {
	ticker := time.NewTicker(defaultPingInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			// WriteControl 允许与其他写并发，故不占用 writeMu
			if err := c.WriteControl(websocket.PingMessage, nil, time.Now().Add(defaultWriteWait)); err != nil {
				c.s.closeWithReason(c, c.s.GetUser(c), "ping 写失败", err)
				return
			}
		case <-c.done:
			return
		}
	}
}
