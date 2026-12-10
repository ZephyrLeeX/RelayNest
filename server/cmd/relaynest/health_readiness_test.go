package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestMainProductionReadinessThroughTLS(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	db := filepath.Join(dir, "hub.sqlite")
	volume := filepath.Join(dir, "media")
	proxy := httptest.NewTLSServer(httputil.NewSingleHostReverseProxy(&url.URL{Scheme: "http", Host: address}))
	defer proxy.Close()

	// 使用实际启动路径和绑定的 SQLite/附件卷，如同外部 TLS 代理后的生产进程。
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- runServer(ctx, []string{"-listen", address, "-db", db,
			"-attachments-dir", volume, "-external-origin", proxy.URL})
	}()
	defer func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(7 * time.Second):
			t.Error("就绪测试进程未停止")
		}
	}()
	deadline := time.Now().Add(10 * time.Second)
	for {
		conn, err := net.DialTimeout("tcp", address, 100*time.Millisecond)
		if err == nil {
			conn.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("生产入口未监听: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}

	client := proxy.Client()
	client.Timeout = 3 * time.Second
	check := func(path string, wantStatus int) {
		t.Helper()
		resp, err := client.Get(proxy.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		wantBody := "ok\n"
		if wantStatus == http.StatusServiceUnavailable {
			wantBody = "unavailable\n"
		}
		if err != nil || resp.TLS == nil || resp.StatusCode != wantStatus || string(body) != wantBody ||
			resp.Header.Get("Cache-Control") != "no-store" ||
			resp.Header.Get("Content-Type") != "text/plain; charset=utf-8" ||
			resp.Header.Get("X-Content-Type-Options") != "nosniff" {
			t.Fatalf("%s: status=%d body=%q headers=%v err=%v", path, resp.StatusCode, body, resp.Header, err)
		}
	}
	rename := func(from, to string) {
		t.Helper()
		if err := os.Rename(from, to); err != nil {
			t.Fatal(err)
		}
	}
	check("/health/live", 200)
	check("/health/ready", 200)

	rename(db, db+".moved")
	check("/health/ready", 503)
	check("/health/live", 200)
	rename(db+".moved", db)
	check("/health/ready", 200)

	rename(volume, volume+".moved")
	check("/health/ready", 503)
	check("/health/live", 200)
	if err := os.Mkdir(volume, 0700); err != nil {
		t.Fatal(err)
	}
	check("/health/ready", 503)
	if err := os.Remove(volume); err != nil {
		t.Fatal(err)
	}
	rename(volume+".moved", volume)
	check("/health/ready", 200)
}
