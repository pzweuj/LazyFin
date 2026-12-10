# LazyFin Desktop (MyGo)

本目录预留用于后续基于 [MyGo](https://mygo.run/) 的独立桌面端入口。

## 复用边界

- 领域逻辑直接复用 `internal/review`、`internal/store`、`internal/agent`。
- 前端界面直接复用 `web/` 编译产物；前端通过 `web/src/api/client.ts` 的统一薄客户端接口与后端通信，后续在 MyGo WebView 中只需提供与 HTTP API 对等的绑定适配器即可，无需改动页面组件。
- 桌面 SDK 依赖独立保存在本目录的独立模块中，不影响主容器镜像体积与纯 `net/http` 运行时。
