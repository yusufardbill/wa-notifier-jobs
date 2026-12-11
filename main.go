// wa-worker: the CekServis WhatsApp worker (ADR 0012).
//
//	wa-worker               run the worker (all paired numbers)
//	wa-worker pair <nomor>  ask the running worker for a pair code
//	wa-worker pair          ask the running worker to print a QR in its log
//	wa-worker healthcheck   exit 0 when the running worker answers /healthz
//	wa-worker version
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	_ "github.com/lib/pq"           // WA_STORE_DIALECT=postgres
	_ "github.com/mattn/go-sqlite3" // WA_STORE_DIALECT=sqlite3 (default)

	"github.com/yusufardbill/wa-notifier-jobs/internal/config"
	"github.com/yusufardbill/wa-notifier-jobs/internal/httpapi"
	"github.com/yusufardbill/wa-notifier-jobs/internal/worker"
)

var version = "dev"

func main() {
	cmd := "run"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	var err error
	switch cmd {
	case "run":
		err = run()
	case "pair":
		phone := ""
		if len(os.Args) > 2 {
			phone = strings.Join(os.Args[2:], "")
		}
		err = pair(phone)
	case "healthcheck":
		err = healthcheck()
	case "version":
		fmt.Println(version)
	default:
		err = fmt.Errorf("perintah tidak dikenal: %s (run | pair [nomor] | healthcheck | version)", cmd)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	level := slog.LevelInfo
	if strings.EqualFold(cfg.LogLevel, "DEBUG") {
		level = slog.LevelDebug
	}
	log := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: level}))
	log.Info("wa-worker mulai", "version", version, "app", cfg.AppURL, "store", cfg.StoreDialect)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	manager, err := worker.New(ctx, cfg, log)
	if err != nil {
		return err
	}
	if err := manager.Start(ctx); err != nil {
		return err
	}

	srv := &http.Server{Addr: cfg.HTTPAddr, Handler: httpapi.Handler(manager, cfg.AdminToken), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("http server berhenti", "err", err)
			stop()
		}
	}()
	log.Info("siap", "http", cfg.HTTPAddr)

	<-ctx.Done()
	log.Info("berhenti")
	shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutdown)
	manager.Stop()
	return nil
}

func localURL(path string) string {
	addr := os.Getenv("HTTP_ADDR")
	if addr == "" {
		addr = ":8080"
	}
	if strings.HasPrefix(addr, ":") {
		addr = "127.0.0.1" + addr
	}
	return "http://" + addr + path
}

func pair(phone string) error {
	body, _ := json.Marshal(map[string]string{"phone": phone})
	req, _ := http.NewRequest(http.MethodPost, localURL("/admin/pair"), bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if token := os.Getenv("WA_ADMIN_TOKEN"); token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := (&http.Client{Timeout: 60 * time.Second}).Do(req)
	if err != nil {
		return fmt.Errorf("worker tidak bisa dihubungi (sudah jalan?): %w", err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	var out map[string]string
	_ = json.Unmarshal(data, &out)
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s", out["error"])
	}
	if out["code"] != "" {
		fmt.Printf("\n  KODE: %s\n\n", out["code"])
	}
	fmt.Println(out["message"])
	fmt.Println("Setelah tertaut, nomor otomatis terdaftar di CekServis sebagai cadangan/siaga.")
	return nil
}

func healthcheck() error {
	resp, err := (&http.Client{Timeout: 3 * time.Second}).Get(localURL("/healthz"))
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return nil
}
