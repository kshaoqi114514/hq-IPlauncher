// Package web 内嵌前端资源。
package web

import "embed"

// FS 是内嵌的静态资源。
//
//go:embed index.html app.css app.js
var FS embed.FS
