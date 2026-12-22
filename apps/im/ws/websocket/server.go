package websocket

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/HeRedBo/easy-chat/apps/im/ws/validator"
	"github.com/gorilla/websocket"
	"github.com/zeromicro/go-zero/core/logx"
	"github.com/zeromicro/go-zero/core/threading"
)

// AckType 应答信号类型
type AckType int

const (
	// NoAck 不进行ack确认
	NoAck AckType = iota
	// OnlyAck 只回-两次通信
	OnlyAck
	// RigorAck 严格 - 三次通信
	RigorAck
)

func (t AckType) Tostring() string {
	switch t {
	case OnlyAck:
		return "OnlyAck"
	case RigorAck:
		return "RigorAck"
	default:
		return "NoAck"
	}
}

type Server struct {
	sync.RWMutex

	opt *serverOption
	*threading.TaskRunner

	authentication Authentication
	routes         map[string]HandlerFunc
	validator      *validator.Validator
	addr           string

	connToUser map[*Conn]string
	userToConn map[string]*Conn

	upgrader websocket.Upgrader

	httpSrv  *http.Server // 新增：持有实例才能 Shutdown
	stopOnce sync.Once    // 新增：信号 goroutine 和 defer 可能各调一次

	logx.Logger
}

func NewServer(addr string, opts ...ServerOptions) *Server {
	opt := NewServerOption(opts...)

	s := &Server{
		addr:           addr,
		authentication: opt.Authentication,
		validator:      validator.NewValidator(),

		connToUser: make(map[*Conn]string),
		userToConn: make(map[string]*Conn),
		routes:     make(map[string]HandlerFunc),
		upgrader:   websocket.Upgrader{},
		Logger:     logx.WithContext(context.Background()),
		opt:        &opt,
		TaskRunner: threading.NewTaskRunner(opt.concurrency),
	}

	// 构造期就把 http.Server 建好：Start/Stop 都只读该字段，跨 goroutine 写消失。
	// 用独立 mux 而不是 http.DefaultServeMux，避免同进程第二次 NewServer 时
	// http.HandleFunc("/ws", ...) 重复注册直接 panic
	mux := http.NewServeMux()
	mux.HandleFunc("/ws", s.ServerWs)
	s.httpSrv = &http.Server{Addr: addr, Handler: mux}

	return s
}

func (s *Server) ServerWs(w http.ResponseWriter, r *http.Request) {

	defer func() {
		if err := recover(); err != nil {
			s.Errorf("server handler ws recover err : %v", err)
		}
	}()

	// 添加鉴权
	if !s.authentication.Auth(w, r) {
		s.Infof("Websocket server authentication failed")
		_, err := w.Write([]byte("authentication failed"))
		if err != nil {
			s.Errorf("server handler ws write err : %v", err)
			return
		}
		return
	}

	conn := NewConn(s, w, r)
	if conn == nil {
		return
	}

	//conn, err := s.upgrader.Upgrade(w, r, nil)
	//if err != nil {
	//	s.Error("upgrader.Upgrade err: %v", err)
	//}

	// 添加连接记录, 会有并发问题
	s.addConn(conn, r)
	//  读取信息，完成请求，还需建立连接
	go s.handlerConn(conn)
}

func (s *Server) addConn(conn *Conn, req *http.Request) {

	uid := s.authentication.UserId(req)

	s.RWMutex.Lock()
	// 同一账号重复登录：先把旧连接从两张路由表捅掉，
	// 否则旧连接退出时会按 uid 把新连接的路由项反向删掉
	old := s.userToConn[uid]
	if old != nil && old != conn {
		delete(s.connToUser, old)
		delete(s.userToConn, uid)
	}
	s.connToUser[conn] = uid
	s.userToConn[uid] = conn
	s.RWMutex.Unlock()

	// 路由表摘干净后再关旧连接，避免持锁做 socket 关闭；uid 直接传入，因为表里已经查不到了
	if old != nil && old != conn {
		s.closeWithReason(old, uid, "重复登录被新连接替换", nil)
	}
}

