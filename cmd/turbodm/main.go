package main

import (
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"turbodm/internal/manager"
	"turbodm/internal/models"
	"turbodm/internal/server"
	"turbodm/internal/util"
)

var Version = "1.0.0"

func runCliDownload(args []string, dataDir, dlDir string) int {
	fs := flag.NewFlagSet("download", flag.ExitOnError)
	outName := fs.String("o", "", "Output filename")
	conns := fs.Int("c", 8, "Connections (1-32)")
	_ = fs.Parse(args)
	if fs.NArg() < 1 {
		fmt.Fprintln(os.Stderr, "Usage: turbodm download <url> [-o filename] [-c connections]")
		return 1
	}
	targetURL := fs.Arg(0)
	if !util.IsHTTPURL(targetURL) {
		fmt.Fprintln(os.Stderr, "Invalid HTTP/HTTPS URL:", targetURL)
		return 1
	}

	mgr := manager.New(dataDir, dlDir)
	defer mgr.Shutdown()

	item := mgr.AddDownload(manager.AddDownloadOpts{
		URL:              targetURL,
		FileName:         *outName,
		SaveDirectory:    dlDir,
		MaxConnections:   *conns,
		StartImmediately: true,
	})

	for {
		snap, ok := mgr.TryGetItemSnapshot(item.ID)
		if !ok {
			return 1
		}
		fmt.Printf("\r[%s] %.1f%% (%s / %s) %s   ",
			snap.FileName,
			snap.ProgressPercent(),
			util.FormatBytes(snap.DownloadedBytes),
			util.FormatBytes(snap.TotalBytes),
			util.FormatSpeed(snap.SpeedBps),
		)
		if snap.Status == models.StatusCompleted {
			fmt.Printf("\nCompleted: %s (SHA256: %s)\n", snap.DestinationPath(), snap.SHA256)
			return 0
		}
		if snap.Status == models.StatusError {
			fmt.Fprintf(os.Stderr, "\nError: %s\n", snap.ErrorMessage)
			return 1
		}
		time.Sleep(250 * time.Millisecond)
	}
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "download" {
		os.Exit(runCliDownload(os.Args[2:], util.DefaultDataDir(), util.DefaultDownloadDir()))
	}

	host := flag.String("host", "127.0.0.1", "Bind address")
	port := flag.Int("port", 49271, "HTTP/Bridge port (0 for random)")
	dataDir := flag.String("data-dir", "", "State & temp data directory")
	dlDir := flag.String("download-dir", "", "Default download directory")
	headless := flag.Bool("headless", false, "Do not open browser window automatically")
	noBrowser := flag.Bool("no-browser", false, "Alias for --headless")
	showVer := flag.Bool("version", false, "Print version and exit")
	flag.Parse()

	if *showVer {
		fmt.Printf("TurboDM Universal v%s (%s/%s)\n", Version, runtime.GOOS, runtime.GOARCH)
		return
	}

	dDir := strings.TrimSpace(*dataDir)
	if dDir == "" {
		dDir = util.DefaultDataDir()
	}
	saveDir := strings.TrimSpace(*dlDir)
	if saveDir == "" {
		saveDir = util.DefaultDownloadDir()
	}

	mgr := manager.New(dDir, saveDir)
	defer mgr.Shutdown()

	s := mgr.GetSettingsSnapshot()
	usePort := *port
	if usePort == 49271 && s.BrowserBridgePort > 0 {
		usePort = s.BrowserBridgePort
	}

	srv := server.New(mgr)
	if err := srv.Start(*host, usePort); err != nil {
		// Fallback to any free port if 49271 is already bound
		if err2 := srv.Start(*host, 0); err2 != nil {
			fmt.Fprintf(os.Stderr, "Failed to start TurboDM server: %v\n", err)
			os.Exit(1)
		}
	}
	defer srv.Stop()

	uiURL := fmt.Sprintf("http://%s:%d/", *host, srv.Port())
	if *host == "0.0.0.0" {
		uiURL = fmt.Sprintf("http://127.0.0.1:%d/", srv.Port())
	}
	fmt.Printf("TurboDM Universal v%s (%s/%s)\n", Version, runtime.GOOS, runtime.GOARCH)
	fmt.Printf("UI & Browser Bridge: %s\n", uiURL)
	fmt.Printf("Downloads Dir: %s\n", filepath.Clean(saveDir))

	if !*headless && !*noBrowser {
		util.OpenBrowserApp(uiURL)
	}

	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	<-sigCh
	fmt.Println("\nShutting down TurboDM...")
}
