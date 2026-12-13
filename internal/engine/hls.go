package engine

import (
	"bufio"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"turbodm/internal/httpclient"
	"turbodm/internal/models"
	"turbodm/internal/throttle"
	"turbodm/internal/util"
)

type hlsEntry struct {
	seq           int
	url           string
	keyURL        string
	hasExplicitIV bool
	explicitIV    []byte
}

func hlsSegPath(workDir string, idx int) string {
	return filepath.Join(workDir, fmt.Sprintf("seg_%06d.bin", idx))
}

func extractQuotedAttr(line, attr string) string {
	lower := strings.ToLower(line)
	needle := strings.ToLower(attr) + `="`
	pos := strings.Index(lower, needle)
	if pos < 0 {
		return ""
	}
	start := pos + len(needle)
	end := strings.IndexByte(line[start:], '"')
	if end < 0 {
		return ""
	}
	return line[start : start+end]
}

func extractTokenAttr(line, attr string) string {
	lower := strings.ToLower(line)
	needle := strings.ToLower(attr) + "="
	pos := strings.Index(lower, needle)
	if pos < 0 {
		return ""
	}
	start := pos + len(needle)
	end := strings.IndexByte(line[start:], ',')
	if end < 0 {
		return strings.TrimSpace(line[start:])
	}
	return strings.TrimSpace(line[start : start+end])
}

func parseHexIV(raw string) []byte {
	raw = strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(raw), "0x"), "0X")
	for len(raw) < 32 {
		raw = "0" + raw
	}
	b, err := hex.DecodeString(raw[:32])
	if err != nil || len(b) != 16 {
		return make([]byte, 16)
	}
	return b
}

func seqIV(seq int) []byte {
	iv := make([]byte, 16)
	binary.BigEndian.PutUint32(iv[12:], uint32(seq))
	return iv
}

func decryptAES128CBC(ciphertext, key, iv []byte) ([]byte, error) {
	if len(key) != 16 || len(iv) != 16 || len(ciphertext) == 0 || len(ciphertext)%aes.BlockSize != 0 {
		return nil, fmt.Errorf("geçersiz AES-128 veri/anahtar")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	plain := make([]byte, len(ciphertext))
	cipher.NewCBCDecrypter(block, iv).CryptBlocks(plain, ciphertext)
	pad := int(plain[len(plain)-1])
	if pad <= 0 || pad > aes.BlockSize || pad > len(plain) {
		return nil, fmt.Errorf("geçersiz PKCS7 padding")
	}
	for i := len(plain) - pad; i < len(plain); i++ {
		if int(plain[i]) != pad {
			return nil, fmt.Errorf("bozuk PKCS7 padding")
		}
	}
	return plain[:len(plain)-pad], nil
}

func downloadBytesRetry(ctx context.Context, client *http.Client, targetURL string, tpl *models.DownloadItem, s models.AppSettings) ([]byte, error) {
	maxRet := s.MaxRetries
	if maxRet < 1 {
		maxRet = 1
	} else if maxRet > 10 {
		maxRet = 10
	}
	var lastErr error
	for a := 1; a <= maxRet; a++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		resp, _, err := httpclient.DoWithRedirects(ctx, client, http.MethodGet, targetURL, tpl, s, nil)
		if err == nil {
			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				data, rErr := io.ReadAll(resp.Body)
				resp.Body.Close()
				if rErr == nil {
					return data, nil
				}
				lastErr = rErr
			} else {
				lastErr = fmt.Errorf("HTTP %d", resp.StatusCode)
				resp.Body.Close()
			}
		} else {
			lastErr = err
		}
		if a < maxRet {
			tm := time.NewTimer(time.Duration(a*500) * time.Millisecond)
			select {
			case <-ctx.Done():
				tm.Stop()
				return nil, ctx.Err()
			case <-tm.C:
			}
		}
	}
	return nil, lastErr
}

