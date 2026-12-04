package main

import (
	"fmt"
	"os"

	"github.com/meter-dev/meter/internal/server"
	// SQLite 后端：--db sqlite:... 时启用，编译期注册进 store.Open。
	_ "github.com/meter-dev/meter/internal/store/sqlitebackend"
)

func main() {
	if err := server.Run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
