package manager

import (
	"context"
	"encoding/json"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"turbodm/internal/engine"
	"turbodm/internal/models"
	"turbodm/internal/probe"
	"turbodm/internal/throttle"
	"turbodm/internal/util"
)

type activeRun struct {
	cancel     context.CancelFunc
	ctrl       *engine.LiveControl
	throttler  *throttle.SpeedThrottler
	itemMu     *sync.Mutex
	activeWork *models.DownloadItem
}

type UIEvent struct {
	Type string `json:"type"`
	Data any    `json:"data,omitempty"`
}

type DownloadManager struct {
	dataDir       string
	defaultDlDir  string
	downloadsPath string
	queuesPath    string
	settingsPath  string

	mu            sync.Mutex
	settings      models.AppSettings
	items         []models.DownloadItem
	queues        []models.DownloadQueue
	activeRuns    map[string]*activeRun
	lastSchedMin  map[string]int
	globalThr     *throttle.SpeedThrottler
	shuttingDown  atomic.Bool
	workerWg      sync.WaitGroup
	schedStop     chan struct{}
	schedWg       sync.WaitGroup

	subMu sync.Mutex
	subs  map[chan UIEvent]struct{}

	OnExternalDownload func(models.ExternalDownloadRequest)
	OnExternalGrab     func(models.ExternalGrabRequest)
}

func New(dataDir, defaultDownloadDir string) *DownloadManager {
	if strings.TrimSpace(dataDir) == "" {
		dataDir = util.DefaultDataDir()
	}
	if strings.TrimSpace(defaultDownloadDir) == "" {
		defaultDownloadDir = util.DefaultDownloadDir()
	}
	_ = os.MkdirAll(dataDir, 0o755)
	_ = os.MkdirAll(defaultDownloadDir, 0o755)

	m := &DownloadManager{
		dataDir:       dataDir,
		defaultDlDir:  defaultDownloadDir,
		downloadsPath: filepath.Join(dataDir, "downloads.json"),
		queuesPath:    filepath.Join(dataDir, "queues.json"),
		settingsPath:  filepath.Join(dataDir, "settings.json"),
		activeRuns:    make(map[string]*activeRun),
		lastSchedMin:  make(map[string]int),
		globalThr:     throttle.New(0),
		schedStop:     make(chan struct{}),
		subs:          make(map[chan UIEvent]struct{}),
	}
	m.loadState()
	m.schedWg.Add(1)
	go m.schedulerLoop()
	return m
}

func (m *DownloadManager) Shutdown() {
	if m.shuttingDown.Swap(true) {
		return
	}
	close(m.schedStop)
	m.schedWg.Wait()
	m.PauseAll()
	m.workerWg.Wait()
}

func (m *DownloadManager) Subscribe() (<-chan UIEvent, func()) {
	ch := make(chan UIEvent, 16)
	m.subMu.Lock()
	m.subs[ch] = struct{}{}
	m.subMu.Unlock()
	return ch, func() {
		m.subMu.Lock()
		delete(m.subs, ch)
		m.subMu.Unlock()
	}
}

func (m *DownloadManager) broadcast(ev UIEvent) {
	m.subMu.Lock()
	for ch := range m.subs {
		select {
		case ch <- ev:
		default:
		}
	}
	m.subMu.Unlock()
}

func (m *DownloadManager) GetSettingsSnapshot() models.AppSettings {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.settings
}

func (m *DownloadManager) UpdateSettings(updated models.AppSettings) {
	m.mu.Lock()
	if updated.MaxConnectionsPerDownload < 1 {
		updated.MaxConnectionsPerDownload = 1
	} else if updated.MaxConnectionsPerDownload > 32 {
		updated.MaxConnectionsPerDownload = 32
	}
	if updated.ConnectTimeoutSeconds < 5 {
		updated.ConnectTimeoutSeconds = 5
	}
	if updated.MaxRetries < 0 {
		updated.MaxRetries = 0
	}
	if updated.DefaultSaveDirectory == "" {
		updated.DefaultSaveDirectory = m.defaultDlDir
	}
	if updated.TempDirectory == "" {
		updated.TempDirectory = filepath.Join(m.dataDir, "temp")
	}
	if updated.CustomUserAgent == "" {
		updated.CustomUserAgent = util.DefaultUserAgent
	}
	m.settings = updated
	var bps int64
	if updated.GlobalSpeedLimitKBps > 0 {
		bps = updated.GlobalSpeedLimitKBps * 1024
	}
	m.globalThr.SetBytesPerSecond(bps)
	m.saveSettingsLocked()
	m.mu.Unlock()
	m.broadcast(UIEvent{Type: "state"})
}

