package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"
	"turbodm/internal/httpclient"
	"turbodm/internal/models"
	"turbodm/internal/throttle"
	"turbodm/internal/util"
)

const (
	minInitialSegmentSize = 64 * 1024
	minDynamicSplitSize   = 128 * 1024
)

type LiveControl struct {
	mu       sync.Mutex
	onChange func()
}

func (lc *LiveControl) SetOnConnectionsChanged(fn func()) {
	lc.mu.Lock()
	defer lc.mu.Unlock()
	lc.onChange = fn
}

func (lc *LiveControl) ClearOnConnectionsChanged() {
	lc.mu.Lock()
	defer lc.mu.Unlock()
	lc.onChange = nil
}

func (lc *LiveControl) NotifyConnectionsChanged() {
	lc.mu.Lock()
	fn := lc.onChange
	lc.mu.Unlock()
	if fn != nil {
		fn()
	}
}

type segMetaFile struct {
	URL        string               `json:"url"`
	TotalBytes int64                `json:"totalBytes"`
	ETag       string               `json:"etag"`
	Segments   []models.SegmentInfo `json:"segments"`
}

func saveSegMeta(item *models.DownloadItem, metaPath string, itemMu *sync.Mutex) {
	itemMu.Lock()
	m := segMetaFile{
		URL:        item.EffectiveURL(),
		TotalBytes: item.TotalBytes,
		ETag:       item.ETag,
		Segments:   make([]models.SegmentInfo, len(item.Segments)),
	}
	copy(m.Segments, item.Segments)
	itemMu.Unlock()

	if data, err := json.Marshal(m); err == nil {
		_ = util.WriteFileAtomic(metaPath, data)
	}
}

func tryLoadSegMeta(item *models.DownloadItem, metaPath string) bool {
	if _, err := os.Stat(item.TempPartPath); err != nil {
		return false
	}
	raw, err := os.ReadFile(metaPath)
	if err != nil {
		return false
	}
	var m segMetaFile
	if err := json.Unmarshal(raw, &m); err != nil || m.TotalBytes <= 0 || len(m.Segments) == 0 {
		return false
	}
	var sum int64
	for i := range m.Segments {
		s := &m.Segments[i]
		if s.Status == models.SegDownloading || s.Status == models.SegConnecting || s.Status == models.SegPaused {
			s.Status = models.SegPending
		}
		if s.EndByte >= s.StartByte && s.StartByte+s.DownloadedBytes > s.EndByte {
			s.Status = models.SegCompleted
		}
		sum += s.DownloadedBytes
	}
	item.TotalBytes = m.TotalBytes
	if item.ETag == "" {
		item.ETag = m.ETag
	}
	item.Segments = m.Segments
	item.DownloadedBytes = sum
	return true
}

func initSegments(item *models.DownloadItem) {
	item.Segments = nil
	item.DownloadedBytes = 0
	if !item.IsResumable || item.TotalBytes <= 0 {
		end := int64(-1)
		if item.TotalBytes > 0 {
			end = item.TotalBytes - 1
		}
		item.Segments = []models.SegmentInfo{{
			Index:     0,
			StartByte: 0,
			EndByte:   end,
			Status:    models.SegPending,
		}}
		return
	}
	cnt := item.MaxConnections
	if cnt < 1 {
		cnt = 1
	} else if cnt > 32 {
		cnt = 32
	}
	for cnt > 1 && (item.TotalBytes/int64(cnt)) < minInitialSegmentSize {
		cnt--
	}
	chunk := item.TotalBytes / int64(cnt)
	var cursor int64
	for i := 0; i < cnt; i++ {
		end := cursor + chunk - 1
		if i == cnt-1 {
			end = item.TotalBytes - 1
		}
		item.Segments = append(item.Segments, models.SegmentInfo{
			Index:     i,
			StartByte: cursor,
			EndByte:   end,
			Status:    models.SegPending,
		})
		cursor = end + 1
	}
}

