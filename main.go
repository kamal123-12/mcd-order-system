package main

import (
	"context"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
)

var logger *log.Logger

func initLogger() func() {
	logDir := "logs"
	if err := os.MkdirAll(logDir, 0755); err != nil {
		log.Fatalf("failed to create log directory: %v", err)
	}

	logFile, err := os.OpenFile(filepath.Join(logDir, "order.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		log.Fatalf("failed to open log file: %v", err)
	}

	// 標準出力とファイルへの同時出力
	mw := io.MultiWriter(os.Stdout, logFile)
	logger = log.New(mw, "", log.LstdFlags)

	return func() {
		logFile.Close()
	}
}

func main() {
	closeLog := initLogger()
	defer closeLog()

	logger.Println("[INFO] Starting server initialization...")

	// データベース初期化
	if err := InitDB(); err != nil {
		logger.Fatalf("[CRITICAL] Database initialization failed: %v", err)
	}
	defer CloseDB()

	// Go 1.22+ 標準マルチプレクサの定義
	mux := http.NewServeMux()

	// 注文管理機能ルーティング
	mux.HandleFunc("POST /api/orders", HandlePostOrders)
	mux.HandleFunc("GET /api/orders", HandleGetOrders)
	mux.HandleFunc("GET /api/orders/{orderNo}", HandleGetOrderDetails)
	mux.HandleFunc("PUT /api/orders/{orderNo}/status", HandlePutOrderStatus)

	// フロント掲示板機能ルーティング
	mux.HandleFunc("POST /api/board", HandlePostBoard)

	// 厨房機能ルーティング
	mux.HandleFunc("POST /api/kitchen", HandlePostKitchen)

	// CORS ミドルウェアの適用
	handlerWithCORS := CORS(mux)

	server := &http.Server{
		Addr:         "0.0.0.0:8080",
		Handler:      handlerWithCORS,
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 15 * time.Second,
		IdleTimeout:  60 * time.Second,
	}

	// サーバーをバックグラウンドで起動
	go func() {
		logger.Printf("[INFO] Server is listening on http://%s\n", server.Addr)
		if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			logger.Fatalf("[CRITICAL] Server listen failed: %v", err)
		}
	}()

	// グレースフルシャットダウン処理
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	<-stop

	logger.Println("[INFO] Shutting down server gracefully...")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := server.Shutdown(ctx); err != nil {
		logger.Fatalf("[CRITICAL] Server forced to shutdown: %v", err)
	}

	logger.Println("[INFO] Server stopped safely.")
}