func (m *DownloadManager) GetItemsSnapshot() []models.DownloadItem {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]models.DownloadItem, len(m.items))
	for i := range m.items {
		out[i] = m.items[i]
		out[i].Segments = append([]models.SegmentInfo(nil), m.items[i].Segments...)
	}
	return out
}

func (m *DownloadManager) TryGetItemSnapshot(id string) (models.DownloadItem, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.items {
		if m.items[i].ID == id {
			cp := m.items[i]
			cp.Segments = append([]models.SegmentInfo(nil), m.items[i].Segments...)
			return cp, true
		}
	}
	return models.DownloadItem{}, false
}

func (m *DownloadManager) GetQueuesSnapshot() []models.DownloadQueue {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]models.DownloadQueue, len(m.queues))
	for i := range m.queues {
		out[i] = m.queues[i]
		out[i].ItemIDs = append([]string(nil), m.queues[i].ItemIDs...)
	}
	return out
}

func (m *DownloadManager) GetLiveStats() models.LiveStats {
	m.mu.Lock()
	defer m.mu.Unlock()
	var st models.LiveStats
	for _, it := range m.items {
		if it.Status == models.StatusDownloading || it.Status == models.StatusProbing || it.Status == models.StatusMerging {
			st.ActiveCount++
			st.TotalSpeed += it.SpeedBps
		}
	}
	return st
}

func inferInitialFileName(rawURL string, isVideoPage, audioOnly bool) string {
	if u, err := url.Parse(strings.TrimSpace(rawURL)); err == nil {
		base := path.Base(u.Path)
		if base != "" && base != "/" && base != "." {
			if dec, err := url.PathUnescape(base); err == nil {
				base = dec
			}
			clean := util.SanitizeFileName(base)
			if isVideoPage {
				stem := strings.TrimSuffix(clean, filepath.Ext(clean))
				if stem == "" {
					stem = "video"
				}
				if audioOnly {
					return stem + ".m4a"
				}
				return stem + ".mp4"
			}
			if clean != "" {
				return clean
			}
		}
	}
	if isVideoPage {
		if audioOnly {
			return "audio.m4a"
		}
		return "video.mp4"
	}
	return "download.bin"
}

type AddDownloadOpts struct {
	URL                    string
	FileName               string
	SaveDirectory          string
	MaxConnections         int
	QueueID                string
	StartImmediately       bool
	IsHLS                  bool
	Referer                string
	UserAgent              string
	Cookie                 string
	CustomHeaders          map[string]string
	Description            string
	KnownTotalBytes        int64
	KnownResumable         bool
	IsVideoPage            bool
	SelectedFormatSelector string
	AudioOnly              bool
}

