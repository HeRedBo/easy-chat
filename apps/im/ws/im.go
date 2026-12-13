package main

import (
	"flag"
	"fmt"

	"github.com/HeRedBo/easy-chat/apps/im/ws/internal/config"
	"github.com/HeRedBo/easy-chat/apps/im/ws/internal/handler"
	"github.com/HeRedBo/easy-chat/apps/im/ws/internal/handler/push"
	"github.com/HeRedBo/easy-chat/apps/im/ws/internal/svc"
	"github.com/HeRedBo/easy-chat/apps/im/ws/websocket"
	"github.com/zeromicro/go-zero/core/conf"
	"github.com/zeromicro/go-zero/core/proc"
)

var configFile = flag.String("f", "etc/local/im.yaml", "the config file")

func main() {
	flag.Parse()

	var c config.Config
	conf.MustLoad(*configFile, &c)
	ctx := svc.NewServiceContext(c)
	srv := websocket.NewServer(c.ListenOn,
		websocket.WithServerAuthentication(handler.NewJwtAuth(ctx)),
		//websocket.WithServerAck(websocket.OnlyAck),
	)

	handler.RegisterHandlers(srv, ctx)

	// 消费 msgPush：每个节点用自己的 consumer group 拿全量推送指令，Start 是阻塞的，放到后台协程
	consumer := push.NewConsumer(srv, c)
	go consumer.Start()

	// 统一退出：先停消费者（不再拉新消息，等在途 Consume 排空），再停连接层
	// （不再接新连接、关闭存量连接、等在途推送）。kq 的 Stop 内部会关 logx，只能放在退出阶段
	shutdown := func() {
		consumer.Stop()
		consumer.Wait()
		srv.Stop()
	}
	defer shutdown()

	fmt.Printf("Starting websocket server at %s...\n", c.ListenOn)
	// 退出交给 go-zero 的 core/proc：收到信号 1s 后调统一退出函数
	proc.AddShutdownListener(shutdown)
	srv.Start()
}
