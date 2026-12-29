//go:build !windows

// Package uish 提供最小的桌面外壳能力（非 Windows 平台仅提示手动打开）。
package uish

import "errors"

// Open 在非 Windows 平台返回错误，由调用方打印地址。
func Open(url string) error {
	return errors.New("请手动在浏览器中打开 " + url)
}

// MessageBox 在非 Windows 平台不执行任何操作。
func MessageBox(title, text string) {}
