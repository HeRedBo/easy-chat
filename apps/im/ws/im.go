package main

import (
	"flag"
	"fmt"

	"github.com/HeRedBo/easy-chat/apps/im/ws/internal/config"
	"github.com/HeRedBo/easy-chat/apps/im/ws/internal/handler"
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

	defer srv.Stop()

	handler.RegisterHandlers(srv, ctx)

	fmt.Printf("Starting websocket server at %s...\n", c.ListenOn)
	// 退出交给 go-zero 的 core/proc：收到信号 1s 后调 srv.Stop()
	proc.AddShutdownListener(srv.Stop)
	srv.Start()
}