// 根据连接对象执行任务
func (s *Server) handlerConn(conn *Conn) {

	conn.Uid = s.GetUser(conn)
	// 处理写
	go s.handlerWrite(conn)

	if s.opt.ack != NoAck {
		// 接受确认消息
		go s.readAck(conn)
	}

	// 5. 循环读取客户端消息
	for {
		// 读协程会被业务背压短暂卡住（等 handlerWrite 腾出队列），所以每轮读都重新计时：
		// 语义是「本次等待入站数据的上限」，不是「距上次 Pong 的上限」
		if err := conn.SetReadDeadline(time.Now().Add(defaultPongWait)); err != nil {
			s.closeWithReason(conn, s.GetUser(conn), "设置读超时失败", err)
			return
		}

		// 读取消息（类型：文本/二进制/Ping/Pong/Close）
		_, msg, err := conn.ReadMessage()
		if err != nil {
			// 读超时 = PongWait 内没等到 Pong；其余多是对端发 Close 或网络断开。
			// 读超时后 gorilla 的连接状态不可恢复，只能走关闭路径
			reason := "对端关闭"
			var netErr net.Error
			if errors.As(err, &netErr) && netErr.Timeout() {
				reason = "pong 超时"
			}
			s.closeWithReason(conn, s.GetUser(conn), reason, err)
			return
		}

		// TODO 给客户端一个 ack
		// 请求信息
		var message Message
		err = json.Unmarshal(msg, &message)
		if err != nil {
			s.Errorf("json unmarshal err %v, msg %v", err, string(msg))
			// 反序列化失败时可能拿不到请求id，传空字符串
			_ = s.Send(NewErrMessage("", err), conn)
			continue
		}

		// 数据验证
		if err := s.validator.Validate(&message); err != nil {
			s.Errorf("message validate err: %v", err)
			_ = s.Send(NewErrMessage(message.Id, err), conn)
			continue
		}

		if s.isAck(&message) {
			if message.Id == "" {
				s.Errorf("message ack frame missing id, frame_type %v", message.FrameType)
				continue
			}
			if message.FrameType == FrameAck {
				if s.opt.ack != RigorAck {
					continue
				}
				select {
				case conn.clientAck <- &message:
				case <-conn.done:
					return
				}
				continue
			}

			select {
			case conn.ackQueue <- &message:
			case <-conn.done:
				return
			}
			continue

			// 将消息添加到队列中
			// s.Infof("conn message wirte in msgMq %v", message)
			// conn.appendMsgMq(&message)
		} else {
			// 连接关闭后 handlerWrite 不再消费队列，必须能退出，否则读协程永久阻塞
			select {
			case conn.message <- &message:
			case <-conn.done:
				return
			}
		}
	}
}

func (s *Server) isAck(message *Message) bool {
	if message == nil {
		return s.opt.ack != NoAck
	}
	return s.opt.ack != NoAck && message.FrameType != FrameNoAck && message.FrameType != FramePing && message.Id != ""
}

func (s *Server) readAck(conn *Conn) {
	switch s.opt.ack {
	case OnlyAck:
		s.readAckOnly(conn)
	case RigorAck:
		s.readAckRigorAck(conn)
	}

}

func (s *Server) readAckOnly(conn *Conn) {
	st := NewAckState()
	for {
		select {
		case <-conn.done:
			return
		case msg := <-conn.ackQueue:
			entry, ok := st.add(msg, time.Now())
			if !ok {
				s.Errorf("message ack only add fail mid %v", msg.Id)
				continue // 同一个ID 已在途 ，重复消息丢弃
			}
			// 发送消息
			if err := s.Send(&Message{
				FrameType: FrameAck,
				AckSeq:    msg.AckSeq + 1,
				Id:        msg.Id,
			}, conn); err != nil {
				return
			}
			entry.confirmed = true
			if !s.deliverConfirmed(conn, st) {
				return
			}
		}
	}
}

