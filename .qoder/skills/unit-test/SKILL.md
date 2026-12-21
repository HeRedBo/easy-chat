---
name: unit-test
description: 为 easy-chat 的 Go 代码新建或修改单元测试、补齐测试覆盖率时使用
---

# easy-chat 单元测试编写

为指定函数或包编写可重复、可并行的单元测试，并给出真实执行结果。

## 测试文件约定

- 与被测代码同包，文件名 `xxx_test.go`（如 `loginlogic_test.go`），测试函数命名为 `TestXxx`。
- 断言以标准库 `testing` 为主，不引入新依赖；失败信息写清输入、期望值与实际值。
- 结构采用表驱动 + `t.Run` 子测试；用例间无共享状态时加 `t.Parallel()`。

## 编写要求

1. 每个用例只验证一个行为，表驱动用例的 `name` 用能看懂的场景描述，不写 `"1"`、`"case1"`。
2. 依赖通过接口注入（model、RPC client、cache 等经 `svcCtx` 或结构体字段传入），只 mock 外部依赖，不 mock 被测函数内部实现。
3. 如需生成 mock，可用 go-zero 生态工具或 `go.uber.org/mock`（go.mod 已含 `go.uber.org/mock`，当前为间接依赖），接口保持最小。
4. 不依赖真实 MySQL / Redis / MongoDB / Kafka：用内存实现或假实现替代；确实依赖外部环境时用 `t.Skip` 并写明原因。
5. 反 flaky：等待异步结果用 channel、`sync.WaitGroup` 或带超时的轮询，不用固定 `time.Sleep`。
6. 不吞失败：不用 `t.Log` 代替断言，不跳过、不注释失败用例。

### 表驱动模板

```go
func TestXxx(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		input   string
		want    string
		wantErr bool
	}{
		{name: "正常输入", input: "a", want: "A"},
		{name: "空输入返回错误", input: "", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := Xxx(tt.input)
			if (err != nil) != tt.wantErr {
				t.Fatalf("Xxx(%q) err = %v, wantErr %v", tt.input, err, tt.wantErr)
			}
			if !tt.wantErr && got != tt.want {
				t.Errorf("Xxx(%q) = %q, want %q", tt.input, got, tt.want)
			}
		})
	}
}
```

## 必须执行的命令

在项目根目录运行并贴出输出：

- `go test ./...`
- 涉及并发或共享状态时：`go test -race ./...`
- 覆盖率：`go test -coverprofile=cover.out ./... && go tool cover -func=cover.out`（`cover.out` 不提交，用完可删除）

## 完成标准

- 相关测试全部通过，并在回复中贴出 `go test` 实际输出。
- 不跳过、不注释失败用例；无法在当前环境运行的测试要说明原因。