func DownloadSegmented(
	ctx context.Context,
	item *models.DownloadItem,
	itemMu *sync.Mutex,
	s models.AppSettings,
	globalThr, itemThr *throttle.SpeedThrottler,
	ctrl *LiveControl,
	probeFn func(context.Context, string, models.AppSettings, *models.DownloadItem) models.UrlProbeResult,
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
	item.ErrorMessage = ""
	item.TransientStatusDetail = ""
	tempPartPath := item.TempPartPath
	metaPath := tempPartPath + ".meta"
	saveDir := item.SaveDirectory
	effURL := item.EffectiveURL()
	itemThr.SetBytesPerSecond(item.SpeedLimitBytesPerSec)
	isResuming := tryLoadSegMeta(item, metaPath)
	needProbe := !isResuming || item.TotalBytes < 0
	itemMu.Unlock()

	_ = os.MkdirAll(filepath.Dir(tempPartPath), 0o755)
	_ = os.MkdirAll(saveDir, 0o755)

	serverChanged := false
	if needProbe {
		itemMu.Lock()
		item.Status = models.StatusProbing
		hdrCopy := *item
		itemMu.Unlock()
		emit()

		pr := probeFn(ctx, effURL, s, &hdrCopy)
		if ctx.Err() != nil {
			itemMu.Lock()
			item.Status = models.StatusPaused
			item.SpeedBps = 0
			itemMu.Unlock()
			emit()
			return
		}
		if !pr.Success {
			itemMu.Lock()
			item.Status = models.StatusError
			if pr.ErrorMessage != "" {
				item.ErrorMessage = pr.ErrorMessage
			} else {
				item.ErrorMessage = "Sunucuya bağlanılamadı."
			}
			itemMu.Unlock()
			emit()
			return
		}

		itemMu.Lock()
		serverChanged = isResuming &&
			((item.TotalBytes > 0 && pr.TotalBytes > 0 && item.TotalBytes != pr.TotalBytes) ||
				(item.ETag != "" && pr.ETag != "" && item.ETag != pr.ETag))
		item.FinalURL = pr.FinalURL
		item.TotalBytes = pr.TotalBytes
		item.IsResumable = pr.IsResumable
		item.ContentType = pr.ContentType
		item.ETag = pr.ETag
		item.LastModified = pr.LastModified
		if (item.FileName == "" || item.FileName == "download.bin") && pr.FileName != "" {
			item.FileName = pr.FileName
			item.Category = util.ClassifyCategory(item.FileName, item.ContentType)
		}
		if !isResuming || serverChanged || len(item.Segments) == 0 {
			initSegments(item)
		}
		itemMu.Unlock()
	}

	itemMu.Lock()
	item.Status = models.StatusDownloading
	if len(item.Segments) == 0 {
		initSegments(item)
	}
	if item.IsResumable && item.TotalBytes > 0 {
		desired := item.MaxConnections
		if desired < 1 {
			desired = 1
		} else if desired > 32 {
			desired = 32
		}
		incomplete := 0
		for _, seg := range item.Segments {
			if seg.Status == models.SegPending && seg.RemainingBytes() > 0 {
				incomplete++
			}
		}
		for incomplete < desired {
			bestIdx := -1
			var bestRem int64
			for i, seg := range item.Segments {
				if seg.Status != models.SegPending || seg.EndByte < seg.StartByte {
					continue
				}
				rem := seg.RemainingBytes()
				if rem >= minDynamicSplitSize && rem > bestRem {
					bestRem = rem
					bestIdx = i
				}
			}
			if bestIdx < 0 {
				break
			}
			safeStart := item.Segments[bestIdx].StartByte + item.Segments[bestIdx].DownloadedBytes
			splitPt := safeStart + bestRem/2
			origEnd := item.Segments[bestIdx].EndByte
			item.Segments[bestIdx].EndByte = splitPt - 1
			item.Segments = append(item.Segments, models.SegmentInfo{
				Index:     len(item.Segments),
				StartByte: splitPt,
				EndByte:   origEnd,
				Status:    models.SegPending,
			})
			incomplete++
		}
	}
	itemMu.Unlock()
	emit()

	f, err := os.OpenFile(tempPartPath, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		itemMu.Lock()
		item.Status = models.StatusError
		item.ErrorMessage = "Geçici dosya açılamadı: " + err.Error()
		itemMu.Unlock()
		emit()
		return
	}

	freshStart := !isResuming || serverChanged
	itemMu.Lock()
	totBytes := item.TotalBytes
	itemMu.Unlock()
	if totBytes > 0 && freshStart {
		_ = f.Truncate(totBytes)
	}

	var fileMu sync.Mutex
	inFlightEnd := make(map[int]int64)
	client := httpclient.NewHTTPClient(s, true)

	type workerSlot struct {
		cancelReq atomic.Bool
		cancelFn  context.CancelFunc
		finished  bool
	}

	var poolMu sync.Mutex
	var pool []*workerSlot
	var shuttingDown atomic.Bool
	var fatalErr string
	var wg sync.WaitGroup
	doneCh := make(chan struct{})
	var closeDone sync.Once
	signalDone := func() {
		closeDone.Do(func() { close(doneCh) })
	}

	getDesiredWorkers := func() int {
		itemMu.Lock()
		defer itemMu.Unlock()
		if !item.IsResumable || item.TotalBytes <= 0 {
			return 1
		}
		if item.MaxConnections < 1 {
			return 1
		}
		if item.MaxConnections > 32 {
			return 32
		}
		return item.MaxConnections
	}

	hasPendingWork := func() bool {
		itemMu.Lock()
		defer itemMu.Unlock()
		for _, seg := range item.Segments {
			if seg.Status == models.SegPending && (seg.EndByte < 0 || seg.RemainingBytes() > 0) {
				return true
			}
		}
		return false
	}

	hasSplittableWork := func() bool {
		itemMu.Lock()
		defer itemMu.Unlock()
		for _, seg := range item.Segments {
			if seg.Status == models.SegPending && (seg.EndByte < 0 || seg.RemainingBytes() > 0) {
				return true
			}
			if seg.Status == models.SegDownloading && seg.EndByte >= seg.StartByte {
				committed := seg.StartByte + seg.DownloadedBytes
				safeStart := committed
				if res, ok := inFlightEnd[seg.Index]; ok && res+1 > safeStart {
					safeStart = res + 1
				}
				if seg.EndByte-safeStart+1 >= minDynamicSplitSize {
					return true
				}
			}
		}
		return false
	}

	acquireNextOrSplit := func() int {
		itemMu.Lock()
		defer itemMu.Unlock()
		for i := range item.Segments {
			seg := &item.Segments[i]
			if seg.Status == models.SegPending && (seg.EndByte < 0 || seg.RemainingBytes() > 0) {
				seg.Status = models.SegConnecting
				return i
			}
		}
		if !item.IsResumable || item.TotalBytes <= 0 {
			return -1
		}
		bestIdx := -1
		var maxRem int64
		var bestSafeStart int64
		for i := range item.Segments {
			act := item.Segments[i]
			if act.Status != models.SegDownloading || act.EndByte < act.StartByte {
				continue
			}
			committed := act.StartByte + act.DownloadedBytes
			safeStart := committed
			if res, ok := inFlightEnd[act.Index]; ok && res+1 > safeStart {
				safeStart = res + 1
			}
			rem := act.EndByte - safeStart + 1
			if rem >= minDynamicSplitSize && rem > maxRem {
				maxRem = rem
				bestIdx = i
				bestSafeStart = safeStart
			}
		}
		if bestIdx < 0 {
			return -1
		}
		splitPt := bestSafeStart + maxRem/2
		origEnd := item.Segments[bestIdx].EndByte
		item.Segments[bestIdx].EndByte = splitPt - 1
		item.Segments = append(item.Segments, models.SegmentInfo{
			Index:     len(item.Segments),
			StartByte: splitPt,
			EndByte:   origEnd,
			Status:    models.SegConnecting,
		})
		return len(item.Segments) - 1
	}

	downloadSeg := func(segIdx int, wCtx context.Context, wSlot *workerSlot) (bool, string) {
		maxRet := s.MaxRetries
		if maxRet < 0 {
			maxRet = 0
		} else if maxRet > 20 {
			maxRet = 20
		}
		attempt := 0
		returnPending := func() {
			itemMu.Lock()
			seg := &item.Segments[segIdx]
			delete(inFlightEnd, seg.Index)
			if seg.Status != models.SegCompleted && seg.Status != models.SegError {
				seg.Status = models.SegPending
				seg.SpeedBps = 0
			}
			itemMu.Unlock()
		}

		for ctx.Err() == nil && wCtx.Err() == nil {
			itemMu.Lock()
			seg := &item.Segments[segIdx]
			startOff := seg.StartByte + seg.DownloadedBytes
			endOff := seg.EndByte
			logicalID := seg.Index
			if endOff >= seg.StartByte && startOff > endOff {
				seg.Status = models.SegCompleted
				seg.SpeedBps = 0
				delete(inFlightEnd, logicalID)
				itemMu.Unlock()
				return true, ""
			}
			seg.Status = models.SegConnecting
			seg.LastError = ""
			uSnap := item.EffectiveURL()
			resumableSnap := item.IsResumable
			hdrSnap := *item
			itemMu.Unlock()

			req, err := http.NewRequestWithContext(wCtx, http.MethodGet, uSnap, nil)
			if err != nil {
				return false, err.Error()
			}
			httpclient.ApplyItemHeaders(req, &hdrSnap, s)
			if resumableSnap && endOff >= startOff {
				req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", startOff, endOff))
			} else if resumableSnap && startOff > 0 {
				req.Header.Set("Range", fmt.Sprintf("bytes=%d-", startOff))
			}

			resp, err := client.Do(req)
			var errMsg string
			segDone := false
			fallbackReset := false

			if err == nil {
				if resumableSnap && startOff > 0 && resp.StatusCode == http.StatusOK {
					resp.Body.Close()
					itemMu.Lock()
					if logicalID == 0 && len(item.Segments) == 1 {
						item.Segments[segIdx].DownloadedBytes = 0
						item.IsResumable = false
						fallbackReset = true
					} else {
						errMsg = "Sunucu aralık (Range) isteğini reddetti."
					}
					itemMu.Unlock()
				} else if resp.StatusCode >= 200 && resp.StatusCode < 300 {
					buf := make([]byte, 32*1024)
					for {
						if ctx.Err() != nil || wCtx.Err() != nil {
							break
						}
						n, rErr := resp.Body.Read(buf)
						if n > 0 {
							itemMu.Lock()
							seg := &item.Segments[segIdx]
							if seg.Status != models.SegDownloading {
								seg.Status = models.SegDownloading
							}
							writeOff := seg.StartByte + seg.DownloadedBytes
							writeLen := n
							if seg.EndByte >= seg.StartByte {
								allowed := seg.EndByte - writeOff + 1
								if allowed <= 0 {
									seg.Status = models.SegCompleted
									seg.SpeedBps = 0
									segDone = true
									itemMu.Unlock()
									break
								}
								if int64(writeLen) > allowed {
									writeLen = int(allowed)
								}
							}
							inFlightEnd[logicalID] = writeOff + int64(writeLen) - 1
							itemMu.Unlock()

							if itemThr.GetBytesPerSecond() > 0 {
								if tErr := itemThr.Throttle(wCtx, writeLen); tErr != nil {
									break
								}
							}
							if globalThr.GetBytesPerSecond() > 0 {
								if tErr := globalThr.Throttle(wCtx, writeLen); tErr != nil {
									break
								}
							}
							if ctx.Err() != nil || wCtx.Err() != nil {
								break
							}

							fileMu.Lock()
							_, wErr := f.WriteAt(buf[:writeLen], writeOff)
							fileMu.Unlock()
							if wErr != nil {
								errMsg = wErr.Error()
								break
							}

							itemMu.Lock()
							seg = &item.Segments[segIdx]
							seg.DownloadedBytes += int64(writeLen)
							if seg.EndByte >= seg.StartByte && seg.StartByte+seg.DownloadedBytes > seg.EndByte {
								seg.Status = models.SegCompleted
								seg.SpeedBps = 0
								segDone = true
								itemMu.Unlock()
								break
							}
							itemMu.Unlock()
						}
						if rErr == io.EOF {
							break
						}
						if rErr != nil {
							errMsg = rErr.Error()
							break
						}
					}
					resp.Body.Close()
				} else {
					errMsg = fmt.Sprintf("HTTP %d %s", resp.StatusCode, resp.Status)
					resp.Body.Close()
				}
			} else {
				errMsg = err.Error()
			}

			if ctx.Err() == nil && wSlot.cancelReq.Load() && !segDone {
				returnPending()
				return true, ""
			}
			if ctx.Err() != nil {
				itemMu.Lock()
				delete(inFlightEnd, logicalID)
				itemMu.Unlock()
				return true, ""
			}
			if segDone {
				itemMu.Lock()
				delete(inFlightEnd, logicalID)
				itemMu.Unlock()
				return true, ""
			}
			if errMsg == "" && !fallbackReset {
				itemMu.Lock()
				seg := &item.Segments[segIdx]
				if seg.EndByte < 0 || seg.RemainingBytes() == 0 {
					seg.Status = models.SegCompleted
					seg.SpeedBps = 0
					delete(inFlightEnd, logicalID)
					itemMu.Unlock()
					return true, ""
				}
				itemMu.Unlock()
				errMsg = "Bağlantı veri tamamlanmadan kapandı."
			}
			if fallbackReset {
				continue
			}

			attempt++
			itemMu.Lock()
			seg := &item.Segments[segIdx]
			seg.LastError = errMsg
			seg.SpeedBps = 0
			if !item.IsResumable && seg.DownloadedBytes > 0 {
				seg.DownloadedBytes = 0
			}
			delete(inFlightEnd, logicalID)
			item.AppendDiagnostic(fmt.Sprintf("Segment #%d deneme %d/%d: %s", logicalID, attempt, maxRet, errMsg))
			itemMu.Unlock()

			if attempt > maxRet {
				itemMu.Lock()
				item.Segments[segIdx].Status = models.SegError
				itemMu.Unlock()
				return false, errMsg
			}

			delay := time.Duration(min(8000, 500*(1<<min(attempt-1, 4)))) * time.Millisecond
			tm := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				tm.Stop()
				return true, ""
			case <-wCtx.Done():
				tm.Stop()
				returnPending()
				return true, ""
			case <-tm.C:
			}
		}

		if ctx.Err() == nil && wSlot.cancelReq.Load() {
			returnPending()
		}
		return true, ""
	}

	var reconcileWorkers func(bool)
	spawnWorkerLocked := func() {
		wCtx, wCancel := context.WithCancel(ctx)
		ws := &workerSlot{cancelFn: wCancel}
		pool = append(pool, ws)
		wg.Add(1)
		go func(slot *workerSlot, c context.Context) {
			defer wg.Done()
			for ctx.Err() == nil && !slot.cancelReq.Load() {
				segIdx := acquireNextOrSplit()
				if segIdx < 0 {
					break
				}
				ok, errOut := downloadSeg(segIdx, c, slot)
				if !ok {
					poolMu.Lock()
					if fatalErr == "" {
						fatalErr = errOut
					}
					shuttingDown.Store(true)
					for _, w := range pool {
						w.cancelReq.Store(true)
						w.cancelFn()
					}
					poolMu.Unlock()
					break
				}
			}

			respawn := false
			allDone := false
			wasScaleDown := ctx.Err() == nil && slot.cancelReq.Load()

			poolMu.Lock()
			slot.finished = true
			unfinishedAll := 0
			unfinishedActive := 0
			for _, w := range pool {
				if !w.finished {
					unfinishedAll++
					if !w.cancelReq.Load() {
						unfinishedActive++
					}
				}
			}
			if shuttingDown.Load() || ctx.Err() != nil || fatalErr != "" {
				allDone = unfinishedAll == 0
			} else if unfinishedAll == 0 || (wasScaleDown && unfinishedActive < getDesiredWorkers()) {
				respawn = hasPendingWork()
				allDone = unfinishedAll == 0 && !respawn
			}
			poolMu.Unlock()

			if respawn {
				reconcileWorkers(false)
			} else if allDone {
				signalDone()
			}
		}(ws, wCtx)
	}

	reconcileWorkers = func(allowSplit bool) {
		poolMu.Lock()
		if shuttingDown.Load() || ctx.Err() != nil {
			poolMu.Unlock()
			return
		}
		desired := getDesiredWorkers()
		activeCount := 0
		for _, w := range pool {
			if !w.finished && !w.cancelReq.Load() {
				activeCount++
			}
		}
		var toCancel []context.CancelFunc
		if activeCount < desired {
			if allowSplit || hasPendingWork() {
				addN := desired - activeCount
				for i := 0; i < addN; i++ {
					spawnWorkerLocked()
				}
			}
		} else if activeCount > desired {
			excess := activeCount - desired
			for i := len(pool) - 1; i >= 0 && excess > 0; i-- {
				w := pool[i]
				if !w.finished && !w.cancelReq.Load() {
					w.cancelReq.Store(true)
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

	ctrl.SetOnConnectionsChanged(func() {
		itemMu.Lock()
		item.AppendDiagnostic(fmt.Sprintf("Bağlantı sayısı canlı güncellendi: %d", item.MaxConnections))
		itemMu.Unlock()
		reconcileWorkers(true)
	})

	monStop := make(chan struct{})
	var monWg sync.WaitGroup
	monWg.Add(1)
	go func() {
		defer monWg.Done()
		lastSegBytes := make(map[int]int64)
		itemMu.Lock()
		lastTotal := item.DownloadedBytes
		itemMu.Unlock()
		lastTick := time.Now()
		lastSave := lastTick

		ticker := time.NewTicker(250 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-monStop:
				return
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				dt := now.Sub(lastTick).Seconds()
				if dt < 0.05 {
					dt = 0.05
				}
				lastTick = now

				var total int64
				itemMu.Lock()
				for i := range item.Segments {
					seg := &item.Segments[i]
					cur := seg.DownloadedBytes
					total += cur
					prev, ok := lastSegBytes[seg.Index]
					if !ok {
						prev = cur
					}
					inst := float64(cur-prev) / dt
					if inst < 0 {
						inst = 0
					}
					if seg.Status == models.SegDownloading {
						seg.SpeedBps = seg.SpeedBps*0.6 + inst*0.4
					} else {
						seg.SpeedBps = 0
					}
					lastSegBytes[seg.Index] = cur
				}
				totInst := float64(total-lastTotal) / dt
				if totInst < 0 {
					totInst = 0
				}
				item.DownloadedBytes = total
				item.SpeedBps = item.SpeedBps*0.55 + totInst*0.45
				lastTotal = total
				itemMu.Unlock()

				if now.Sub(lastSave) >= 2*time.Second {
					saveSegMeta(item, metaPath, itemMu)
					lastSave = now
				}
				reconcileWorkers(hasSplittableWork())
				emit()
			}
		}
	}()

	reconcileWorkers(true)

	select {
	case <-doneCh:
	case <-ctx.Done():
		poolMu.Lock()
		for _, w := range pool {
			w.cancelFn()
		}
		poolMu.Unlock()
	}

	shuttingDown.Store(true)
	ctrl.ClearOnConnectionsChanged()
	wg.Wait()
	close(monStop)
	monWg.Wait()
	_ = f.Sync()
	_ = f.Close()

	itemMu.Lock()
	var sum int64
	for i := range item.Segments {
		sum += item.Segments[i].DownloadedBytes
		item.Segments[i].SpeedBps = 0
	}
	item.DownloadedBytes = sum
	item.SpeedBps = 0
	itemMu.Unlock()

	if ctx.Err() != nil && fatalErr == "" {
		itemMu.Lock()
		for i := range item.Segments {
			if item.Segments[i].Status == models.SegDownloading || item.Segments[i].Status == models.SegConnecting {
				item.Segments[i].Status = models.SegPaused
			}
		}
		item.Status = models.StatusPaused
		itemMu.Unlock()
		saveSegMeta(item, metaPath, itemMu)
		emit()
		return
	}

	itemMu.Lock()
	anyErr := false
	var firstErr string
	for _, seg := range item.Segments {
		if seg.Status == models.SegError {
			anyErr = true
		}
		if firstErr == "" && seg.LastError != "" {
			firstErr = seg.LastError
		}
	}
	missing := item.TotalBytes > 0 && item.DownloadedBytes < item.TotalBytes
	if fatalErr != "" || anyErr || missing {
		item.Status = models.StatusError
		if fatalErr != "" {
			item.ErrorMessage = fatalErr
		} else if firstErr != "" {
			item.ErrorMessage = firstErr
		} else {
			item.ErrorMessage = "İndirme tamamlanamadı."
		}
		itemMu.Unlock()
		saveSegMeta(item, metaPath, itemMu)
		emit()
		return
	}
	finalDest := item.DestinationPath()
	fileName := item.FileName
	itemMu.Unlock()

	if _, err := os.Stat(finalDest); err == nil && s.DuplicateRule != "overwrite" {
		finalDest = util.MakeUniqueFilePath(saveDir, fileName)
		itemMu.Lock()
		item.FileName = filepath.Base(finalDest)
		itemMu.Unlock()
	}
	if err := util.MoveFileRobust(tempPartPath, finalDest); err != nil {
		itemMu.Lock()
		item.Status = models.StatusError
		item.ErrorMessage = "Dosya hedef klasöre taşınamadı: " + err.Error()
		itemMu.Unlock()
		emit()
		return
	}
	_ = os.Remove(metaPath)

	md5Hex, shaHex, _ := util.ComputeFileChecksums(finalDest)
	itemMu.Lock()
	if item.TotalBytes < 0 {
		item.TotalBytes = item.DownloadedBytes
	}
	item.MD5 = md5Hex
	item.SHA256 = shaHex
	item.CompletedAt = time.Now().Format("2006-01-02 15:04:05")
	item.Status = models.StatusCompleted
	item.AppendDiagnostic("Tamamlandı | SHA256=" + shaHex)
	itemMu.Unlock()
	emit()
}
