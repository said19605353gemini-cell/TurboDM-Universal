package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"math"
	"net"
	"net/http"
	"os"
	"runtime"
	"strings"
	"time"
	"turbodm/internal/batch"
	"turbodm/internal/grabber"
	"turbodm/internal/manager"
	"turbodm/internal/models"
	"turbodm/internal/probe"
	"turbodm/internal/ui"
	"turbodm/internal/util"
)

const AppVersion = "1.0.0"

type Server struct {
	mgr      *manager.DownloadManager
	httpSrv  *http.Server
	listener net.Listener
	port     int
}

func New(mgr *manager.DownloadManager) *Server {
	return &Server{mgr: mgr}
}

func (s *Server) Port() int {
	return s.port
}

func (s *Server) Start(host string, port int) error {
	if host == "" {
		host = "127.0.0.1"
	}
	ln, err := net.Listen("tcp", fmt.Sprintf("%s:%d", host, port))
	if err != nil {
		return err
	}
	s.listener = ln
	s.port = ln.Addr().(*net.TCPAddr).Port

	mux := http.NewServeMux()
	s.registerRoutes(mux)

	s.httpSrv = &http.Server{
		Handler: corsMiddleware(mux),
	}
	go func() {
		_ = s.httpSrv.Serve(ln)
	}()
	return nil
}

func (s *Server) Stop() {
	if s.httpSrv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = s.httpSrv.Shutdown(ctx)
	}
}

func corsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) registerRoutes(mux *http.ServeMux) {
	webFS, _ := fs.Sub(ui.WebAssets, "web")
	fileSrv := http.FileServer(http.FS(webFS))
	mux.Handle("/", fileSrv)

	// Browser Extension Bridge endpoints (100% compatible with BrowserExtension/)
	mux.HandleFunc("/api/ping", func(w http.ResponseWriter, r *http.Request) {
		stats := s.mgr.GetLiveStats()
		writeJSON(w, http.StatusOK, map[string]any{
			"app":                 "TurboDM",
			"version":             AppVersion,
			"platform":            runtime.GOOS + "/" + runtime.GOARCH,
			"status":              "ok",
			"activeCount":         stats.ActiveCount,
			"totalSpeedBps":       stats.TotalSpeed,
			"totalSpeedFormatted": util.FormatSpeed(stats.TotalSpeed),
		})
	})

	mux.HandleFunc("/api/status", func(w http.ResponseWriter, r *http.Request) {
		stats := s.mgr.GetLiveStats()
		items := s.mgr.GetItemsSnapshot()
		lang := s.mgr.GetSettingsSnapshot().Language
		lim := min(12, len(items))
		list := make([]map[string]any, 0, lim)
		for i := 0; i < lim; i++ {
			it := items[i]
			list = append(list, map[string]any{
				"id":              it.ID,
				"fileName":        it.FileName,
				"status":          models.StatusLabel(it.Status, lang),
				"progressPercent": math.Round(it.ProgressPercent()*10) / 10,
				"speedFormatted":  util.FormatSpeed(it.SpeedBps),
				"totalFormatted":  util.FormatBytes(it.TotalBytes),
			})
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"activeCount":         stats.ActiveCount,
			"totalSpeedFormatted": util.FormatSpeed(stats.TotalSpeed),
			"items":               list,
		})
	})

	mux.HandleFunc("/api/download", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false})
			return
		}
		var req models.ExternalDownloadRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || !util.IsHTTPURL(req.URL) {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "Invalid JSON or URL"})
			return
		}
		s.mgr.RaiseExternalDownload(req)
		writeJSON(w, http.StatusAccepted, map[string]any{"ok": true})
	})

	mux.HandleFunc("/api/grab", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false})
			return
		}
		var req models.ExternalGrabRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Links) == 0 {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "No links"})
			return
		}
		s.mgr.RaiseExternalGrab(req)
		writeJSON(w, http.StatusAccepted, map[string]any{"ok": true, "count": len(req.Links)})
	})

	// SSE Stream
	mux.HandleFunc("/api/events", func(w http.ResponseWriter, r *http.Request) {
		flusher, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "streaming unsupported", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")

		ch, unsub := s.mgr.Subscribe()
		defer unsub()

		_, _ = fmt.Fprintf(w, "data: {\"type\":\"connected\"}\n\n")
		flusher.Flush()

		for {
			select {
			case <-r.Context().Done():
				return
			case ev := <-ch:
				b, _ := json.Marshal(ev)
				_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
				flusher.Flush()
			}
		}
	})

	// Full Web UI State
	mux.HandleFunc("/api/state", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"version":  AppVersion,
			"platform": runtime.GOOS + "/" + runtime.GOARCH,
			"stats":    s.mgr.GetLiveStats(),
			"settings": s.mgr.GetSettingsSnapshot(),
			"queues":   s.mgr.GetQueuesSnapshot(),
			"items":    s.mgr.GetItemsSnapshot(),
		})
	})

	mux.HandleFunc("/api/probe", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false})
			return
		}
		var body struct {
			URL         string            `json:"url"`
			Referer     string            `json:"referer"`
			UserAgent   string            `json:"userAgent"`
			Cookie      string            `json:"cookie"`
			Headers     map[string]string `json:"headers"`
			IsVideoPage bool              `json:"isVideoPage"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"success": false, "errorMessage": "Geçersiz istek"})
			return
		}
		tpl := &models.DownloadItem{
			URL:           body.URL,
			Referer:       body.Referer,
			UserAgent:     body.UserAgent,
			CookieHeader:  body.Cookie,
			CustomHeaders: body.Headers,
			IsVideoPage:   body.IsVideoPage,
		}
		res := probe.Probe(r.Context(), body.URL, s.mgr.GetSettingsSnapshot(), tpl)
		writeJSON(w, http.StatusOK, res)
	})

	mux.HandleFunc("/api/items", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			writeJSON(w, http.StatusOK, s.mgr.GetItemsSnapshot())
			return
		}
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false})
			return
		}
		var body struct {
			URL                    string            `json:"url"`
			FileName               string            `json:"fileName"`
			SaveDirectory          string            `json:"saveDirectory"`
			MaxConnections         int               `json:"maxConnections"`
			QueueID                string            `json:"queueId"`
			StartImmediately       bool              `json:"startImmediately"`
			IsHLS                  bool              `json:"isHls"`
			Referer                string            `json:"referer"`
			UserAgent              string            `json:"userAgent"`
			Cookie                 string            `json:"cookie"`
			Headers                map[string]string `json:"headers"`
			Description            string            `json:"description"`
			KnownTotalBytes        int64             `json:"knownTotalBytes"`
			KnownResumable         bool              `json:"knownResumable"`
			IsVideoPage            bool              `json:"isVideoPage"`
			SelectedFormatSelector string            `json:"selectedFormatSelector"`
			AudioOnly              bool              `json:"audioOnly"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || !util.IsHTTPURL(body.URL) {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "Geçersiz URL"})
			return
		}
		item := s.mgr.AddDownload(manager.AddDownloadOpts{
			URL:                    body.URL,
			FileName:               body.FileName,
			SaveDirectory:          body.SaveDirectory,
			MaxConnections:         body.MaxConnections,
			QueueID:                body.QueueID,
			StartImmediately:       body.StartImmediately,
			IsHLS:                  body.IsHLS,
			Referer:                body.Referer,
			UserAgent:              body.UserAgent,
			Cookie:                 body.Cookie,
			CustomHeaders:          body.Headers,
			Description:            body.Description,
			KnownTotalBytes:        body.KnownTotalBytes,
			KnownResumable:         body.KnownResumable,
			IsVideoPage:            body.IsVideoPage,
			SelectedFormatSelector: body.SelectedFormatSelector,
			AudioOnly:              body.AudioOnly,
		})
		writeJSON(w, http.StatusCreated, item)
	})

	mux.HandleFunc("/api/items/", func(w http.ResponseWriter, r *http.Request) {
		rest := strings.TrimPrefix(r.URL.Path, "/api/items/")
		parts := strings.Split(strings.Trim(rest, "/"), "/")
		if len(parts) == 0 || parts[0] == "" {
			writeJSON(w, http.StatusNotFound, map[string]any{"ok": false})
			return
		}
		id := parts[0]
		action := ""
		if len(parts) > 1 {
			action = parts[1]
		}

		if r.Method == http.MethodDelete && action == "" {
			delDisk := r.URL.Query().Get("disk") == "1"
			ok := s.mgr.DeleteDownload(id, delDisk)
			writeJSON(w, http.StatusOK, map[string]any{"ok": ok})
			return
		}
		if r.Method == http.MethodPatch && action == "" {
			var body struct {
				URL            *string `json:"url"`
				MaxConnections *int    `json:"maxConnections"`
				SpeedLimitKBps *int64  `json:"speedLimitKBps"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false})
				return
			}
			if body.URL != nil {
				if !s.mgr.RefreshURL(id, *body.URL) {
					writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "Geçersiz URL"})
					return
				}
			}
			if body.MaxConnections != nil {
				s.mgr.UpdateItemMaxConnections(id, *body.MaxConnections)
			}
			if body.SpeedLimitKBps != nil {
				lim := *body.SpeedLimitKBps
				if lim < 0 {
					lim = 0
				}
				s.mgr.SetItemSpeedLimit(id, lim*1024)
			}
			writeJSON(w, http.StatusOK, map[string]any{"ok": true})
			return
		}
		if r.Method == http.MethodPost {
			switch action {
			case "start":
				writeJSON(w, http.StatusOK, map[string]any{"ok": s.mgr.StartDownload(id)})
			case "pause":
				writeJSON(w, http.StatusOK, map[string]any{"ok": s.mgr.PauseDownload(id)})
			case "redownload":
				writeJSON(w, http.StatusOK, map[string]any{"ok": s.mgr.RedownloadItem(id)})
			case "checksum":
				it, ok := s.mgr.TryGetItemSnapshot(id)
				if !ok {
					writeJSON(w, http.StatusNotFound, map[string]any{"ok": false})
					return
				}
				md5Hex, shaHex, err := util.ComputeFileChecksums(it.DestinationPath())
				if err != nil {
					writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
					return
				}
				writeJSON(w, http.StatusOK, map[string]any{"ok": true, "md5": md5Hex, "sha256": shaHex})
			case "open":
				it, ok := s.mgr.TryGetItemSnapshot(id)
				if ok {
					util.OpenFolder(it.DestinationPath())
				}
				writeJSON(w, http.StatusOK, map[string]any{"ok": ok})
			default:
				writeJSON(w, http.StatusNotFound, map[string]any{"ok": false})
			}
			return
		}
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false})
	})

	mux.HandleFunc("/api/pause-all", func(w http.ResponseWriter, r *http.Request) {
		s.mgr.PauseAll()
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	})

	mux.HandleFunc("/api/clear-completed", func(w http.ResponseWriter, r *http.Request) {
		s.mgr.ClearCompleted()
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	})

	mux.HandleFunc("/api/batch/preview", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Text string `json:"text"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		urls := batch.ParseUrlList(body.Text)
		writeJSON(w, http.StatusOK, map[string]any{"urls": urls, "count": len(urls)})
	})

	mux.HandleFunc("/api/batch/add", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Text      string `json:"text"`
			QueueID   string `json:"queueId"`
			AutoStart bool   `json:"autoStart"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		urls := batch.ParseUrlList(body.Text)
		qID := body.QueueID
		if qID == "" {
			qID = "main"
		}
		for _, u := range urls {
			s.mgr.AddDownload(manager.AddDownloadOpts{
				URL:              u,
				QueueID:          qID,
				StartImmediately: body.AutoStart,
			})
		}
		if !body.AutoStart && len(urls) > 0 {
			s.mgr.StartQueue(qID)
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "count": len(urls)})
	})

	mux.HandleFunc("/api/grab/scan", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			URL        string   `json:"url"`
			RawLinks   []string `json:"rawLinks"`
			Preset     int      `json:"preset"`
			Depth      int      `json:"depth"`
			SameDomain bool     `json:"sameDomain"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		preset := grabber.FilterPreset(body.Preset)
		if len(body.RawLinks) > 0 {
			links := grabber.FilterLinks(body.RawLinks, preset)
			writeJSON(w, http.StatusOK, map[string]any{"links": links})
			return
		}
		links := grabber.Grab(r.Context(), body.URL, s.mgr.GetSettingsSnapshot(), preset, body.Depth, body.SameDomain)
		writeJSON(w, http.StatusOK, map[string]any{"links": links})
	})

	mux.HandleFunc("/api/queues", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			writeJSON(w, http.StatusOK, s.mgr.GetQueuesSnapshot())
		case http.MethodPost:
			var body struct {
				Name          string `json:"name"`
				MaxConcurrent int    `json:"maxConcurrent"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			q := s.mgr.CreateQueue(body.Name, body.MaxConcurrent)
			writeJSON(w, http.StatusCreated, q)
		case http.MethodPut:
			var q models.DownloadQueue
			if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false})
				return
			}
			s.mgr.UpdateQueue(q)
			writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		default:
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false})
		}
	})

	mux.HandleFunc("/api/queues/", func(w http.ResponseWriter, r *http.Request) {
		rest := strings.TrimPrefix(r.URL.Path, "/api/queues/")
		parts := strings.Split(strings.Trim(rest, "/"), "/")
		if len(parts) == 0 || parts[0] == "" {
			writeJSON(w, http.StatusNotFound, map[string]any{"ok": false})
			return
		}
		id := parts[0]
		action := ""
		if len(parts) > 1 {
			action = parts[1]
		}
		if r.Method == http.MethodDelete && action == "" {
			s.mgr.DeleteQueue(id)
			writeJSON(w, http.StatusOK, map[string]any{"ok": true})
			return
		}
		if r.Method == http.MethodPost && action == "start" {
			s.mgr.StartQueue(id)
			writeJSON(w, http.StatusOK, map[string]any{"ok": true})
			return
		}
		if r.Method == http.MethodPost && action == "stop" {
			s.mgr.StopQueue(id)
			writeJSON(w, http.StatusOK, map[string]any{"ok": true})
			return
		}
		writeJSON(w, http.StatusNotFound, map[string]any{"ok": false})
	})

	mux.HandleFunc("/api/settings", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			writeJSON(w, http.StatusOK, s.mgr.GetSettingsSnapshot())
			return
		}
		if r.Method == http.MethodPut || r.Method == http.MethodPost {
			var up models.AppSettings
			if err := json.NewDecoder(r.Body).Decode(&up); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false})
				return
			}
			s.mgr.UpdateSettings(up)
			writeJSON(w, http.StatusOK, s.mgr.GetSettingsSnapshot())
			return
		}
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false})
	})

	mux.HandleFunc("/api/open-folder", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Path string `json:"path"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.Path == "" {
			body.Path = s.mgr.GetSettingsSnapshot().DefaultSaveDirectory
		}
		if _, err := os.Stat(body.Path); err == nil {
			util.OpenFolder(body.Path)
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	})
}
