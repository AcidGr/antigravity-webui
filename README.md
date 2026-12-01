# Antigravity WebUI（纯官方原版零补丁本地直连版）

极简、纯透传的 Google Antigravity 官方 WebUI 本地启动器。

## 核心原则

* **零第三方前端、零正则补丁**：直接运行 Google 官方未修改的 `language_server --standalone`，反向代理对 HTML / JS / CSS / WebSocket 响应体**一字节不改**，完整保留 Google 原生最新 WebUI。
* **纯本地直连，不绕美国中继**：跳过 `antigravity.google.com` 中继，浏览器直接连本机端口（默认 `8765`）。
* **零外部依赖**：纯 Go 标准库单文件（`main.go`），不碰 Google OAuth Token，不做裸模型 API 代理。
* **可控版本更新**：默认锁定当前已下载的官方版本快照；想升级时手动执行 `./scripts/update-ls.sh` 即可从 Google 官方源更新到最新版（旧版自动保留为 `bin/language_server.bak`）。

## 快速使用

直接运行全局命令 `agy-web`（软链接 `/root/.local/bin/agy-web -> start.sh`，任意目录可用），打开交互式英文启动菜单：

```bash
agy-web
```

也支持直接传快捷子命令跳过菜单：

```bash
agy-web fg       # 前台启动
agy-web bg       # 后台守护启动（日志写入 .runtime/webui.log）
agy-web status   # 查看运行状态与当前版本
agy-web stop     # 停止后台服务
agy-web check    # 仅检查 Google 远端是否有新版本
agy-web update   # 拉取最新官方 language_server
```

启动后浏览器打开：
* 本机：`http://127.0.0.1:8765`
* 局域网：`http://<本机IP>:8765`

### 首次登录 Google 账号
在打开的官方 WebUI 里进入 **Settings** 点击登录 Google。终端日志会打印出官方 OAuth 链接（同时也保存在 `.runtime/oauth-url.txt`），在浏览器里打开完成授权即可。

### 手动更新到 Google 最新版 WebUI
```bash
./scripts/update-ls.sh
```

## 参数与环境变量

| 环境变量 | CLI 参数 | 默认值 | 说明 |
| :--- | :--- | :--- | :--- |
| `PORT` | `--port` | `8765` | 监听端口 |
| `HOST` | `--bind` | `0.0.0.0` | 监听地址（仅限本机访问可设为 `127.0.0.1`） |
| `AGY_WEBUI_PASSWORD` | `--password` | 空（不鉴权） | 设置后启用 HTTP Basic Auth（局域网暴露时建议设置） |
| `AGY_APP_DATA_DIR` | `--app-data-dir` | `antigravity` | `~/.gemini/` 下的独立会话数据目录（默认使用桌面内核原生目录 `antigravity`，与 CLI 隔离） |
| `LS_BIN` | `--ls-bin` | `./bin/language_server` | 官方 `language_server` 二进制路径 |
| `IDE_VERSION` | `--ide-version` | 自动读 `bin/version.txt` | 上报给 `language_server` 的版本号 |
