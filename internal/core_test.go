package core_test

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"turbodm/internal/batch"
	"turbodm/internal/engine"
	"turbodm/internal/grabber"
	"turbodm/internal/manager"
	"turbodm/internal/models"
	"turbodm/internal/probe"
	"turbodm/internal/server"
	"turbodm/internal/util"
)

func sha256Hex(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func encryptAES128CBC(plain, key, iv []byte) []byte {
	pad := aes.BlockSize - (len(plain) % aes.BlockSize)
	padded := append(append([]byte(nil), plain...), bytes.Repeat([]byte{byte(pad)}, pad)...)
	block, _ := aes.NewCipher(key)
	out := make([]byte, len(padded))
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(out, padded)
	return out
}

func waitItem(t *testing.T, dm *manager.DownloadManager, id string, pred func(models.DownloadItem) bool, timeout time.Duration) models.DownloadItem {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if snap, ok := dm.TryGetItemSnapshot(id); ok && pred(snap) {
			return snap
		}
		time.Sleep(30 * time.Millisecond)
	}
	snap, _ := dm.TryGetItemSnapshot(id)
	return snap
}

func newMockServer(t *testing.T) (*httptest.Server, []byte, string, []byte, string, string, *atomic.Int64) {
	t.Helper()
	large := make([]byte, 2*1024*1024)
	for i := range large {
		large[i] = byte((i*31 + 17) & 0xff)
	}
	largeHash := sha256Hex(large)

	small := make([]byte, 128*1024)
	for i := range small {
		small[i] = byte((i*13 + 7) & 0xff)
	}
	smallHash := sha256Hex(small)

	aesKey := []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16}
	hlsInit := []byte{'I', 'N', 'I', 'T', 1, 2}
	hlsExpected := append([]byte(nil), hlsInit...)
	var hlsSegs [][]byte
	for s := 0; s < 3; s++ {
		raw := bytes.Repeat([]byte{byte(0x40 + s)}, 4096)
		hlsExpected = append(hlsExpected, raw...)
		iv := make([]byte, 16)
		seq := 10 + s
		iv[12] = byte(seq >> 24)
		iv[13] = byte(seq >> 16)
		iv[14] = byte(seq >> 8)
		iv[15] = byte(seq)
		hlsSegs = append(hlsSegs, encryptAES128CBC(raw, aesKey, iv))
	}
	hlsHash := sha256Hex(hlsExpected)

	var nonRangeGetBytes atomic.Int64

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		serveBytes := func(data []byte, ct string, allowRange, slow bool) {
			total := int64(len(data))
			start, end := int64(0), total-1
			code := http.StatusOK
			if allowRange && strings.HasPrefix(r.Header.Get("Range"), "bytes=") {
				spec := strings.TrimPrefix(r.Header.Get("Range"), "bytes=")
				if parts := strings.SplitN(spec, "-", 2); len(parts) == 2 {
					start, _ = strconv.ParseInt(parts[0], 10, 64)
					if parts[1] != "" {
						e, _ := strconv.ParseInt(parts[1], 10, 64)
						if e < end {
							end = e
						}
					}
					code = http.StatusPartialContent
				}
			}
			length := end - start + 1
			w.Header().Set("Content-Type", ct)
			w.Header().Set("Content-Length", strconv.FormatInt(length, 10))
			if allowRange {
				w.Header().Set("Accept-Ranges", "bytes")
			}
			if code == http.StatusPartialContent {
				w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, total))
			}
			w.WriteHeader(code)
			if r.Method == http.MethodHead {
				return
			}
			for pos := start; pos <= end; {
				ch := int64(16384)
				if end-pos+1 < ch {
					ch = end - pos + 1
				}
				n, err := w.Write(data[pos : pos+ch])
				if !allowRange && r.URL.Path == "/no_range_probe.bin" {
					nonRangeGetBytes.Add(int64(n))
				}
				if err != nil {
					return
				}
				if fl, ok := w.(http.Flusher); ok {
					fl.Flush()
				}
				pos += ch
				if slow {
					time.Sleep(5 * time.Millisecond)
				}
			}
		}

		switch r.URL.Path {
		case "/large.bin":
			serveBytes(large, "application/octet-stream", true, false)
		case "/large_slow.bin":
			serveBytes(large, "application/octet-stream", true, true)
		case "/small.bin":
			serveBytes(small, "application/octet-stream", true, false)
		case "/no_range.bin":
			serveBytes(small, "application/octet-stream", false, false)
		case "/no_range_probe.bin":
			serveBytes(large, "application/octet-stream", false, true)
		case "/master.m3u8":
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			_, _ = w.Write([]byte("#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=1200000,RESOLUTION=1280x720\n/media.m3u8\n"))
		case "/media.m3u8":
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			_, _ = w.Write([]byte("#EXTM3U\n#EXT-X-MEDIA-SEQUENCE:10\n#EXT-X-MAP:URI=\"/init.bin\"\n#EXT-X-KEY:METHOD=AES-128,URI=\"/key.bin\"\n#EXTINF:4.0,\n/seg0.bin\n#EXTINF:4.0,\n/seg1.bin\n#EXTINF:4.0,\n/seg2.bin\n#EXT-X-ENDLIST\n"))
		case "/init.bin":
			serveBytes(hlsInit, "application/octet-stream", true, false)
		case "/key.bin":
			serveBytes(aesKey, "application/octet-stream", false, false)
		case "/seg0.bin":
			serveBytes(hlsSegs[0], "video/mp2t", true, false)
		case "/seg1.bin":
			serveBytes(hlsSegs[1], "video/mp2t", true, false)
		case "/seg2.bin":
			serveBytes(hlsSegs[2], "video/mp2t", true, false)
		case "/page.html":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html><body><a href="/files/movie.mp4">Video</a><a href="/sub.html">Next</a></body></html>`))
		case "/sub.html":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html><body><a href="/docs/guide.pdf">Guide</a></body></html>`))
		default:
			http.NotFound(w, r)
		}
	}))
	return srv, large, largeHash, small, smallHash, hlsHash, &nonRangeGetBytes
}