func (m *DownloadManager) AddDownload(opts AddDownloadOpts) models.DownloadItem {
	m.mu.Lock()
	rawURL := strings.TrimSpace(opts.URL)
	isVid := opts.IsVideoPage || engine.IsKnownVideoSiteURL(rawURL)
	fn := strings.TrimSpace(opts.FileName)
	if fn == "" {
		fn = inferInitialFileName(rawURL, isVid, opts.AudioOnly)
	} else {
		fn = util.SanitizeFileName(fn)
	}
	cat := util.ClassifyCategory(fn, "")
	saveDir := strings.TrimSpace(opts.SaveDirectory)
	if saveDir == "" {
		saveDir = util.TargetDirectoryForCategory(m.settings, cat)
	}
	conns := opts.MaxConnections
	if conns <= 0 {
		conns = m.settings.MaxConnectionsPerDownload
	}
	if conns < 1 {
		conns = 1
	} else if conns > 32 {
		conns = 32
	}
	qID := strings.TrimSpace(opts.QueueID)
	if qID == "" {
		qID = "main"
	}
	totBytes := opts.KnownTotalBytes
	if totBytes == 0 {
		totBytes = -1
	}
	id := util.NewUUIDHex()
	item := models.DownloadItem{
		ID:                     id,
		URL:                    rawURL,
		FileName:               fn,
		SaveDirectory:          saveDir,
		TempPartPath:           filepath.Join(m.settings.TempDirectory, id+"_"+fn+".tdm"),
		Category:               cat,
		TotalBytes:             totBytes,
		IsResumable:            opts.KnownResumable,
		MaxConnections:         conns,
		QueueID:                qID,
		CreatedAt:              time.Now().Format("2006-01-02 15:04:05"),
		Referer:                opts.Referer,
		UserAgent:              opts.UserAgent,
		CookieHeader:           opts.Cookie,
		CustomHeaders:          opts.CustomHeaders,
		Description:            opts.Description,
		IsHlsStream:            opts.IsHLS || strings.Contains(strings.ToLower(rawURL), ".m3u8"),
		IsVideoPage:            isVid,
		SelectedFormatSelector: opts.SelectedFormatSelector,
		AudioOnly:              opts.AudioOnly,
		Status:                 models.StatusQueued,
	}
	item.AppendDiagnostic("İndirme eklendi <- " + rawURL)

	m.items = append([]models.DownloadItem{item}, m.items...)
	for i := range m.queues {
		if m.queues[i].ID == qID {
			m.queues[i].ItemIDs = append(m.queues[i].ItemIDs, id)
			break
		}
	}
	m.saveDownloadsLocked()
	m.saveQueuesLocked()
	m.mu.Unlock()

	m.broadcast(UIEvent{Type: "state"})
	if opts.StartImmediately {
		m.StartDownload(id)
	}
	return item
}

func (m *DownloadManager) StartDownload(itemID string) bool {
	m.mu.Lock()
	if _, active := m.activeRuns[itemID]; active {
		m.mu.Unlock()
		return true
	}
	found := false
	for i := range m.items {
		if m.items[i].ID == itemID {
			if m.items[i].Status == models.StatusCompleted {
				m.mu.Unlock()
				return false
			}
			m.items[i].Status = models.StatusProbing
			m.items[i].ErrorMessage = ""
			found = true
			break
		}
	}
	if found {
		m.saveDownloadsLocked()
	}
	m.mu.Unlock()
	if !found {
		return false
	}
	m.broadcast(UIEvent{Type: "state"})
	m.launchWorker(itemID)
	return true
}

func (m *DownloadManager) launchWorker(itemID string) {
	ctx, cancel := context.WithCancel(context.Background())
	run := &activeRun{
		cancel:    cancel,
		ctrl:      &engine.LiveControl{},
		throttler: throttle.New(0),
		itemMu:    &sync.Mutex{},
	}

	m.mu.Lock()
	if _, exists := m.activeRuns[itemID]; exists || m.shuttingDown.Load() {
		m.mu.Unlock()
		cancel()
		return
	}
	var work models.DownloadItem
	found := false
	for i := range m.items {
		if m.items[i].ID == itemID {
			work = m.items[i]
			work.Segments = append([]models.SegmentInfo(nil), m.items[i].Segments...)
			found = true
			break
		}
	}
	if !found {
		m.mu.Unlock()
		cancel()
		return
	}
	settingsCopy := m.settings
	run.throttler.SetBytesPerSecond(work.SpeedLimitBytesPerSec)
	run.activeWork = &work
	m.activeRuns[itemID] = run
	m.mu.Unlock()

	m.workerWg.Add(1)
	go func() {
		defer m.workerWg.Done()
		defer cancel()

		syncProg := func(updated models.DownloadItem) {
			m.mu.Lock()
			for i := range m.items {
				if m.items[i].ID == itemID {
					curMax := m.items[i].MaxConnections
					curLim := m.items[i].SpeedLimitBytesPerSec
					m.items[i] = updated
					m.items[i].MaxConnections = curMax
					m.items[i].SpeedLimitBytesPerSec = curLim
					break
				}
			}
			m.mu.Unlock()
			m.broadcast(UIEvent{Type: "state"})
		}

		if work.IsVideoPage {
			engine.DownloadVideoSite(ctx, run.activeWork, run.itemMu, settingsCopy, m.globalThr, run.throttler, syncProg)
		} else if work.IsHlsStream {
			engine.DownloadHLS(ctx, run.activeWork, run.itemMu, settingsCopy, m.globalThr, run.throttler, run.ctrl, syncProg)
		} else {
			engine.DownloadSegmented(ctx, run.activeWork, run.itemMu, settingsCopy, m.globalThr, run.throttler, run.ctrl, probe.Probe, syncProg)
		}

		m.mu.Lock()
		delete(m.activeRuns, itemID)
		for i := range m.items {
			if m.items[i].ID == itemID {
				curMax := m.items[i].MaxConnections
				curLim := m.items[i].SpeedLimitBytesPerSec
				run.itemMu.Lock()
				m.items[i] = *run.activeWork
				m.items[i].Segments = append([]models.SegmentInfo(nil), run.activeWork.Segments...)
				run.itemMu.Unlock()
				m.items[i].MaxConnections = curMax
				m.items[i].SpeedLimitBytesPerSec = curLim
				break
			}
		}
		m.saveDownloadsLocked()
		m.mu.Unlock()
		m.broadcast(UIEvent{Type: "state"})
	}()
}