func (s *Server) readAckRigorAck(conn *Conn) {
	st := NewAckState()
	ticker := time.NewTicker(defaultAckSweepInterval)
	defer ticker.Stop()

	for {
		select {
		case <-conn.done:
			return
		case msg := <-conn.ackQueue:
			now := time.Now()
			if _, ok := st.add(msg, now); !ok {
				s.Errorf("message ack rigor add fail mid %v", msg.Id)
				continue // 同一个ID 已在途 ，重复消息丢弃
			}

			msg.AckSeq = 1
			msg.AckTime = now
			// 理解发送确认消息
			if err := s.Send(&Message{
				FrameType: FrameAck,
				AckSeq:    msg.AckSeq,
				Id:        msg.Id,
			}, conn); err != nil {
				return
			}
		case ack := <-conn.clientAck:
			if !st.confirm(ack) {
				continue // 重复
			}
			if !s.deliverConfirmed(conn, st) {
				return
			}
		case <-ticker.C:
			if !s.sweepInflight(conn, st) {
				return
			}
			// 队首可能超时被移除，后面已确认的消息要跟着投递
			if !s.deliverConfirmed(conn, st) {
				return
			}
		}

	}
}

func (s *Server) deliverConfirmed(conn *Conn, st *ackState) bool {
	for _, msg := range st.popConfirmed() {
		select {
		case conn.message <- msg:
		case <-conn.done:
			return false
		}
	}
	return true
}

// sweepInflight 检查 在途消息，超时未处理信息丢弃 到重发间隔的重新发确认 返回false 表示 连接已关闭
func (s *Server) sweepInflight(conn *Conn, st *ackState) bool {
	now := time.Now()
	var expired []string
	var resend []*inflightAck

	for _, entry := range st.order {

		if entry.confirmed {
			continue
		}
		if now.Sub(entry.actTime) >= s.opt.actTimeout {
			expired = append(expired, entry.msg.Id)
			s.Errorf("message ack rigorAck fail mid %v because timeout", entry.msg.Id)
			continue
		}
		if now.Sub(entry.lastSendAt) >= defaultAckRetryInterval {
			resend = append(resend, entry)
		}
	}

	//删除过数据
	for _, id := range expired {
		st.remove(id)
	}

	// 重发数据
	for _, entry := range resend {
		if err := s.Send(&Message{
			FrameType: FrameAck,
			AckSeq:    entry.msg.AckSeq,
			Id:        entry.msg.Id,
		}, conn); err != nil {
			return false
		}
		entry.lastSendAt = now
	}
	return true

}