func TestMultiSegmentAndLiveScale(t *testing.T) {
	srv, large, largeHash, _, smallHash, hlsHash, nonRangeBytes := newMockServer(t)
	defer srv.Close()

	t.Run("MultiSegmentIntegrity", func(t *testing.T) {
		root := t.TempDir()
		dm := manager.New(filepath.Join(root, "data"), filepath.Join(root, "dl"))
		defer dm.Shutdown()
		s := dm.GetSettingsSnapshot()
		s.UseCategorySubfolders = false
		dm.UpdateSettings(s)

		item := dm.AddDownload(manager.AddDownloadOpts{URL: srv.URL + "/large.bin", FileName: "multi.bin", MaxConnections: 8, StartImmediately: true})
		done := waitItem(t, dm, item.ID, func(d models.DownloadItem) bool {
			return d.Status == models.StatusCompleted || d.Status == models.StatusError
		}, 15*time.Second)
		if done.Status != models.StatusCompleted || done.SHA256 != largeHash {
			t.Fatalf("multi-segment failed: status=%v err=%s sha=%s", done.Status, done.ErrorMessage, done.SHA256)
		}
		if len(done.Segments) < 8 {
			t.Fatalf("expected >= 8 segments, got %d", len(done.Segments))
		}
	})

	t.Run("PauseResumeAndLiveScaling", func(t *testing.T) {
		root := t.TempDir()
		dm := manager.New(filepath.Join(root, "data"), filepath.Join(root, "dl"))
		defer dm.Shutdown()
		s := dm.GetSettingsSnapshot()
		s.UseCategorySubfolders = false
		dm.UpdateSettings(s)

		item := dm.AddDownload(manager.AddDownloadOpts{URL: srv.URL + "/large_slow.bin", FileName: "scale.bin", MaxConnections: 2, StartImmediately: false})
		dm.SetItemSpeedLimit(item.ID, 384*1024)
		dm.StartDownload(item.ID)

		waitItem(t, dm, item.ID, func(d models.DownloadItem) bool {
			return d.Status == models.StatusDownloading && d.DownloadedBytes >= 32*1024
		}, 8*time.Second)

		if !dm.UpdateItemMaxConnections(item.ID, 12) {
			t.Fatal("failed live scale UP")
		}
		splitUp := waitItem(t, dm, item.ID, func(d models.DownloadItem) bool { return len(d.Segments) >= 8 }, 8*time.Second)
		if len(splitUp.Segments) < 8 {
			t.Fatalf("expected >= 8 segments after scale UP, got %d", len(splitUp.Segments))
		}

		dm.PauseDownload(item.ID)
		paused := waitItem(t, dm, item.ID, func(d models.DownloadItem) bool { return d.Status == models.StatusPaused }, 8*time.Second)
		if paused.Status != models.StatusPaused {
			t.Fatalf("expected paused, got %v", paused.Status)
		}

		dm.SetItemSpeedLimit(item.ID, 0)
		if !dm.RefreshURL(item.ID, srv.URL+"/large.bin") {
			t.Fatal("RefreshURL failed")
		}
		dm.StartDownload(item.ID)
		done := waitItem(t, dm, item.ID, func(d models.DownloadItem) bool {
			return d.Status == models.StatusCompleted || d.Status == models.StatusError
		}, 15*time.Second)
		if done.Status != models.StatusCompleted || done.SHA256 != largeHash {
			t.Fatalf("resumed download failed: status=%v err=%s", done.Status, done.ErrorMessage)
		}
	})

	t.Run("NonResumableFallbackAndFastProbe", func(t *testing.T) {
		s := util.DefaultSettings(t.TempDir(), t.TempDir())
		t0 := time.Now()
		pr := probe.Probe(context.Background(), srv.URL+"/no_range_probe.bin", s, nil)
		dt := time.Since(t0)
		if !pr.Success || pr.IsResumable {
			t.Fatalf("unexpected probe result: %+v", pr)
		}
		if dt > 1200*time.Millisecond || nonRangeBytes.Load() >= int64(len(large)) {
			t.Fatalf("probe took too long (%v) or downloaded full body (%d)", dt, nonRangeBytes.Load())
		}

		root := t.TempDir()
		dm := manager.New(filepath.Join(root, "data"), filepath.Join(root, "dl"))
		defer dm.Shutdown()
		dm.UpdateSettings(s)
		it := dm.AddDownload(manager.AddDownloadOpts{URL: srv.URL + "/no_range.bin", FileName: "nr.bin", MaxConnections: 8, StartImmediately: true})
		done := waitItem(t, dm, it.ID, func(d models.DownloadItem) bool {
			return d.Status == models.StatusCompleted || d.Status == models.StatusError
		}, 10*time.Second)
		if done.Status != models.StatusCompleted || done.SHA256 != smallHash {
			t.Fatalf("non-range fallback failed: status=%v err=%s", done.Status, done.ErrorMessage)
		}
	})

	t.Run("HLS_AES128_Decrypt", func(t *testing.T) {
		root := t.TempDir()
		dm := manager.New(filepath.Join(root, "data"), filepath.Join(root, "dl"))
		defer dm.Shutdown()
		s := dm.GetSettingsSnapshot()
		s.UseCategorySubfolders = false
		dm.UpdateSettings(s)

		it := dm.AddDownload(manager.AddDownloadOpts{URL: srv.URL + "/master.m3u8", FileName: "stream.ts", MaxConnections: 2, StartImmediately: true, IsHLS: true})
		done := waitItem(t, dm, it.ID, func(d models.DownloadItem) bool {
			return d.Status == models.StatusCompleted || d.Status == models.StatusError
		}, 10*time.Second)
		if done.Status != models.StatusCompleted || done.SHA256 != hlsHash {
			t.Fatalf("HLS failed: status=%v err=%s sha=%s want=%s", done.Status, done.ErrorMessage, done.SHA256, hlsHash)
		}
	})

	t.Run("BatchGrabberVideoPresetsAndBridge", func(t *testing.T) {
		ex := batch.ExpandPattern("https://ex.com/f_[01-03].zip")
		if len(ex) != 3 || ex[0] != "https://ex.com/f_01.zip" || ex[2] != "https://ex.com/f_03.zip" {
			t.Fatalf("batch expand mismatch: %v", ex)
		}
		s := util.DefaultSettings(t.TempDir(), t.TempDir())
		links := grabber.Grab(context.Background(), srv.URL+"/page.html", s, grabber.PresetDocuments, 1, true)
		foundPDF := false
		for _, l := range links {
			if l.FileName == "guide.pdf" {
				foundPDF = true
			}
		}
		if !foundPDF {
			t.Fatalf("grabber missed guide.pdf: %+v", links)
		}

		if engine.IsKnownVideoSiteURL("https://netflix.com/watch/1") {
			t.Fatal("netflix.com falsely matched video site host")
		}
		if !engine.IsKnownVideoSiteURL("https://www.youtube.com/watch?v=123") {
			t.Fatal("youtube.com should match video site host")
		}

		root := t.TempDir()
		dm := manager.New(filepath.Join(root, "data"), filepath.Join(root, "dl"))
		defer dm.Shutdown()
		srvHTTP := server.New(dm)
		if err := srvHTTP.Start("127.0.0.1", 0); err != nil {
			t.Fatal(err)
		}
		defer srvHTTP.Stop()

		resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/api/ping", srvHTTP.Port()))
		if err != nil || resp.StatusCode != 200 {
			t.Fatalf("bridge /api/ping failed: %v", err)
		}
		var pingMap map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&pingMap)
		resp.Body.Close()
		if pingMap["app"] != "TurboDM" {
			t.Fatalf("unexpected ping payload: %v", pingMap)
		}
	})
}
