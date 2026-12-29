// hq-IPlauncher 是 Windows 桌面端入口：启动本地管理界面并用系统浏览器承载 UI。
package main

import (
	"flag"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"hqip/internal/app"
	"hqip/internal/config"
	"hqip/internal/servercmd"
	"hqip/internal/uish"
	"hqip/web"
)

func main() {
	serverMode := flag.Bool("server", false, "以无界面公网中转服务端模式运行")
	noOpen := flag.Bool("no-open", false, "启动后不自动打开浏览器")
	flag.Parse()

	if *serverMode {
		var rest []string
		for _, a := range os.Args[1:] {
			if a == "-server" || a == "--server" {
				continue
			}
			rest = append(rest, a)
		}
		if err := servercmd.Run(rest); err != nil {
			uish.MessageBox("hq-IPlauncher 服务端启动失败", err.Error())
			os.Exit(1)
		}
		return
	}
	if err := runDesktop(*noOpen); err != nil {
		uish.MessageBox("hq-IPlauncher 启动失败", err.Error())
		os.Exit(1)
	}
}

func runDesktop(noOpen bool) error {
	dir, err := config.EnsureDir()
	if err != nil {
		return err
	}
	// GUI 构建没有控制台，把运行时 panic 堆栈落盘，便于排查。
	if f, ferr := os.OpenFile(filepath.Join(dir, "crash.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); ferr == nil {
		os.Stderr = f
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
