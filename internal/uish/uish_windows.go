//go:build windows

// Package uish 提供最小的桌面外壳能力：调用系统默认浏览器打开本地控制台。
// 仅使用 syscall + reflect，不引入 unsafe，也不执行任何外部命令。
package uish

import (
	"errors"
	"reflect"
	"syscall"
)

var (
	shell32          = syscall.NewLazyDLL("shell32.dll")
	user32           = syscall.NewLazyDLL("user32.dll")
	procShellExecute = shell32.NewProc("ShellExecuteW")
	procMessageBox   = user32.NewProc("MessageBoxW")
)

func ptr(v any) uintptr { return reflect.ValueOf(v).Pointer() }

// Open 用系统默认浏览器打开 URL。
func Open(url string) error {
	op, err := syscall.UTF16PtrFromString("open")
	if err != nil {
		return err
	}
	u, err := syscall.UTF16PtrFromString(url)
	if err != nil {
		return err
	}
	r, _, _ := procShellExecute.Call(0, ptr(op), ptr(u), 0, 0, 1)
	if r <= 32 {
		return errors.New("无法启动系统浏览器，请手动访问 " + url)
	}
	return nil
}

// MessageBox 显示一个错误对话框（仅用于启动失败等致命提示）。
func MessageBox(title, text string) {
	t, err := syscall.UTF16PtrFromString(title)
	if err != nil {
		return
	}
	b, err := syscall.UTF16PtrFromString(text)
	if err != nil {
		return
	}
	_, _, _ = procMessageBox.Call(0, ptr(b), ptr(t), 0x10)
}