func (m *DownloadManager) PauseDownload(itemID string) bool {
	m.mu.Lock()
	run, hadRun := m.activeRuns[itemID]
	for i := range m.items {
		if m.items[i].ID == itemID && m.items[i].Status == models.StatusQueued {
			m.items[i].Status = models.StatusPaused
		}
	}
	m.mu.Unlock()
	if hadRun && run.cancel != nil {
		run.cancel()
	}
	m.broadcast(UIEvent{Type: "state"})
	return hadRun
}

func (m *DownloadManager) PauseAll() {
	m.mu.Lock()
	ids := make([]string, 0, len(m.activeRuns))
	for id := range m.activeRuns {
		ids = append(ids, id)
	}
	m.mu.Unlock()
	for _, id := range ids {
		m.PauseDownload(id)
	}
}

func (m *DownloadManager) ClearCompleted() {
	m.mu.Lock()
	kept := m.items[:0]
	for _, it := range m.items {
		if it.Status == models.StatusCompleted {
			for qi := range m.queues {
				m.queues[qi].ItemIDs = removeID(m.queues[qi].ItemIDs, it.ID)
			}
		} else {
			kept = append(kept, it)
		}
	}
	m.items = kept
	m.saveDownloadsLocked()
	m.saveQueuesLocked()
	m.mu.Unlock()
	m.broadcast(UIEvent{Type: "state"})
}

func (m *DownloadManager) DeleteDownload(itemID string, deleteFromDisk bool) bool {
	m.PauseDownload(itemID)
	m.waitRunStop(itemID)

	m.mu.Lock()
	idx := -1
	var removed models.DownloadItem
	for i := range m.items {
		if m.items[i].ID == itemID {
			idx = i
			removed = m.items[i]
			break
		}
	}
	if idx < 0 {
		m.mu.Unlock()
		return false
	}
	m.items = append(m.items[:idx], m.items[idx+1:]...)
	for qi := range m.queues {
		m.queues[qi].ItemIDs = removeID(m.queues[qi].ItemIDs, itemID)
	}
	m.saveDownloadsLocked()
	m.saveQueuesLocked()
	m.mu.Unlock()

	_ = os.Remove(removed.TempPartPath)
	_ = os.Remove(removed.TempPartPath + ".meta")
	if deleteFromDisk {
		_ = os.Remove(removed.DestinationPath())
	}
	m.broadcast(UIEvent{Type: "state"})
	return true
}

