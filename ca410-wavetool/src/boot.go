package main

import (
	"os"
)

// main 分派四种模式：GUI / auto / watch / serve。
// 控制台版与 GUI 版共用同一份代码，
// 区别只在编译时的 -H=windowsgui 链接参数。
func main() {
	args := os.Args[1:]
	for _, a := range args {
		switch a {
		case "--serve", "/serve":
			os.Exit(serveMode(args))
		case "--watch", "/watch":
			os.Exit(watchMode(args))
		}
	}
	if wantAuto(args) {
		os.Exit(runAuto(args))
	}
	runGUI()
}
