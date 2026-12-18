package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"
)

const (
	apiAddr = "127.0.0.1:18474"
	pageURL = "http://127.0.0.1:5173/console/"
)

func serve(mux *http.ServeMux) error {
	listener, err := net.Listen("tcp", apiAddr)
	if errors.Is(err, syscall.EADDRINUSE) {
		client := http.Client{Timeout: time.Second}
		resp, err := client.Head("http://" + apiAddr)
		if err == nil {
			resp.Body.Close()
			if resp.Header.Get("X-Gql2sql-Console") == pageURL {
				fmt.Println("开发服务已启动，打开", pageURL)
				return nil
			}
		}
		return fmt.Errorf("演示接口端口 %s 已被占用", apiAddr)
	}
	if err != nil {
		return err
	}
	defer listener.Close()
	mux.HandleFunc("HEAD /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Gql2sql-Console", pageURL)
	})
	go http.Serve(listener, mux)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	vite := exec.CommandContext(ctx, "node", "node_modules/vite/bin/vite.js", "--host", "127.0.0.1", "--port", "5173", "--strictPort", "--base", "/console/")
	vite.Dir = "../../extensions/console/ui"
	vite.Stdin, vite.Stdout, vite.Stderr = os.Stdin, os.Stdout, os.Stderr
	err = vite.Run()
	if ctx.Err() != nil {
		return nil
	}
	return err
}