func (s *Server) readAckOld(conn *Conn) {

	for {
		select {
		case <-conn.done:
			// 关闭了链接
			s.Infof("close messsage ack uid %v", conn.Uid)
			return
		default:
		}

		conn.messageMu.Lock()

		if len(conn.readMessages) == 0 {
			conn.messageMu.Unlock()
			// 没有消息可以睡 100 毫秒 -- 让程序缓一缓
			time.Sleep(time.Millisecond * 100)
			continue
		}

		// 取出队列中的第一个数据
		message := conn.readMessages[0]
		// 根据ack 的确认策略选择合适得处理方式
		switch s.opt.ack {
		case OnlyAck:
			err := s.Send(&Message{
				FrameType: FrameAck,
				AckSeq:    message.AckSeq + 1,
				Id:        message.Id,
			}, conn)
			if err != nil {
				conn.messageMu.Unlock()
				return
			}
			// 只回答 向客户端发送 ack
			conn.readMessages = conn.readMessages[1:]
			conn.messageMu.Unlock()
			conn.message <- message
			s.Infof("message ack onlyAck send success mid %v", message.Id)
		case RigorAck:
			// 先回
			if message.AckSeq == 0 {
				//还未发送过确认信息
				conn.readMessages[0].AckSeq++
				conn.readMessages[0].AckTime = time.Now()
				err := s.Send(&Message{
					FrameType: FrameAck,
					AckSeq:    message.AckSeq,
					Id:        message.Id,
				}, conn)
				if err != nil {
					conn.messageMu.Unlock()
					return
				}
				conn.messageMu.Unlock()
				s.Infof("message ack rigorAck send  mid %v seq %v, time %v", message.Id, message.AckSeq, message.AckTime.Unix())
				continue
			}
			// 1. 客户端返回结果，再一次确认
			// 2. 客户端没有确认，考虑是否超过了ack的确认时间
			// 2.1 未超过，重新发送
			// 2.2 超过结束确认

			// 1.客户端返回结果,在一次确认
			// 得到客户端你的序号
			msgSeq := conn.readMessageSeq[message.Id]
			if msgSeq.AckSeq > message.AckSeq {
				// 客户端确认成功， 可以处理业务了
				conn.readMessages = conn.readMessages[1:]
				conn.messageMu.Unlock()
				conn.message <- message
				s.Infof("message ack rigorAck success mid %v ", message.Id)
				continue
			}

			// 很显然没有处理成功，先看看有没有超时
			// 2. 客户端没有确认，考虑是否超过了ack的确认时间
			val := s.opt.actTimeout - time.Since(msgSeq.AckTime)
			if !message.AckTime.IsZero() && val <= 0 {
				// TODO 超时了 可以选择断开与客户端连接，实际具体细节仍需要自己结合业务完善，此选择放弃该消息
				s.Errorf("message ack rigorAck fail mid %v  time %v because timeout", message.Id, message.AckTime)
				// 2.2 超过结束确认
				delete(conn.readMessageSeq, message.Id)
				conn.readMessages = conn.readMessages[1:]
				conn.messageMu.Unlock()
				continue
			}
			conn.messageMu.Unlock()
			// 2.1 未超过，重新发送
			err := s.Send(&Message{
				FrameType: FrameAck,
				AckSeq:    message.AckSeq,
				Id:        message.Id,
			}, conn)
			if err != nil {
				return
			}
			// 没有超时，让程序等等
			time.Sleep(3 * time.Second) // 调整为 3s
		}
	}

}

func (s *Server) handlerWrite(conn *Conn) {
	for {
		select {
		case <-conn.done:
			return
		case message := <-conn.message:

			// 依据请求消息类型分类处理
			switch message.FrameType {
			case FramePing:
				// ping 回复
				s.Send(&Message{FrameType: FramePing}, conn)
			case FrameData, FrameNoAck:
				if handler, ok := s.routes[message.Method]; ok {
					handler(s, conn, message)
				} else {
					s.Send(&Message{
						FrameType: FrameData,
						Data:      fmt.Sprintf("不存在请求方法 %v 请仔细检查", message.Method),
					}, conn)
				}
			}
			// if s.isAck(message) {
			// 	// 删除 消息ack的序号记录
			// 	conn.messageMu.Lock()
			// 	delete(conn.readMessageSeq, message.Id)
			// 	conn.messageMu.Unlock()
			// }
		}
	}
}

func (s *Server) GetConn(uid string) *Conn {
	s.RWMutex.RLock()
	defer s.RWMutex.RUnlock()

	return s.userToConn[uid]
}

func (s *Server) GetUser(conn *Conn) string {
	s.RWMutex.RLock()
	defer s.RWMutex.RUnlock()

	return s.connToUser[conn]
}

func (s *Server) GetCons(uids ...string) []*Conn {
	if len(uids) == 0 {
		return nil
	}

	s.RWMutex.RLock()
	defer s.RWMutex.RUnlock()

	res := make([]*Conn, 0, len(uids))
	for _, uid := range uids {
		res = append(res, s.userToConn[uid])
	}
	return res
}

