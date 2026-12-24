# wingrid

[English](README.md) | 中文

在 Windows 或 macOS 上同时开多个 Chrome，把窗口排成格子，让多个脚本或 AI 代理各用一个，而且**不抢你的键盘焦点**。

[使用说明](docs/usage.zh-CN.md) | [HTTP 接口](docs/http-api.md)（英文） | [设计](docs/design.md)（英文） | [更新记录](CHANGELOG.md)（英文） | [待办](TODO.md)（英文）

<img src="assets/panel-zh.png" width="400" alt="Windows 托盘图标的浮窗">

- **排格子**：新实例自动进显示器上的空格子，窗口被拖走或最小化后自动归位。主屏默认留给你，需要时再开放。
- **不抢焦点**：启动实例、页面脚本的 `window.focus()`、CDP 的 `Page.bringToFront` 都不会改变你当前的前台窗口。
- **每个实例一个 CDP 地址**：Playwright、Puppeteer 或任何 CDP 客户端都能连。
- **适合多个程序同时用**：没有空格子时排队，录制可以加锁，忘了关的实例自动关闭。

与无头模式不同，页面由真实 GPU 按真实显示器的刷新率渲染。

## 系统要求

- Windows 11（Windows 10 未测试），或 macOS 26（其他版本未测试）；不支持 Linux
- Google Chrome 和可用的 GPU：实例走软件渲染时会拒绝启动

## 安装

**Windows**：从[发布页](https://github.com/bugstan/wingrid/releases/latest)下载 `wingrid.exe`。程序没有代码签名，启动时 Windows 可能会警告。

**macOS**（Apple 芯片）：下面的命令把程序 `wingrid` 放到当前目录：

```
curl -L https://github.com/bugstan/wingrid/releases/latest/download/wingrid-macos-arm64.tar.gz | tar xz
```

程序没有经过 Apple 公证。如果改用浏览器下载，要先运行 `xattr -d com.apple.quarantine wingrid`，否则 macOS 会拦下它。

**用 Go 安装**（版本见 `go.mod`）：`go install github.com/bugstan/wingrid@latest`。在 Mac 上还需要 Xcode 或它的命令行工具；Intel Mac 只能这样安装（未测试）。

想自己编译就克隆仓库，运行 `./build.sh`：在任何系统上都生成 `dist/wingrid.exe`，在 Mac 上还生成 `dist/wingrid`。`wingrid.exe` 要放到 Windows 本地磁盘上运行。

## 快速开始

在 macOS 上，要用已登录桌面的那个用户运行，如在「终端」里。

只有一块显示器时，先把它开放给 wingrid：`wingrid serve-start`，再 `wingrid reclaim -monitor 主屏`。

```
wingrid start -owner demo
```

常驻进程没在运行时会自动启动（图标出现在托盘里，macOS 上在菜单栏里），然后输出这个实例的信息：

```json
{
  "port": 9533,
  "slot": 1,
  "token": "…",
  "cdpUrl": "http://127.0.0.1:9533/…",
  "version": "Chrome/…",
  "gpuDevice": "…"
}
```

用 `cdpUrl` 连接：

```js
import { chromium } from 'playwright';

const browser = await chromium.connectOverCDP(cdpUrl);
const page = browser.contexts()[0].pages()[0]; // 用已有的标签页，不能新建
await page.goto('https://example.com');
await page.screenshot({ path: 'shot.png' });
```

用完关闭，要带这个实例的凭据：

```powershell
$env:WINGRID_TOKEN = "<token>"      # macOS：export WINGRID_TOKEN="<token>"
wingrid stop -port 9533
```

其他命令、配置和排错见[使用说明](docs/usage.zh-CN.md)。程序可以直接用 [HTTP 接口](docs/http-api.md)。

## 安全

wingrid 只监听 `127.0.0.1`，并拒绝网页发来的请求。操作某个实例要有它的凭据，但列出实例、让出显示器、回收、退出不需要，本机上的任何程序都能做。不要在不信任本机其他用户的机器上用。

## 已知限制

- 不能用 CDP 新建标签页（`browser.newPage()` 会报错），要用已有的那个。
- 常驻进程退出时，所有实例会一起关闭。
- 锁屏或显示器关闭时，页面渲染节奏不真实。
- macOS 上还没有 GPU 测量和录音；页面用 `window.open` 开窗口时会占用焦点几毫秒，wingrid 随即还回，正好在这一刻按下的键可能丢失。

## 开发

改动后运行 `./check.sh`（Windows 上用 Git Bash）。代码结构与测试方法见[设计文档](docs/design.md)。

## 许可

[MIT](LICENSE)