func (m *DownloadManager) waitRunStop(itemID string) {
	for i := 0; i < 40; i++ {
		m.mu.Lock()
		_, busy := m.activeRuns[itemID]
		m.mu.Unlock()
		if !busy {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func (m *DownloadManager) RedownloadItem(itemID string) bool {
	m.PauseDownload(itemID)
	m.waitRunStop(itemID)
	m.mu.Lock()
	for i := range m.items {
		if m.items[i].ID == itemID {
			_ = os.Remove(m.items[i].TempPartPath)
			_ = os.Remove(m.items[i].TempPartPath + ".meta")
			m.items[i].Segments = nil
			m.items[i].DownloadedBytes = 0
			m.items[i].SHA256 = ""
			m.items[i].MD5 = ""
			m.items[i].ErrorMessage = ""
			m.items[i].Status = models.StatusQueued
			m.saveDownloadsLocked()
			break
		}
	}
	m.mu.Unlock()
	return m.StartDownload(itemID)
}

func (m *DownloadManager) RefreshURL(itemID, newURL string) bool {
	if !util.IsHTTPURL(newURL) {
		return false
	}
	m.mu.Lock()
	_, wasActive := m.activeRuns[itemID]
	m.mu.Unlock()
	if wasActive {
		m.PauseDownload(itemID)
		m.waitRunStop(itemID)
	}
	m.mu.Lock()
	for i := range m.items {
		if m.items[i].ID == itemID {
			m.items[i].FinalURL = strings.TrimSpace(newURL)
			m.items[i].ETag = ""
			m.items[i].ErrorMessage = ""
			m.saveDownloadsLocked()
			break
		}
	}
	m.mu.Unlock()
	m.broadcast(UIEvent{Type: "state"})
	if wasActive {
		m.StartDownload(itemID)
	}
	return true
}

func (m *DownloadManager) SetItemSpeedLimit(itemID string, bps int64) {
	if bps < 0 {
		bps = 0
	}
	m.mu.Lock()
	for i := range m.items {
		if m.items[i].ID == itemID {
			m.items[i].SpeedLimitBytesPerSec = bps
			break
		}
	}
	run := m.activeRuns[itemID]
	m.saveDownloadsLocked()
	m.mu.Unlock()
	if run != nil && run.throttler != nil {
		run.throttler.SetBytesPerSecond(bps)
	}
	m.broadcast(UIEvent{Type: "state"})
}

func (m *DownloadManager) UpdateItemMaxConnections(itemID string, maxConns int) bool {
	if maxConns < 1 {
		maxConns = 1
	} else if maxConns > 32 {
		maxConns = 32
	}
	m.mu.Lock()
	var run *activeRun
	found := false
	for i := range m.items {
		if m.items[i].ID == itemID {
			it := &m.items[i]
			if it.Status == models.StatusCompleted {
				m.mu.Unlock()
				return false
			}
			if (it.Status == models.StatusDownloading || it.Status == models.StatusMerging) &&
				!it.IsResumable && !it.IsHlsStream && !it.IsVideoPage && len(it.Segments) > 0 {
				m.mu.Unlock()
				return false
			}
			it.MaxConnections = maxConns
			found = true
			run = m.activeRuns[itemID]
			break
		}
	}
	if !found {
		m.mu.Unlock()
		return false
	}
	m.saveDownloadsLocked()
	m.mu.Unlock()

	if run != nil {
		run.itemMu.Lock()
		run.activeWork.MaxConnections = maxConns
		run.itemMu.Unlock()
		run.ctrl.NotifyConnectionsChanged()
	}
	m.broadcast(UIEvent{Type: "state"})
	return true
}

func (m *DownloadManager) CreateQueue(name string, maxConcurrent int) models.DownloadQueue {
	if strings.TrimSpace(name) == "" {
		name = "Yeni Kuyruk"
	}
	if maxConcurrent < 1 {
		maxConcurrent = 1
	} else if maxConcurrent > 10 {
		maxConcurrent = 10
	}
	q := models.DownloadQueue{
		ID:            util.NewUUIDHex(),
		Name:          strings.TrimSpace(name),
		MaxConcurrent: maxConcurrent,
		StartHour:     2,
		StopHour:      7,
		ActiveDays:    [7]bool{true, true, true, true, true, true, true},
	}
	m.mu.Lock()
	m.queues = append(m.queues, q)
	m.saveQueuesLocked()
	m.mu.Unlock()
	m.broadcast(UIEvent{Type: "state"})
	return q
}

func (m *DownloadManager) UpdateQueue(q models.DownloadQueue) {
	m.mu.Lock()
	for i := range m.queues {
		if m.queues[i].ID == q.ID {
			running := m.queues[i].IsRunning
			m.queues[i] = q
			m.queues[i].IsRunning = running
			m.saveQueuesLocked()
			break
		}
	}
	m.mu.Unlock()
	m.broadcast(UIEvent{Type: "state"})
}

func (m *DownloadManager) DeleteQueue(queueID string) {
	if queueID == "main" {
		return
	}
	m.mu.Lock()
	idx := -1
	var removed models.DownloadQueue
	for i := range m.queues {
		if m.queues[i].ID == queueID {
			idx = i
			removed = m.queues[i]
			break
		}
	}
	if idx < 0 {
		m.mu.Unlock()
		return
	}
	for _, id := range removed.ItemIDs {
		for ii := range m.items {
			if m.items[ii].ID == id {
				m.items[ii].QueueID = "main"
			}
		}
		for qi := range m.queues {
			if m.queues[qi].ID == "main" {
				m.queues[qi].ItemIDs = append(m.queues[qi].ItemIDs, id)
				break
			}
		}
	}
	m.queues = append(m.queues[:idx], m.queues[idx+1:]...)
	m.saveQueuesLocked()
	m.saveDownloadsLocked()
	m.mu.Unlock()
	m.broadcast(UIEvent{Type: "state"})
}

func (m *DownloadManager) StartQueue(queueID string) {
	m.mu.Lock()
	for i := range m.queues {
		if m.queues[i].ID == queueID {
			m.queues[i].IsRunning = true
			for ii := range m.items {
				if m.items[ii].QueueID == queueID && m.items[ii].Status == models.StatusPaused {
					m.items[ii].Status = models.StatusQueued
				}
			}
			m.saveDownloadsLocked()
			break
		}
	}
	m.mu.Unlock()
	m.broadcast(UIEvent{Type: "state"})
}

func (m *DownloadManager) StopQueue(queueID string) {
	m.mu.Lock()
	var toPause []string
	for i := range m.queues {
		if m.queues[i].ID == queueID {
			m.queues[i].IsRunning = false
			for _, d := range m.items {
				if d.QueueID == queueID && (d.Status == models.StatusDownloading || d.Status == models.StatusProbing) {
					toPause = append(toPause, d.ID)
				}
			}
			break
		}
	}
	m.mu.Unlock()
	for _, id := range toPause {
		m.PauseDownload(id)
	}
	m.broadcast(UIEvent{Type: "state"})
}

func (m *DownloadManager) RaiseExternalDownload(req models.ExternalDownloadRequest) {
	if req.AutoStart {
		m.AddDownload(AddDownloadOpts{
			URL:              req.URL,
			FileName:         req.FileName,
			StartImmediately: true,
			Referer:          req.Referer,
			UserAgent:        req.UserAgent,
			Cookie:           req.Cookie,
			CustomHeaders:    req.Headers,
			Description:      req.SourceTitle,
			IsVideoPage:      req.IsVideoPage,
			AudioOnly:        req.AudioOnly,
		})
		return
	}
	if m.OnExternalDownload != nil {
		m.OnExternalDownload(req)
	}
	m.broadcast(UIEvent{Type: "external_download", Data: req})
}

func (m *DownloadManager) RaiseExternalGrab(req models.ExternalGrabRequest) {
	if m.OnExternalGrab != nil {
		m.OnExternalGrab(req)
	}
	m.broadcast(UIEvent{Type: "external_grab", Data: req})
}

func (m *DownloadManager) schedulerLoop() {
	defer m.schedWg.Done()
	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-m.schedStop:
			return
		case now := <-ticker.C:
			curMin := now.Hour()*60 + now.Minute()
			dayKey := now.Year()*10000 + int(now.Month())*100 + now.Day()
			uniqMin := dayKey*1440 + curMin
			wday := int(now.Weekday()) % 7

			var toStart []string
			var toStopQ []string

			m.mu.Lock()
			for i := range m.queues {
				q := &m.queues[i]
				if q.ScheduleEnabled && q.ActiveDays[wday] {
					startMin := q.StartHour*60 + q.StartMinute
					if curMin == startMin && now.Second() <= 2 && m.lastSchedMin[q.ID+"_start"] != uniqMin {
						m.lastSchedMin[q.ID+"_start"] = uniqMin
						q.IsRunning = true
						for ii := range m.items {
							if m.items[ii].QueueID == q.ID && m.items[ii].Status == models.StatusPaused {
								m.items[ii].Status = models.StatusQueued
							}
						}
					}
					if q.UseStopTime {
						stopMin := q.StopHour*60 + q.StopMinute
						if curMin == stopMin && now.Second() <= 2 && m.lastSchedMin[q.ID+"_stop"] != uniqMin {
							m.lastSchedMin[q.ID+"_stop"] = uniqMin
							toStopQ = append(toStopQ, q.ID)
						}
					}
				}
				if q.IsRunning {
					running, queued := 0, 0
					for _, d := range m.items {
						if d.QueueID != q.ID {
							continue
						}
						if d.Status == models.StatusDownloading || d.Status == models.StatusProbing || d.Status == models.StatusMerging {
							running++
						} else if d.Status == models.StatusQueued {
							queued++
						}
					}
					slots := q.MaxConcurrent - running
					if slots > 0 && queued > 0 {
						for _, d := range m.items {
							if slots == 0 {
								break
							}
							if d.QueueID == q.ID && d.Status == models.StatusQueued {
								toStart = append(toStart, d.ID)
								slots--
							}
						}
					} else if running == 0 && queued == 0 {
						q.IsRunning = false
					}
				}
			}
			m.mu.Unlock()

			for _, qid := range toStopQ {
				m.StopQueue(qid)
			}
			for _, id := range toStart {
				m.StartDownload(id)
			}
		}
	}
}

func (m *DownloadManager) loadState() {
	m.settings = util.DefaultSettings(m.dataDir, m.defaultDlDir)
	if raw, err := os.ReadFile(m.settingsPath); err == nil {
		var s models.AppSettings
		if json.Unmarshal(raw, &s) == nil {
			if s.DefaultSaveDirectory == "" {
				s.DefaultSaveDirectory = m.defaultDlDir
			}
			if s.TempDirectory == "" {
				s.TempDirectory = filepath.Join(m.dataDir, "temp")
			}
			if s.MaxConnectionsPerDownload < 1 {
				s.MaxConnectionsPerDownload = 8
			}
			if s.CustomUserAgent == "" {
				s.CustomUserAgent = util.DefaultUserAgent
			}
			if s.Language == "" {
				s.Language = "tr"
			}
			if s.Theme == "" {
				s.Theme = "dark"
			}
			if s.BrowserBridgePort <= 0 {
				s.BrowserBridgePort = 49271
			}
			m.settings = s
		}
	}
	if m.settings.GlobalSpeedLimitKBps > 0 {
		m.globalThr.SetBytesPerSecond(m.settings.GlobalSpeedLimitKBps * 1024)
	}

	if raw, err := os.ReadFile(m.queuesPath); err == nil {
		var qs []models.DownloadQueue
		if json.Unmarshal(raw, &qs) == nil {
			m.queues = qs
		}
	}
	if len(m.queues) == 0 {
		m.queues = []models.DownloadQueue{{
			ID:            "main",
			Name:          "Ana Kuyruk",
			MaxConcurrent: 3,
			StartHour:     2,
			StopHour:      7,
			ActiveDays:    [7]bool{true, true, true, true, true, true, true},
		}}
	}

	if raw, err := os.ReadFile(m.downloadsPath); err == nil {
		var items []models.DownloadItem
		if json.Unmarshal(raw, &items) == nil {
			for i := range items {
				if items[i].Status == models.StatusDownloading || items[i].Status == models.StatusProbing || items[i].Status == models.StatusMerging {
					items[i].Status = models.StatusPaused
				}
			}
			m.items = items
		}
	}
}

func (m *DownloadManager) saveSettingsLocked() {
	if data, err := json.MarshalIndent(m.settings, "", "  "); err == nil {
		_ = util.WriteFileAtomic(m.settingsPath, data)
	}
}

func (m *DownloadManager) saveQueuesLocked() {
	if data, err := json.MarshalIndent(m.queues, "", "  "); err == nil {
		_ = util.WriteFileAtomic(m.queuesPath, data)
	}
}

func (m *DownloadManager) saveDownloadsLocked() {
	if data, err := json.MarshalIndent(m.items, "", "  "); err == nil {
		_ = util.WriteFileAtomic(m.downloadsPath, data)
	}
}

func removeID(slice []string, target string) []string {
	out := slice[:0]
	for _, s := range slice {
		if s != target {
			out = append(out, s)
		}
	}
	return out
}