func (s *Server) GetUsers(cones ...*Conn) []string {

	s.RWMutex.RLock()
	defer s.RWMutex.RUnlock()
	var res []string
	if len(cones) == 0 {
		// 获取全部
		res = make([]string, 0, len(s.connToUser))
		for _, uid := range s.connToUser {
			res = append(res, uid)
		}
	} else {
		// 获取部分
		res = make([]string, 0, len(cones))
		for _, conn := range cones {
			res = append(res, s.connToUser[conn])
		}
	}

	return res
}

func (s *Server) Close(conn *Conn) {
	s.RWMutex.Lock()
	uid := s.connToUser[conn]
	delete(s.connToUser, conn)
	// 路由表可能已被重复登录逻辑摘走，这里只删仍指向自己的那条，避免误删新连接
	if uid != "" && s.userToConn[uid] == conn {
		delete(s.userToConn, uid)
	}
	s.RWMutex.Unlock()

	// 路由项可能已经没了，但 socket 一定要关；closeOnce 保证幂等
	if err := conn.Close(); err != nil {
		s.Errorf("close Conn err %v, userId %s", err, uid)
	}
}

// closeWithReason 统一关闭入口：只在关闭时打一条带原因的日志，避免心跳刷屏。
// uid 由调用方传入：重复登录路径里旧连接已从路由表摘除，反查会拿到空值。
func (s *Server) closeWithReason(conn *Conn, uid string, reason string, err error) {
	// 心跳写失败可能先关一次，读循环随后又关一次，同一连接只保留首次（根因）那条日志
	conn.logCloseOnce.Do(func() {
		if err != nil {
			s.Infof("websocket conn closed, reason: %s, uid: %s, err: %v", reason, uid, err)
			return
		}
		s.Infof("websocket conn closed, reason: %s, uid: %s", reason, uid)
	})
	s.Close(conn)
}

// region 消息发送
func (s *Server) SendByUserId(msg interface{}, sendIds ...string) error {
	if len(sendIds) == 0 {
		return nil
	}

	return s.Send(msg, s.GetCons(sendIds...)...)
}

func (s *Server) Send(msg interface{}, cones ...*Conn) error {
	if len(cones) == 0 {
		return nil
	}

	data, err := json.Marshal(msg)
	if err != nil {
		return err
	}

	for _, conn := range cones {
		if err := conn.WriteMessage(websocket.TextMessage, data); err != nil {
			return err
		}
	}

	return nil
}

//  endregion

func (s *Server) AddRoutes(rs []Route) {
	for _, r := range rs {
		s.routes[r.Method] = r.Handler
	}
}
func (s *Server) Start() {
	if err := s.httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		s.Errorf("ws server exit: %v", err)
	}

	// err := http.ListenAndServe(s.addr, nil)
	// if err != nil {
	// 	return
	// }
}

func (s *Server) Stop() {
	s.stopOnce.Do(func() {

		// 1、先停监听，不在接新连接
		if s.httpSrv != nil {
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			_ = s.httpSrv.Shutdown(ctx)
			cancel()
		}

		// 2. 持读锁做快照：这里只收集，绝对不能在锁内关 socket
		s.RWMutex.RLock()
		conns := make([]*Conn, 0, len(s.connToUser))
		uids := make([]string, 0, len(s.connToUser))
		for conn, uid := range s.connToUser {
			conns = append(conns, conn)
			uids = append(uids, uid)
		}
		s.RWMutex.RUnlock()

		// 3. 锁外逐个关闭：摘表 → 关 socket → 读写协程退出，全由 closeWithReason 负责
		for i, conn := range conns {
			s.closeWithReason(conn, uids[i], "服务关闭", nil)
		}

		// 4. 有界等待在途推送
		done := make(chan struct{})
		go func() {
			s.TaskRunner.Wait()
			close(done)
		}()

		select {
		case <-done:
		case <-time.After(5 * time.Second):
			s.Errorf("wait pending push timeout, 部分推送可能被丢弃")
		}
	})

	fmt.Println("stop server")
}
