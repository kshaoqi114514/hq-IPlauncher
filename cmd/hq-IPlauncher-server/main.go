// hq-IPlauncher-server 是无界面公网中转服务端入口，与桌面端共享同一代码库。
package main

import (
	"fmt"
	"os"

	"hqip/internal/servercmd"
)

func main() {
	if err := servercmd.Run(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "启动失败：%v\n", err)
		os.Exit(1)
	}
}