func DownloadHLS(
	ctx context.Context,
	item *models.DownloadItem,
	itemMu *sync.Mutex,
	s models.AppSettings,
	globalThr, itemThr *throttle.SpeedThrottler,
	ctrl *LiveControl,
	onProgress func(models.DownloadItem),
) {
	emit := func() {
		itemMu.Lock()
		snap := *item
		snap.Segments = append([]models.SegmentInfo(nil), item.Segments...)
		itemMu.Unlock()
		onProgress(snap)
	}

	itemMu.Lock()
	item.IsHlsStream = true
	item.IsResumable = true
	item.ErrorMessage = ""
	item.Status = models.StatusProbing
	itemThr.SetBytesPerSecond(item.SpeedLimitBytesPerSec)
	effURL := item.EffectiveURL()
	tplCopy := *item
	workDir := filepath.Join(s.TempDirectory, "hls_"+item.ID)
	saveDir := item.SaveDirectory
	itemMu.Unlock()
	emit()

	_ = os.MkdirAll(workDir, 0o755)
	_ = os.MkdirAll(saveDir, 0o755)

	client := httpclient.NewHTTPClient(s, false)
	mediaURL := effURL
	var playlistText string
	resolved := false

	for hop := 0; hop < 4; hop++ {
		raw, err := downloadBytesRetry(ctx, client, mediaURL, &tplCopy, s)
		if err != nil {
			itemMu.Lock()
			if ctx.Err() != nil {
				item.Status = models.StatusPaused
			} else {
				item.Status = models.StatusError
				item.ErrorMessage = err.Error()
			}
			itemMu.Unlock()
			emit()
			return
		}
		playlistText = string(raw)
		if !strings.Contains(strings.ToUpper(playlistText), "#EXT-X-STREAM-INF:") {
			resolved = true
			break
		}
		base, _ := url.Parse(mediaURL)
		lines := strings.Split(strings.ReplaceAll(playlistText, "\r\n", "\n"), "\n")
		var bestBw int64 = -1
		var bestURL string
		for i := 0; i+1 < len(lines); i++ {
			l := strings.TrimSpace(lines[i])
			nextL := strings.TrimSpace(lines[i+1])
			if !strings.HasPrefix(strings.ToUpper(l), "#EXT-X-STREAM-INF:") {
				continue
			}
			if nextL == "" || strings.HasPrefix(nextL, "#") {
				continue
			}
			bw, _ := strconv.ParseInt(extractTokenAttr(l, "BANDWIDTH"), 10, 64)
			if bw >= bestBw {
				bestBw = bw
				if ref, err := url.Parse(nextL); err == nil && base != nil {
					bestURL = base.ResolveReference(ref).String()
				} else {
					bestURL = nextL
				}
			}
		}
		if bestURL == "" {
			break
		}
		mediaURL = bestURL
	}

	if !resolved {
		itemMu.Lock()
		item.Status = models.StatusError
		item.ErrorMessage = "HLS oynatma listesi çözülemedi."
		itemMu.Unlock()
		emit()
		return
	}

	base, _ := url.Parse(mediaURL)
	resolveURL := func(rel string) string {
		if ref, err := url.Parse(strings.TrimSpace(rel)); err == nil && base != nil {
			return base.ResolveReference(ref).String()
		}
		return rel
	}

	var initURL string
	var entries []hlsEntry
	mediaSeq := 0
	var curKeyURL string
	hasExplicitIV := false
	var curIV []byte
	expectSeg := false

	sc := bufio.NewScanner(strings.NewReader(playlistText))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		upper := strings.ToUpper(line)
		switch {
		case strings.HasPrefix(upper, "#EXT-X-MEDIA-SEQUENCE:"):
			mediaSeq, _ = strconv.Atoi(strings.TrimSpace(line[22:]))
		case strings.HasPrefix(upper, "#EXT-X-MAP:"):
			if u := extractQuotedAttr(line, "URI"); u != "" {
				initURL = resolveURL(u)
			}
		case strings.HasPrefix(upper, "#EXT-X-KEY:"):
			method := extractTokenAttr(line, "METHOD")
			if strings.EqualFold(method, "NONE") {
				curKeyURL = ""
				hasExplicitIV = false
				curIV = nil
			} else if strings.EqualFold(method, "AES-128") {
				if u := extractQuotedAttr(line, "URI"); u != "" {
					curKeyURL = resolveURL(u)
				}
				if ivHex := extractTokenAttr(line, "IV"); ivHex != "" {
					hasExplicitIV = true
					curIV = parseHexIV(ivHex)
				} else {
					hasExplicitIV = false
					curIV = nil
				}
			}
		case strings.HasPrefix(upper, "#EXTINF:"):
			expectSeg = true
		case !strings.HasPrefix(line, "#") && expectSeg:
			entries = append(entries, hlsEntry{
				seq:           mediaSeq + len(entries),
				url:           resolveURL(line),
				keyURL:        curKeyURL,
				hasExplicitIV: hasExplicitIV,
				explicitIV:    curIV,
			})
			expectSeg = false
		}
	}

	if len(entries) == 0 {
		itemMu.Lock()
		item.Status = models.StatusError
		item.ErrorMessage = "HLS listesinde medya parçası bulunamadı."
		itemMu.Unlock()
		emit()
		return
	}

	var initialDownloaded int64
	itemMu.Lock()
	item.HlsTotalSegments = len(entries)
	item.Status = models.StatusDownloading
	item.Segments = make([]models.SegmentInfo, len(entries))
	compCnt := 0
	for i := range entries {
		st, err := os.Stat(hlsSegPath(workDir, i))
		seg := models.SegmentInfo{
			Index:     i,
			StartByte: int64(i),
			EndByte:   int64(i),
			Status:    models.SegPending,
		}
		if err == nil {
			seg.Status = models.SegCompleted
			seg.DownloadedBytes = 1
			compCnt++
			initialDownloaded += st.Size()
		}
		item.Segments[i] = seg
	}
	item.HlsCompletedSegments = compCnt
	item.DownloadedBytes = initialDownloaded
	itemMu.Unlock()
	emit()

	var initBytes []byte
	if initURL != "" {
		initPath := filepath.Join(workDir, "init.bin")
		if raw, err := os.ReadFile(initPath); err == nil {
			initBytes = raw
		} else {
			raw, err := downloadBytesRetry(ctx, client, initURL, &tplCopy, s)
			if err != nil {
				itemMu.Lock()
				if ctx.Err() != nil {
					item.Status = models.StatusPaused
				} else {
					item.Status = models.StatusError
					item.ErrorMessage = err.Error()
				}
				itemMu.Unlock()
				emit()
				return
			}
			initBytes = raw
			_ = util.WriteFileAtomic(initPath, initBytes)
		}
	}

	var keyMu sync.Mutex
	keyCache := make(map[string][]byte)
	var nextIdx atomic.Int32
	var totalBytesAtom atomic.Int64
	totalBytesAtom.Store(initialDownloaded)

	type hlsSlot struct {
		stopFlag atomic.Bool
		cancelFn context.CancelFunc
		finished bool
	}
	var poolMu sync.Mutex
	var pool []*hlsSlot
	var workerErr atomic.Bool
	var fatalErr string
	var wg sync.WaitGroup
	doneCh := make(chan struct{})
	var closeDone sync.Once
	signalDone := func() { closeDone.Do(func() { close(doneCh) }) }

	getDesired := func() int {
		itemMu.Lock()
		defer itemMu.Unlock()
		if item.MaxConnections < 1 {
			return 1
		}
		if item.MaxConnections > 32 {
			return 32
		}
		return item.MaxConnections
	}

	spawnSlot := func() {
		sCtx, sCancel := context.WithCancel(ctx)
		slot := &hlsSlot{cancelFn: sCancel}
		pool = append(pool, slot)
		wg.Add(1)
		go func(sl *hlsSlot, c context.Context) {
			defer wg.Done()
			for ctx.Err() == nil && !workerErr.Load() && !sl.stopFlag.Load() {
				idx := int(nextIdx.Add(1) - 1)
				if idx >= len(entries) {
					break
				}
				sp := hlsSegPath(workDir, idx)
				if _, err := os.Stat(sp); err == nil {
					itemMu.Lock()
					item.Segments[idx].Status = models.SegCompleted
					item.Segments[idx].DownloadedBytes = 1
					itemMu.Unlock()
					continue
				}

				itemMu.Lock()
				item.Segments[idx].Status = models.SegDownloading
				itemMu.Unlock()

				entry := entries[idx]
				data, err := downloadBytesRetry(c, client, entry.url, &tplCopy, s)
				if err != nil {
					if ctx.Err() == nil && !sl.stopFlag.Load() {
						poolMu.Lock()
						if fatalErr == "" {
							fatalErr = err.Error()
						}
						workerErr.Store(true)
						poolMu.Unlock()
					} else {
						itemMu.Lock()
						item.Segments[idx].Status = models.SegPaused
						itemMu.Unlock()
					}
					break
				}

				if itemThr.GetBytesPerSecond() > 0 {
					_ = itemThr.Throttle(c, len(data))
				}
				if globalThr.GetBytesPerSecond() > 0 {
					_ = globalThr.Throttle(c, len(data))
				}
				if ctx.Err() != nil {
					break
				}

				if entry.keyURL != "" {
					keyMu.Lock()
					aesKey, ok := keyCache[entry.keyURL]
					if !ok {
						kBytes, kErr := downloadBytesRetry(c, client, entry.keyURL, &tplCopy, s)
						if kErr != nil {
							keyMu.Unlock()
							if ctx.Err() == nil && !sl.stopFlag.Load() {
								poolMu.Lock()
								if fatalErr == "" {
									fatalErr = "AES-128 anahtarı indirilemedi"
								}
								workerErr.Store(true)
								poolMu.Unlock()
							}
							break
						}
						aesKey = kBytes
						keyCache[entry.keyURL] = aesKey
					}
					keyMu.Unlock()

					iv := entry.explicitIV
					if !entry.hasExplicitIV {
						iv = seqIV(entry.seq)
					}
					plain, decErr := decryptAES128CBC(data, aesKey, iv)
					if decErr != nil {
						poolMu.Lock()
						if fatalErr == "" {
							fatalErr = "AES-128 HLS şifre çözme hatası: " + decErr.Error()
						}
						workerErr.Store(true)
						poolMu.Unlock()
						break
					}
					data = plain
				}

				_ = util.WriteFileAtomic(sp, data)
				totalBytesAtom.Add(int64(len(data)))
				itemMu.Lock()
				item.Segments[idx].Status = models.SegCompleted
				item.Segments[idx].DownloadedBytes = 1
				itemMu.Unlock()
			}

			poolMu.Lock()
			sl.finished = true
			anyRunning := false
			for _, w := range pool {
				if !w.finished {
					anyRunning = true
					break
				}
			}
			poolMu.Unlock()
			if !anyRunning {
				signalDone()
			}
		}(slot, sCtx)
	}

	reconcile := func() {
		poolMu.Lock()
		if ctx.Err() != nil || workerErr.Load() || int(nextIdx.Load()) >= len(entries) {
			poolMu.Unlock()
			return
		}
		desired := getDesired()
		active := 0
		for _, w := range pool {
			if !w.finished && !w.stopFlag.Load() {
				active++
			}
		}
		var toCancel []context.CancelFunc
		if active < desired {
			for i := 0; i < desired-active; i++ {
				spawnSlot()
			}
		} else if active > desired {
			excess := active - desired
			for i := len(pool) - 1; i >= 0 && excess > 0; i-- {
				w := pool[i]
				if !w.finished && !w.stopFlag.Load() {
					w.stopFlag.Store(true)
					toCancel = append(toCancel, w.cancelFn)
					excess--
				}
			}
		}
		poolMu.Unlock()
		for _, fn := range toCancel {
			fn()
		}
	}

	ctrl.SetOnConnectionsChanged(reconcile)
	reconcile()

	monStop := make(chan struct{})
	var monWg sync.WaitGroup
	monWg.Add(1)
	go func() {
		defer monWg.Done()
		lastBytes := totalBytesAtom.Load()
		lastTick := time.Now()
		ticker := time.NewTicker(300 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-monStop:
				return
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				reconcile()
				dt := now.Sub(lastTick).Seconds()
				if dt < 0.05 {
					dt = 0.05
				}
				lastTick = now
				cur := totalBytesAtom.Load()
				inst := float64(cur-lastBytes) / dt
				if inst < 0 {
					inst = 0
				}
				lastBytes = cur

				itemMu.Lock()
				item.DownloadedBytes = cur
				item.SpeedBps = item.SpeedBps*0.55 + inst*0.45
				doneSegs := 0
				for _, sg := range item.Segments {
					if sg.Status == models.SegCompleted {
						doneSegs++
					}
				}
				item.HlsCompletedSegments = doneSegs
				if doneSegs > 0 {
					item.TotalBytes = int64(float64(cur) / float64(doneSegs) * float64(len(entries)))
				}
				itemMu.Unlock()
				emit()
			}
		}
	}()

	select {
	case <-doneCh:
	case <-ctx.Done():
		poolMu.Lock()
		for _, w := range pool {
			w.cancelFn()
		}
		poolMu.Unlock()
	}

	ctrl.ClearOnConnectionsChanged()
	wg.Wait()
	close(monStop)
	monWg.Wait()

	if ctx.Err() != nil {
		itemMu.Lock()
		item.Status = models.StatusPaused
		item.SpeedBps = 0
		itemMu.Unlock()
		emit()
		return
	}
	if workerErr.Load() || fatalErr != "" {
		itemMu.Lock()
		item.Status = models.StatusError
		if fatalErr != "" {
			item.ErrorMessage = fatalErr
		} else {
			item.ErrorMessage = "HLS akışı indirilemedi."
		}
		item.SpeedBps = 0
		itemMu.Unlock()
		emit()
		return
	}

	itemMu.Lock()
	item.Status = models.StatusMerging
	item.SpeedBps = 0
	finalDest := item.DestinationPath()
	fileName := item.FileName
	itemMu.Unlock()
	emit()

	if _, err := os.Stat(finalDest); err == nil && s.DuplicateRule != "overwrite" {
		finalDest = util.MakeUniqueFilePath(saveDir, fileName)
		itemMu.Lock()
		item.FileName = filepath.Base(finalDest)
		itemMu.Unlock()
	}

	out, err := os.OpenFile(finalDest, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		itemMu.Lock()
		item.Status = models.StatusError
		item.ErrorMessage = err.Error()
		itemMu.Unlock()
		emit()
		return
	}

	var finalSize int64
	if len(initBytes) > 0 {
		n, wErr := out.Write(initBytes)
		finalSize += int64(n)
		if wErr != nil {
			out.Close()
			_ = os.Remove(finalDest)
			itemMu.Lock()
			item.Status = models.StatusError
			item.ErrorMessage = wErr.Error()
			itemMu.Unlock()
			emit()
			return
		}
	}
	for i := range entries {
		sp := hlsSegPath(workDir, i)
		segBytes, rErr := os.ReadFile(sp)
		if rErr == nil {
			n, wErr := out.Write(segBytes)
			finalSize += int64(n)
			if wErr != nil {
				out.Close()
				_ = os.Remove(finalDest)
				itemMu.Lock()
				item.Status = models.StatusError
				item.ErrorMessage = wErr.Error()
				itemMu.Unlock()
				emit()
				return
			}
		}
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(finalDest)
		itemMu.Lock()
		item.Status = models.StatusError
		item.ErrorMessage = err.Error()
		itemMu.Unlock()
		emit()
		return
	}
	_ = os.RemoveAll(workDir)

	md5Hex, shaHex, _ := util.ComputeFileChecksums(finalDest)
	itemMu.Lock()
	item.DownloadedBytes = finalSize
	item.TotalBytes = finalSize
	item.HlsCompletedSegments = item.HlsTotalSegments
	item.MD5 = md5Hex
	item.SHA256 = shaHex
	item.CompletedAt = time.Now().Format("2006-01-02 15:04:05")
	item.Status = models.StatusCompleted
	itemMu.Unlock()
	emit()
}
