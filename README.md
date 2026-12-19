# codex-sdk-go

Codex app-server 的 Go 客户端。当前契约由 `codex-cli 0.179.0` 导出，包含通过 `--experimental` 导出的 196 个请求、1 个客户端通知、88 个服务端通知和 10 个服务端请求。客户端使用 Go 1.23+ 标准库。

## 启动本地 app-server

确保 `codex` 在 PATH 上。`Start` 用 stdio 启动子进程，并发送 `initialize` 和 `initialized`。传入的 context 控制子进程的生命周期。

```go
package main

import (
    "context"
    "fmt"
    "log"

    codex "github.com/chinhwajie/codex-sdk-go"
)

func main() {
    ctx := context.Background()
    client, err := codex.Start(ctx, codex.InitializeParams{
        ClientInfo: codex.ClientInfo{Name: "my_app", Version: "0.1.0"},
    }, nil)
    if err != nil {
        log.Fatal(err)
    }
    defer client.Close()

    models, err := client.ModelList(ctx, codex.ModelListParams{})
    if err != nil {
        log.Fatal(err)
    }
    for _, model := range models.Data {
        fmt.Println(model.ID)
    }
}
```

- `Options.Handlers.OnNotification` 按顺序接收事件。调用 `event.DecodeParams()` 可取得生成的事件类型，例如 `*codex.AgentMessageDeltaNotification`。
- `Options.Handlers.OnRequest` 处理服务端请求，例如审批和结构化用户输入。调用 `request.DecodeParams()` 读取参数，返回对应的生成响应类型。未配置处理函数时，客户端返回 JSON-RPC 的 method-not-found 错误。
- 多分支联合类型和任意 JSON 字段使用 `json.RawMessage`，例如 `TurnStartParams.Input` 中的文本项可以写成 ``json.RawMessage(`{"type":"text","text":"你好"}`)``。可选结构体字段通常用指针表示。需要显式发送 `null` 或调用 schema 之外的方法时，可用 `Client.Call` 传入原始 JSON。
- 已有 JSONL 双向连接时，可用 `codex.New` 接入，并自行调用 `Initialize` 和 `Initialized`。

## 查看 thread 明细

`examples/threadtrace` 将实时通知输出为 JSONL，每行带原始 `method` 和 `params`。Go 中可以用生成的常量匹配方法，例如 `event.Method == codex.MethodTurnCompleted`。它在只读沙箱中创建 thread，发起一个 turn，并在 `turn/completed` 后退出。需要客户端响应的请求会打印到 stderr，示例会返回 method-not-found。正式集成可在 `OnRequest` 中实现审批或动态工具。

```sh
go run ./examples/threadtrace -prompt '列出当前目录的 Go 文件，并概括项目结构'
go run ./examples/threadtrace -thread '替换成刚刚打印的 thread ID'
```

历史模式用 `ThreadTurnsList` 按正序分页，设置 `ItemsView` 为 `"full"`，每行输出一个已保存的 turn 和它的 items。实时通知可以用 `threadId`、`turnId` 和 `itemId` 关联。工具的最终状态见 `item/completed`。推理相关数据取决于模型和服务端实际返回的摘要或文本，历史查询也只会返回已经保存的数据。

## 重新生成

```sh
make regenerate  # 准备 Codex CLI、导出契约、生成 Go 代码并验证
make generate    # 从已有 schema/ 生成 Go 代码
make help        # 列出各步骤
```

| 步骤 | Make 目标                    | 输入与输出                                                                                                                                         |
| ---- | ---------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------- |
| 0    | `make ensure-codex`          | 检测操作系统和架构，确认 Codex CLI 能导出 schema。未安装时从官方 Release 下载到项目的 `.tools/codex/`                                              |
| 1    | `make export-schema`         | 运行 `codex app-server generate-json-schema --experimental --out schema`，并将 CLI 版本写入 `schema/CODEX_VERSION`                                 |
| 2    | `make generate-types`        | 从 schema bundle 的 `definitions` 生成 `types.gen.go`，包括结构体、枚举和联合类型                                                                  |
| 3    | `make generate-method-names` | 从请求与通知的四份 schema 读取 `oneOf[*].properties.method.enum`，生成 `method_names.gen.go`                                                       |
| 4    | `make generate-bindings`     | 从 RPC 方法及其参数和响应定义生成 `methods.gen.go`，包括客户端方法和 `DecodeParams`。响应通常按类型命名配对，特殊映射记录在生成器的 `RESPONSES` 中 |
| 5    | `make check`                 | 核对独立及 v2 bundle 的类型覆盖、四类方法及其响应映射、生成文件一致性，再运行 `go test -race ./...` 和 `go vet ./...`                              |

Go 文件由 `internal/codegen/generate.py` 生成，需要 Python 3.10+ 和 `gofmt`。`go generate ./...` 也能从默认的 `schema/` 执行全部 Go 生成步骤。

`make export-schema` 会自动执行 CLI 检查，优先使用 PATH 上的 `codex`，也可以用 `CODEX=/path/to/codex` 指定。下载使用 `schema/CODEX_VERSION` 记录的版本，覆盖 Linux、macOS 和 Windows 的 x86-64 与 ARM64。Windows 下 Makefile 需要提供 POSIX shell 的环境，例如 Git Bash。也可以按官方文档安装 CLI。[Codex CLI 安装说明](https://learn.chatgpt.com/docs/codex/cli#getting-started)

升级 CLI 时，可用 `make export-schema SCHEMA_DIR=schema-next` 将契约导出到空目录，核对后再替换 `schema/`。这样可以避免旧版 schema 文件混入新版契约。

实验 API 在运行时仍需用客户端能力字段主动启用。调用 `Start` 或 `Initialize` 时传入以下参数，app-server 仍会执行该方法本身的功能开关和账号权限检查。

```go
experimental := true
params := codex.InitializeParams{
    ClientInfo: codex.ClientInfo{Name: "my_app", Version: "0.1.0"},
    Capabilities: &codex.InitializeCapabilities{ExperimentalAPI: &experimental},
}
```

协议说明见 [Codex App Server 文档](https://developers.openai.com/codex/app-server)。
