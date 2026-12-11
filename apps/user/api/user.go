// Code scaffolded by goctl. Safe to edit.
// goctl 1.9.2

package main

import (
	"flag"
	"fmt"
	"sync"

	"github.com/HeRedBo/easy-chat/apps/user/api/internal/config"
	"github.com/HeRedBo/easy-chat/apps/user/api/internal/handler"
	"github.com/HeRedBo/easy-chat/apps/user/api/internal/svc"
	"github.com/HeRedBo/easy-chat/pkg/configserver"
	"github.com/HeRedBo/easy-chat/pkg/respx"
	"github.com/zeromicro/go-zero/rest"
)

var configFile = flag.String("f", "etc/user.yaml", "the config file")

var wg sync.WaitGroup

func main() {
	flag.Parse()

	var c config.Config
	//conf.MustLoad(*configFile, &c)
	Configservice := configserver.NewGenericConfigService(*configFile, nil)
	Configservice.SetConfigs("user-api.yaml").
		SetNamespace("user").
		SetRunFunc(func(v any) {
			// 类型断言
			cfg, ok := v.(*config.Config)
			if !ok {
				panic(fmt.Sprintf("配置类型错误，期望 *config.Config，实际得到：%T", v))
			}
			Run(*cfg)
		})
	// 启动配置服务
	if err := Configservice.Start(&c); err != nil {
		panic(err)
	}
	// 等待服务完成
	Configservice.Wait()
}

func Run(c config.Config) {
	server := rest.MustNewServer(c.RestConf)
	defer server.Stop()

	// 初始化全局上下文（DB、Redis、RPC 等）
	ctx := svc.NewServiceContext(c)
	// 注册所有 API 接口
	handler.RegisterHandlers(server, ctx)

	// 统一返回格式
	respx.Register()
	// 添加 Request ID 中间件（必须在 Cleanup 之前）
	server.Use(respx.RequestIDMiddleware())
	server.Use(respx.Cleanup())
	//httpx.SetErrorHandlerCtx(resultx.ErrHandler(c.Name))
	// httpx.SetOkHandler(resultx.OkHandler)

	fmt.Printf("Starting server at %s:%d...\n", c.Host, c.Port)

	server.Start()
}
