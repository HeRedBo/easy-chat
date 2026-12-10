package websocket

import (
	"encoding/json"
	"net/url"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/zeromicro/go-zero/core/logx"
)

type Client interface {
	Close() error
	Send(v any) error
}

type client struct {
	*websocket.Conn
	host string
	opt  dialOption
	mu   sync.Mutex // 添加互斥锁
}

func NewClient(host string, opts ...DialOptions) Client {
	opt := newDailOptions(opts...)

	c := client{
		Conn: nil,
		host: host,
		opt:  opt,
	}

	conn, err := c.dial()
	if err != nil {
		panic(err)
	}

	c.Conn = conn
	// 服务端会定时发 Ping，必须持续读才能让它收到 Pong，否则连接会被当成死连接踢掉
	go c.readLoop(conn)
	return &c
}

// readLoop 只消费服务端下发的帧（含 Ping 控制帧），读到错误即说明连接不可用
func (c *client) readLoop(conn *websocket.Conn) {
	for {
		_, data, err := conn.ReadMessage()
		if err != nil {
			_ = conn.Close()
			return
		}

		var msg Message
		if err := json.Unmarshal(data, &msg); err != nil {
			continue
		}
		if msg.FrameType == FrameErr {
			logx.Errorf("ws server rejected message, id: %s, method: %s, err: %v", msg.Id, msg.Method, msg.Data)
		}
	}
}

func (c *client) dial() (*websocket.Conn, error) {
	u := url.URL{Scheme: "ws", Host: c.host, Path: c.opt.pattern}
	conn, _, err := websocket.DefaultDialer.Dial(u.String(), c.opt.header)
	return conn, err
}

func (c *client) Send(v any) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	err = c.write(data)
	if err == nil {
		return nil
	}
	// 再增加一个重连发送
	oldConn := c.Conn
	conn, err := c.dial()
	if err != nil {
		return err
	}
	if oldConn != nil {
		// 旧连接已不可用，关掉后其读循环自行退出
		_ = oldConn.Close()
	}
	c.Conn = conn
	go c.readLoop(conn)
	return c.write(data)
}

// write 每次写前都设写超时：写阻塞会长时间占住 gorilla 的写锁，
// 服务端 Ping 对应的 Pong 也会写不出去，连接会静默变成死连接
func (c *client) write(data []byte) error {
	if err := c.SetWriteDeadline(time.Now().Add(defaultWriteWait)); err != nil {
		return err
	}
	return c.WriteMessage(websocket.TextMessage, data)
}
