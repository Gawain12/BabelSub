package main

import (
	_ "embed"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"

	"github.com/Gawain12/BabelSub/pkg/config"
)

//go:embed web/index.html
var indexHTML []byte

var version = "0.2.1"

func main() {
	args := os.Args[1:]
	switch {
	case len(args) == 0:
		// 不带参数只显示帮助，避免误启动常驻 Web 服务
		printHelp()
		return
	case args[0] == "web" || args[0] == "serve":
		runServer(args[1:])
		return
	case strings.HasPrefix(args[0], "-") && !isHelpOrVersion(args[0]):
		// 兼容旧用法: babelsub --port 18980
		runServer(args)
		return
	}
	handleCLI()
}

func isHelpOrVersion(a string) bool {
	switch a {
	case "-h", "-help", "--help", "-v", "-version", "--version":
		return true
	}
	return false
}

func runServer(args []string) {
	fs := flag.NewFlagSet("web", flag.ExitOnError)
	port := fs.Int("port", 18980, "Web/API server port")
	listen := fs.String("listen", "0.0.0.0", "监听地址；只在本机使用可设为 127.0.0.1")
	fs.Parse(args)

	cfg, err := config.LoadConfig()
	if err != nil {
		log.Printf("Warning: failed to load config: %v", err)
		cfg = config.DefaultConfig()
	}

	s := newServer(cfg)

	addr := fmt.Sprintf("%s:%d", *listen, *port)
	fmt.Printf("====================================================================\n")
	fmt.Printf(" BabelSub (巴别字幕) v%s - 媒体库外语双语字幕系统\n", version)
	fmt.Printf(" 控制台地址: http://localhost:%d\n", *port)
	fmt.Printf(" 配置文件: %s\n", config.ConfigFilePath())
	fmt.Printf(" 按 Ctrl+C 停止服务\n")
	fmt.Printf("====================================================================\n")

	if err := http.ListenAndServe(addr, s.routes()); err != nil {
		log.Fatalf("Server error: %v", err)
	}
}
