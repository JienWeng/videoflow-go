package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"videoflow-go/internal/agents"
	"videoflow-go/internal/api"
	"videoflow-go/internal/config"
	"videoflow-go/internal/db"
	"videoflow-go/internal/desktop"
	"videoflow-go/internal/events"
	"videoflow-go/internal/jobs"
	"videoflow-go/internal/media"
)

func main() {
	log.Println("Starting VideoFlow Go Backend Engine...")

	desktopMode := flag.Bool("desktop", false, "serve the bundled interface and keep projects in your user data folder")
	noBrowser := flag.Bool("no-browser", false, "do not open a browser on startup")
	uiDir := flag.String("ui-dir", "", "interface directory (desktop mode)")
	bindHost := flag.String("host", "127.0.0.1", "listen address")
	flag.Parse()
	cfg := config.Load()
	if *desktopMode {
		folder, err := desktop.Configure(cfg, *uiDir)
		if err != nil {
			log.Fatal(err)
		}
		*uiDir = folder
	}
	database, err := db.Open(cfg.DatabasePath)
	if err != nil {
		log.Fatalf("Database initialization failed: %v", err)
	}
	defer database.Close()
	log.Printf("SQLite initialized at %s with WAL mode", cfg.DatabasePath)

	broker := events.NewBroker()
	mediaEngine := media.NewMediaEngine()
	if mediaEngine.Available() {
		log.Println("FFmpeg detected and available for media processing")
	} else {
		log.Println("Warning: FFmpeg not detected in PATH; probing, thumbnails, clipping, and composition audio checks disabled")
	}

	// All writing goes through the selected local session; OpenRouter reads pictures.
	agentsEngine := agents.NewAgentEngine()

	workers := jobs.NewWorkerPool(cfg, database, broker, mediaEngine)
	workers.Start()
	if err := database.InterruptOperations(); err != nil {
		log.Fatalf("Cannot recover interrupted operations: %v", err)
	}
	defer workers.Stop()

	server := api.NewServer(cfg, database, broker, workers, agentsEngine, mediaEngine)
	workers.ReconcilePending()
	defer server.Close()
	go sweepStaleWorkspaces(cfg.DatabasePath)
	addr := net.JoinHostPort(*bindHost, fmt.Sprint(cfg.Port))
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		log.Fatalf("Cannot start VideoFlow on %s: %v. Another copy may already be running.", addr, err)
	}
	// PORT=0 is used by Electron; guard and report the actual assigned port.
	addr = listener.Addr().String()
	handler := server.Router()
	if *desktopMode {
		handler = desktop.Handler(handler, *uiDir, addr)
	}
	httpServer := &http.Server{
		Addr:         addr,
		Handler:      handler,
		ReadTimeout:  5 * time.Minute,
		WriteTimeout: 5 * time.Minute,
		IdleTimeout:  120 * time.Second,
	}

	go func() {
		log.Printf("VideoFlow ready at http://%s", addr)
		if err := httpServer.Serve(listener); err != nil && err != http.ErrServerClosed {
			log.Fatalf("Server error: %v", err)
		}
	}()

	if *desktopMode && !*noBrowser {
		go func() {
			if err := desktop.OpenBrowser("http://" + addr); err != nil {
				log.Printf("Open http://%s in your browser to use VideoFlow", addr)
			}
		}()
	}

	// Graceful shutdown
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit
	log.Println("Shutting down server gracefully...")
	// Cancel background provider/media tasks before waiting for HTTP connections.
	server.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := httpServer.Shutdown(ctx); err != nil {
		log.Printf("Server forced to shutdown: %v", err)
		_ = httpServer.Close()
	}
	log.Println("VideoFlow Go backend stopped.")
}

func sweepStaleWorkspaces(dbPath string) {
	root := filepath.Join(filepath.Dir(dbPath), ".videoflow-agent-workspaces")
	cutoff := time.Now().Add(-2 * time.Hour)
	projects, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, proj := range projects {
		if !proj.IsDir() {
			continue
		}
		entries, err := os.ReadDir(filepath.Join(root, proj.Name()))
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if !entry.IsDir() || !strings.HasPrefix(entry.Name(), "ai-edit-") {
				continue
			}
			if info, statErr := entry.Info(); statErr == nil && info.ModTime().Before(cutoff) {
				_ = os.RemoveAll(filepath.Join(root, proj.Name(), entry.Name()))
			}
		}
	}
}
