// wingrid is the program for Windows and macOS that manages Chrome instance windows. The resident process serve holds the state, starts / places / reaps
// Chrome instances, provides the CDP proxy and the tray, and serves the control API (internal/api) on 127.0.0.1:9530 (see internal/config/devenv.go
// for development instances). All other subcommands are clients of that API. docs/design.md describes the design, docs/usage.md the usage.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"github.com/bugstan/wingrid/internal/config"
	"github.com/bugstan/wingrid/internal/i18n"
	"github.com/bugstan/wingrid/internal/osutil"
)

func usage() string {
	return i18n.T(`Usage: wingrid <command> [flags]   (results are JSON on standard output; messages go to standard error)
Managing serve
  serve-start                           make sure serve is running (starts it detached from the foreground program)
  serve-stop [-force]                   make serve exit (-force is required while instances are running: they close with it)
Instances (through serve)
  start [-owner NAME] [-caller TEXT] [-wait 300s] [-keep-state] [-slot K] [-group NAME -group-size N] [-min-refresh-hz HZ]
  stop -port N [-timeout 10s]           close normally (exit request over CDP, or WM_CLOSE for an instance without a connection); the main process is killed by PID only after the timeout
  place -port N [-slot K] [-owner NAME] | place -all [-dry]
  hold -port N | release -port N | hold-all | release-all
  lock -name rec|CUSTOM -port N [-wait 10m] | unlock -name ... -port N
  events -port N -since MS | env -port N | now
  reap [-older 2h] [-idle 30m] [-dry]   each threshold is 0 (ignore this condition) or at least 2h / 30m (invalid flags: exit code 2); orphans with a broken pipe are always reaped
  yield -monitor NAME | reclaim -monitor NAME   NAME is left / center / right (screen 1, screen 2, ... with more than 3 monitors), primary, a model or DISPLAYn; the primary monitor is yielded by default, reclaim opens it
  gpu -port N [-seconds 10] | audio -port N -out PATH.wav [-seconds N] | audio-stop -port N   (Windows only)
  status [-text]
Queries (run locally when serve is not running)
  monitors | slots | free | windows [-all] | proc-chain -pid N | version
Development instance (environment variables; the default configuration applies when none is set. Setting any of WINGRID_API / PORT_MIN / USERDIR_PREFIX / DIR requires all four, isolated from the default configuration)
  WINGRID_API=127.0.0.1:PORT            control API (default 127.0.0.1:9530)
  WINGRID_PORT_MIN=N                    proxy port range N to N+31 (the port pool grows with the number of slots within the range; default 9533)
  WINGRID_USERDIR_PREFIX=PREFIX         profile directories <run directory>\profiles\<prefix>[-N] (default wingrid-chrome)
  WINGRID_DIR=ABSOLUTE_PATH             run directory: state and logs (default %LOCALAPPDATA%\wingrid, on macOS ~/Library/Application Support/wingrid)
  WINGRID_SLOTS=x,y,w,h[;x,y,w,h...]    use these rectangles in physical pixels (points on macOS) instead of slots computed from the monitors
Other environment variables
  WINGRID_TOKEN=TOKEN                   commands for one instance (stop, lock, events and so on) need the token returned by start
  WINGRID_IDLE=DURATION                 default idle threshold for the idle flag and reap, only values above 30m (takes effect in serve)
  WINGRID_LANG=en|zh                    display language, overrides the system language
`, `用法：wingrid <子命令> [参数]（结果为 JSON，写标准输出；提示写标准错误）
serve 管理
  serve-start                           确保 serve 在运行（与前台脱钩地拉起）
  serve-stop [-force]                   让 serve 退出（有实例在运行时须 -force：实例随之关闭）
实例（经 serve）
  start [-owner 标识] [-caller 说明] [-wait 300s] [-keep-state] [-slot K] [-group 组名 -group-size N] [-min-refresh-hz HZ]
  stop -port N [-timeout 10s]           正常关闭（经 CDP 请求退出，无连接的实例发 WM_CLOSE），超时才按主进程 PID 强制结束
  place -port N [-slot K] [-owner 标识] | place -all [-dry]
  hold -port N | release -port N | hold-all | release-all
  lock -name rec|自定义名 -port N [-wait 10m] | unlock -name … -port N
  events -port N -since 毫秒 | env -port N | now
  reap [-older 2h] [-idle 30m] [-dry]   阈值为 0（不按该条件）或不小于 2h / 30m（参数错误退出码 2）；管道已断的无主实例总会回收
  yield -monitor 显示器 | reclaim -monitor 显示器   显示器为左屏 / 中屏 / 右屏（多于 3 块为屏 1、屏 2…）、主屏、型号或 DISPLAYn；主屏默认让出，reclaim 开放
  gpu -port N [-seconds 10] | audio -port N -out 路径.wav [-seconds N] | audio-stop -port N   （仅 Windows）
  status [-text]
查询（serve 不在时本地执行）
  monitors | slots | free | windows [-all] | proc-chain -pid N | version
开发实例（环境变量；都不设为默认配置。设了 WINGRID_API / PORT_MIN / USERDIR_PREFIX / DIR 任一项就须四项全设，且与默认配置隔离）
  WINGRID_API=127.0.0.1:端口            控制接口（默认 127.0.0.1:9530）
  WINGRID_PORT_MIN=N                    代理端口段 N～N+31（端口池随格子数在段内动态取用；默认 9533）
  WINGRID_USERDIR_PREFIX=前缀           用户目录 <运行目录>\profiles\<前缀>[-N]（默认 wingrid-chrome）
  WINGRID_DIR=绝对路径                  运行目录：状态与日志（默认 %LOCALAPPDATA%\wingrid，macOS 上为 ~/Library/Application Support/wingrid）
  WINGRID_SLOTS=x,y,w,h[;x,y,w,h...]    用这些物理像素（macOS 为点）矩形代替按显示器计算的格子
其他环境变量
  WINGRID_TOKEN=凭据                    按实例操作的命令（stop、lock、events 等）须带 start 返回的 token
  WINGRID_IDLE=时长                     空闲标记与 reap 的缺省空闲阈值，只能大于 30m（对 serve 生效）
  WINGRID_LANG=en|zh                    界面语言，优先于系统语言
`)
}

func main() {
	if v := os.Getenv("WINGRID_LANG"); v != "" {
		i18n.SetChinese(i18n.IsChinese(v))
	} else {
		i18n.SetChinese(osutil.ChineseUI())
	}
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage())
		os.Exit(2)
	}
	if err := config.Setup(); err != nil {
		fmt.Fprintln(os.Stderr, "wingrid:", err)
		os.Exit(2)
	}
	out, err := run(os.Args[1], os.Args[2:])
	if err != nil {
		fmt.Fprintln(os.Stderr, "wingrid:", err)
		os.Exit(exitCode(err))
	}
	switch v := out.(type) {
	case nil:
	case string:
		fmt.Print(v)
	case json.RawMessage:
		os.Stdout.Write(v)
	default:
		b, _ := json.MarshalIndent(v, "", "  ")
		fmt.Println(string(b))
	}
}

// usageError means invalid parameters (such as a reap threshold below the lower limit), exit code 2; all other errors give exit code 1.
type usageError struct{ error }

func (e usageError) Unwrap() error { return e.error }

func exitCode(err error) int {
	if errors.As(err, new(usageError)) {
		return 2
	}
	return 1
}
