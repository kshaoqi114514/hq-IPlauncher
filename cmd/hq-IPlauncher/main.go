// hq-IPlauncher 是 Windows 桌面端入口：启动本地管理界面并用系统浏览器承载 UI。
package main

import (
	"flag"
	"hqip/internal/app"
	"hqip/internal/config"
	"hqip/internal/servercmd"
	"hqip/internal/uish"
	"hqip/web"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

func main() {
	// 先识别 -server，再把剩余参数原样交给服务端 FlagSet 解析：
	// 旧实现先做桌面端 flag.Parse()，带任何服务端参数（如 -control-port）都会直接报未知参数退出。
	if isServerMode(os.Args[1:]) {
		if err := servercmd.Run(serverArgs(os.Args[1:])); err != nil {
			uish.MessageBox("hq-IPlauncher 服务端启动失败", err.Error())
			os.Exit(1)
		}
		return
	}
	noOpen := flag.Bool("no-open", false, "启动后不自动打开浏览器")
	// 兼容桌面模式下显式传入 -server=false 的情况。
	_ = flag.Bool("server", false, "以无界面公网中转服务端模式运行")
	flag.Parse()
	if err := runDesktop(*noOpen); err != nil {
		uish.MessageBox("hq-IPlauncher 启动失败", err.Error())
		os.Exit(1)
	}
}

// isServerMode 判断参数是否需要进入无界面服务端模式。
func isServerMode(args []string) bool {
	for _, a := range args {
		switch a {
		case "-server", "--server", "-server=true", "--server=true":
			return true
		case "--":
			return false
		}
	}
	return false
}

// serverArgs 去掉桌面端专有参数，保留服务端 FlagSet 可识别的全部参数。
func serverArgs(args []string) []string {
	out := make([]string, 0, len(args))
	for _, a := range args {
		switch {
		case a == "-server" || a == "--server" || a == "-server=true" || a == "--server=true":
			continue
		case a == "-server=false" || a == "--server=false":
			continue
		case a == "-no-open" || a == "--no-open":
			continue
		case strings.HasPrefix(a, "-no-open=") || strings.HasPrefix(a, "--no-open="):
			continue
		}
		out = append(out, a)
	}
	return out
}

func runDesktop(noOpen bool) error {
	dir, err := config.EnsureDir()
	if err != nil {
		return err
	}
	// GUI 构建没有控制台，把运行时 panic 堆栈落盘，便于排查。
	if f, ferr := os.OpenFile(filepath.Join(dir, "crash.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); ferr == nil {
		os.Stderr = f
		defer f.Close() // 退出时关闭句柄，避免桌面端长运行后泄漏文件描述符
	}
	lockPath := filepath.Join(dir, "runtime.lock")
	if url := liveInstance(lockPath); url != "" {
		if !noOpen {
			_ = uish.Open(url)
		}
		return nil
	}
	a, err := app.New(web.FS)
	if err != nil {
		return err
	}
	url, err := a.StartUI()
	if err != nil {
		a.Close()
		return err
	}
	if err := os.WriteFile(lockPath, []byte(url), 0o600); err == nil {
		defer os.Remove(lockPath)
	}
	if !noOpen {
		if err := uish.Open(url); err != nil {
			a.Log().Warnf("%v", err)
		}
	}
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sig
		a.RequestQuit()
	}()
	<-a.Wait()
	a.Close()
	return nil
}

// liveInstance 检查是否已有实例在运行，若有则返回其界面地址。
func liveInstance(lockPath string) string {
	data, err := os.ReadFile(lockPath)
	if err != nil {
		return ""
	}
	url := strings.TrimSpace(string(data))
	if !strings.HasPrefix(url, "http://127.0.0.1:") {
		_ = os.Remove(lockPath)
		return ""
	}
	c := &http.Client{Timeout: 700 * time.Millisecond}
	resp, err := c.Get(url + "api/state")
	if err != nil {
		_ = os.Remove(lockPath)
		return ""
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ""
	}
	return url
}
