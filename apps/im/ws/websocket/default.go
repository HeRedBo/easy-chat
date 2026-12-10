package websocket

import "time"

const (
	defaultAckTimeout  = 30 * time.Second
	defaultConcurrency = 10

	// defaultPingInterval 服务端发 Ping 的间隔，用来驱动客户端回 Pong
	defaultPingInterval = 30 * time.Second
	// defaultPongWait 读超时：超过这个时间读不到任何数据（含 Pong）就认为对端已失联
	defaultPongWait = 60 * time.Second
	// defaultWriteWait 单次写操作的上限，防止慢客户端把写协程永久挂住
	defaultWriteWait = 10 * time.Second
)
