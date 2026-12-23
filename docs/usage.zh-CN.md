# 使用说明

[English](usage.md) | 中文

## 命令

不带参数运行 `wingrid` 可以看到全部命令和参数。结果以 JSON 写到标准输出。

| 命令 | 作用 |
|---|---|
| `wingrid start -owner 标识` | 启动一个实例；没有空格子时排队 |
| `wingrid stop -port N` | 关闭一个实例 |
| `wingrid status -text` | 显示器、格子、实例、锁的现状 |
| `wingrid yield -monitor 左屏` / `reclaim -monitor 左屏` | 把一块屏让给自己用 / 收回；主屏默认是让出的 |
| `wingrid hold -port N` / `release -port N` | 暂停 / 恢复自动归位 |
| `wingrid lock -name rec -port N` / `unlock` | 申请 / 释放锁 |
| `wingrid events -port N -since 毫秒` | 这段时间窗口是否被动过、是否锁屏（录制前用 `wingrid now` 取时刻）；`moved` 为 true 时录制应作废 |
| `wingrid env -port N` | 输出设置 `WINGRID_CDP_URL`、`WINGRID_PORT`、`WINGRID_TOKEN` 的 shell 语句（bash） |
| `wingrid gpu -port N` / `audio -port N -out a.wav` | 测 GPU 占用 / 录声音（仅 Windows） |
| `wingrid reap` | 回收遗留实例 |
| `wingrid version` | 显示 wingrid 和 Chrome 的版本 |
| `wingrid serve-stop` | 退出常驻进程（有实例时要加 `-force`，实例会一并关闭） |

针对某个实例的命令（`-port N`）要把它的凭据放在环境变量 `WINGRID_TOKEN` 里。

显示器可以用位置（`左屏`、`中屏`、`右屏`；多于 3 块时用 `屏 1`、`屏 2`……）、`主屏`、型号或设备名（`DISPLAY2`）指定，`wingrid monitors` 列出全部显示器。

## 配置

配置文件是[数据目录](#文件)里的 `config.json`，可以没有；改完要重启常驻进程（先 `serve-stop`，再 `serve-start`）。下面是默认值：

```json
{
  "chromePath": "",
  "scale": 1.5,
  "viewport": { "width": 400, "height": 800 },
  "cleanOrigins": [],
  "recordCapacity": 2
}
```

| 字段 | 含义 |
|---|---|
| `chromePath` | `chrome.exe` 的完整路径，macOS 上是应用里程序的路径（`/Applications/Google Chrome.app/Contents/MacOS/Google Chrome`）；空为自动查找。只支持 Chrome，不支持 Edge 等其他文件名 |
| `scale` | 所有实例统一的设备缩放（1～4），与显示器缩放无关，各屏截图一致。用 CDP 模拟视口时 `deviceScaleFactor` 要设成同一个值，否则截图时窗口会闪 |
| `viewport` | 每个格子至少要放得下的页面大小（CSS 像素，宽至少 200、高至少 100）。macOS 上默认高 700，因为那里的窗口带标签栏，800 在 MacBook 上放不下。调小则格子更多；一格都放不下的屏不使用 |
| `cleanOrigins` | 新实例启动时清空 Cookie、localStorage、IndexedDB 的来源，如 `"http://localhost:3000"`；其他站点的登录与缓存保留。Cookie 不分端口，同一主机其他端口的 Cookie 也会清掉 |
| `recordCapacity` | `rec` 锁允许同时录制的路数（1～6） |

## 语言

界面与提示有中文和英文，跟随系统语言；用环境变量 `WINGRID_LANG`（`zh` 或 `en`）可以指定。

## 文件

都在数据目录下：Windows 是 `%LOCALAPPDATA%\wingrid`，macOS 是 `~/Library/Application Support/wingrid`。

| 文件 | 内容 |
|---|---|
| `config.json` | 你的配置（可以没有） |
| `profiles` | Chrome 用户目录，每个端口一个，长期复用。macOS 上其中的 Cookie 和已存密码不受登录钥匙串保护，这样启动实例时不会弹出钥匙串对话框 |
| `state.json` | 自动清理设置、让出和开放的显示器、最近的 Chrome 版本 |
| `serve.log` | 常驻进程的日志（Windows 上也可用托盘菜单 → 打开日志） |
| `serve-crash.log` | 崩溃时的输出 |

## macOS

- 要在已登录用户的桌面会话里运行，如「终端」。经 SSH 运行时找不到显示器。
- 不需要任何权限（辅助功能、屏幕录制、输入监控）。
- 没有菜单栏图标，用命令行代替：`status -text`、`yield`、`reclaim`、`stop`、`serve-stop`。提醒只写进 `serve.log`，自动清理用默认设置。
- 尺寸和位置的单位是点，不是物理像素。
- 每个实例在程序坞里有自己的图标。点图标、点窗口或用 Command+Tab 选它，实例会照常到前台。
- 页面用 `window.open` 开窗口或让它获得焦点时，macOS 允许 Chrome 占用焦点。wingrid 在约 5～20 毫秒内还回；正好在这一刻按下的键可能丢失。

## 在 WSL 里使用

wingrid 只监听 Windows 的 `127.0.0.1`，所以 WSL 要用镜像网络（`.wslconfig` 里设 `networkingMode=mirrored`）。`wingrid.exe` 要放在 Windows 本地磁盘上运行，不要从 `\\wsl.localhost` 运行；环境变量用 `WSLENV` 传过去。

## 排错

先看 `serve.log`。

| 问题 | 原因与办法 |
|---|---|
| `start` 报没有已连接的显示器能满足申请 | 主屏默认不分配实例：用 `wingrid reclaim -monitor 主屏` 开放，报错里也会列出其他办法。格子数为 0 的屏放不下 `viewport` |
| `start` 报端口没有用上 GPU | Chrome 用不上 GPU。检查显卡驱动，以及是不是在没有 GPU 的虚拟机里 |
| `browser.newPage()` 报错 | 实例只有一个标签页。用已有的页面 `browser.contexts()[0].pages()[0]`；页面自己 `window.open` 的窗口会叠放在同一格子里 |
| 每次截图窗口都闪 | 模拟的 `deviceScaleFactor` 与 `scale` 不一致 |
| 命令返回 403 | 没有设 `WINGRID_TOKEN`，或者它是别的实例的 |
| 申请不到 `rec` 锁，提示锁屏 | 会话已锁定或显示器已关闭 |
| macOS 上 `start` 报没有找到显示器 | wingrid 是经 SSH 或在没有桌面的会话里运行的。先 `serve-stop`，再在 Mac 的「终端」里启动 |
| 实例窗口跑到了前台 | 你点了它、它的任务栏按钮或程序坞图标时是正常的；其他情况托盘会提醒，详情在 `serve.log` |
