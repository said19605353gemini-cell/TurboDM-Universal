package engine

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"turbodm/internal/models"
	"turbodm/internal/throttle"
	"turbodm/internal/util"
)

var knownVideoHosts = map[string]struct{}{
	"youtube.com": {}, "youtu.be": {}, "music.youtube.com": {}, "youtube-nocookie.com": {},
	"vimeo.com": {}, "player.vimeo.com": {}, "dailymotion.com": {}, "dai.ly": {},
	"tiktok.com": {}, "instagram.com": {}, "twitter.com": {}, "x.com": {},
	"twitch.tv": {}, "clips.twitch.tv": {}, "kick.com": {},
	"facebook.com": {}, "fb.watch": {}, "reddit.com": {}, "v.redd.it": {},
	"soundcloud.com": {}, "vk.com": {}, "bilibili.com": {}, "rumble.com": {},
	"odysee.com": {}, "streamable.com": {},
}

func IsKnownVideoSiteURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return false
	}
	h := strings.ToLower(u.Hostname())
	h = strings.TrimPrefix(h, "www.")
	h = strings.TrimPrefix(h, "m.")
	_, ok := knownVideoHosts[h]
	return ok
}

func IsYouTubeURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	h := strings.ToLower(u.Hostname())
	h = strings.TrimPrefix(h, "www.")
	h = strings.TrimPrefix(h, "m.")
	return h == "youtube.com" || h == "youtu.be" || h == "music.youtube.com" || h == "youtube-nocookie.com"
}

func CreateStandardPresets() []models.VideoFormatInfo {
	return []models.VideoFormatInfo{
		{
			FormatSelector: "bestvideo[vcodec^=avc1][ext=mp4]+bestaudio[ext=m4a]/bestvideo[ext=mp4]+bestaudio[ext=m4a]/best[ext=mp4]/best",
			Extension:      "mp4",
			Resolution:     "En iyi",
			RequiresFfmpeg: true,
			DisplayName:    "En İyi Kalite (Video + Ses MP4)",
		},
		{
			FormatSelector: "bestvideo[height<=2160][ext=mp4]+bestaudio[ext=m4a]/bestvideo[height<=2160]+bestaudio/best[height<=2160]",
			Extension:      "mp4",
			Resolution:     "2160p",
			Height:         2160,
			RequiresFfmpeg: true,
			DisplayName:    "4K Ultra HD (2160p MP4)",
		},
		{
			FormatSelector: "bestvideo[height<=1080][vcodec^=avc1]+bestaudio[ext=m4a]/bestvideo[height<=1080]+bestaudio/best[height<=1080]",
			Extension:      "mp4",
			Resolution:     "1080p",
			Height:         1080,
			RequiresFfmpeg: true,
			DisplayName:    "Full HD 1080p (MP4)",
		},
		{
			FormatSelector: "bestvideo[height<=720][vcodec^=avc1]+bestaudio[ext=m4a]/bestvideo[height<=720]+bestaudio/best[height<=720]",
			Extension:      "mp4",
			Resolution:     "720p",
			Height:         720,
			RequiresFfmpeg: true,
			DisplayName:    "HD 720p (MP4)",
		},
		{
			FormatSelector: "bestvideo[height<=480][vcodec^=avc1]+bestaudio[ext=m4a]/bestvideo[height<=480]+bestaudio/best[height<=480]",
			Extension:      "mp4",
			Resolution:     "480p",
			Height:         480,
			RequiresFfmpeg: true,
			DisplayName:    "SD 480p (MP4)",
		},
		{
			FormatSelector: "bestvideo[height<=360][vcodec^=avc1]+bestaudio[ext=m4a]/bestvideo[height<=360]+bestaudio/best[height<=360]",
			Extension:      "mp4",
			Resolution:     "360p",
			Height:         360,
			RequiresFfmpeg: true,
			DisplayName:    "360p Hızlı (MP4)",
		},
		{
			FormatSelector: "__AUDIO_MP3__",
			Extension:      "mp3",
			Resolution:     "Ses",
			IsAudioOnly:    true,
			RequiresFfmpeg: true,
			DisplayName:    "Sadece Ses (MP3)",
		},
		{
			FormatSelector: "bestaudio[ext=m4a]/bestaudio/best",
			Extension:      "m4a",
			Resolution:     "Ses",
			IsAudioOnly:    true,
			RequiresFfmpeg: false,
			DisplayName:    "Sadece Ses (M4A / AAC)",
		},
	}
}

func AdaptFormatSelector(selector string, audioOnly, hasFfmpeg bool) string {
	if selector == "" {
		if audioOnly {
			if hasFfmpeg {
				return "bestaudio[ext=m4a]/bestaudio/best"
			}
			return "bestaudio/best"
		}
		if hasFfmpeg {
			return "bestvideo[vcodec^=avc1][ext=mp4]+bestaudio[ext=m4a]/bestvideo[ext=mp4]+bestaudio[ext=m4a]/best[ext=mp4]/best"
		}
		return "best[ext=mp4]/best"
	}
	if selector == "__AUDIO_MP3__" {
		if hasFfmpeg {
			return "bestaudio/best"
		}
		return "bestaudio[ext=m4a]/bestaudio/best"
	}
	if hasFfmpeg || audioOnly {
		return selector
	}
	for _, p := range strings.Split(selector, "/") {
		if p != "" && !strings.Contains(p, "+") {
			return p
		}
	}
	return "best[ext=mp4]/best"
}

func FindYtDlp(s models.AppSettings) string {
	if s.CustomYtDlpPath != "" {
		if _, err := os.Stat(s.CustomYtDlpPath); err == nil {
			return s.CustomYtDlpPath
		}
	}
	for _, cand := range []string{"yt-dlp", "yt-dlp_linux", "yt-dlp_macos"} {
		if p, err := exec.LookPath(cand); err == nil {
			return p
		}
	}
	return ""
}

func FindFfmpeg(s models.AppSettings) string {
	if s.CustomFfmpegPath != "" {
		if _, err := os.Stat(s.CustomFfmpegPath); err == nil {
			return s.CustomFfmpegPath
		}
	}
	if p, err := exec.LookPath("ffmpeg"); err == nil {
		return p
	}
	return ""
}

type ParsedYtProgress struct {
	Valid      bool
	Percent    float64
	SpeedBps   float64
	TotalBytes int64
}

func sizeMultiplier(unit string) float64 {
	switch strings.ToLower(unit) {
	case "kb":
		return 1000
	case "mb":
		return 1000 * 1000
	case "gb":
		return 1000 * 1000 * 1000
	case "kib":
		return 1024
	case "mib":
		return 1024 * 1024
	case "gib":
		return 1024 * 1024 * 1024
	default:
		return 1
	}
}

func parseNumUnit(s string) (float64, string) {
	s = strings.TrimLeft(s, " ~")
	end := 0
	for end < len(s) && ((s[end] >= '0' && s[end] <= '9') || s[end] == '.') {
		end++
	}
	if end == 0 {
		return 0, ""
	}
	val, _ := strconv.ParseFloat(s[:end], 64)
	uEnd := end
	for uEnd < len(s) && ((s[uEnd] >= 'a' && s[uEnd] <= 'z') || (s[uEnd] >= 'A' && s[uEnd] <= 'Z')) {
		uEnd++
	}
	return val, s[end:uEnd]
}

func ParseYtDlpProgressLine(line string) ParsedYtProgress {
	var p ParsedYtProgress
	if !strings.Contains(strings.ToLower(line), "[download]") {
		return p
	}
	pctIdx := strings.IndexByte(line, '%')
	if pctIdx < 0 {
		return p
	}
	start := pctIdx
	for start > 0 && ((line[start-1] >= '0' && line[start-1] <= '9') || line[start-1] == '.') {
		start--
	}
	if start >= pctIdx {
		return p
	}
	pct, err := strconv.ParseFloat(line[start:pctIdx], 64)
	if err != nil {
		return p
	}
	if pct < 0 {
		pct = 0
	} else if pct > 100 {
		pct = 100
	}
	p.Valid = true
	p.Percent = pct

	lower := strings.ToLower(line)
	if atIdx := strings.Index(lower, " at "); atIdx >= 0 {
		v, u := parseNumUnit(lower[atIdx+4:])
		p.SpeedBps = v * sizeMultiplier(u)
	}
	if ofIdx := strings.Index(lower, " of "); ofIdx >= 0 {
		v, u := parseNumUnit(lower[ofIdx+4:])
		if v > 0 {
			p.TotalBytes = int64(v * sizeMultiplier(u))
		}
	}
	return p
}

func ProbeVideoPage(ctx context.Context, targetURL string, s models.AppSettings, tpl *models.DownloadItem) models.UrlProbeResult {
	res := models.UrlProbeResult{
		RequestedURL: targetURL,
		FinalURL:     targetURL,
		FileName:     "video.mp4",
		TotalBytes:   -1,
		IsVideoPage:  true,
		VideoFormats: CreateStandardPresets(),
	}
	yt := FindYtDlp(s)
	if yt == "" {
		res.VideoToolsMissing = true
		res.ErrorMessage = "yt-dlp sistem PATH içinde bulunamadı (video indirme için yt-dlp kurun)."
		return res
	}
	args := []string{"--dump-single-json", "--no-warnings", "--no-playlist"}
	ua := s.CustomUserAgent
	if tpl != nil && tpl.UserAgent != "" {
		ua = tpl.UserAgent
	}
	if ua != "" {
		args = append(args, "--user-agent", ua)
	}
	if tpl != nil && tpl.Referer != "" {
		args = append(args, "--add-header", "Referer:"+tpl.Referer)
	}
	args = append(args, targetURL)

	cmd := exec.CommandContext(ctx, yt, args...)
	out, err := cmd.Output()
	if err != nil {
		res.ErrorMessage = fmt.Sprintf("yt-dlp video bilgisi alınamadı: %v", err)
		return res
	}
	var payload struct {
		Title string `json:"title"`
	}
	if json.Unmarshal(out, &payload) == nil && payload.Title != "" {
		res.VideoTitle = payload.Title
		res.FileName = util.SanitizeFileName(payload.Title) + ".mp4"
	}
	res.Success = true
	return res
}

func IsGenericVideoName(name string) bool {
	stem := strings.ToLower(strings.TrimSuffix(filepath.Base(name), filepath.Ext(name)))
	return stem == "" || stem == "watch" || stem == "video" || stem == "download" || stem == "stream" || stem == "media"
}

func DownloadVideoSite(
	ctx context.Context,
	item *models.DownloadItem,
	itemMu *sync.Mutex,
	s models.AppSettings,
	globalThr, itemThr *throttle.SpeedThrottler,
	onProgress func(models.DownloadItem),
) {
	emit := func() {
		itemMu.Lock()
		snap := *item
		itemMu.Unlock()
		onProgress(snap)
	}

	itemMu.Lock()
	item.ErrorMessage = ""
	item.TransientStatusDetail = "Video hazırlanıyor..."
	item.Status = models.StatusProbing
	itemThr.SetBytesPerSecond(item.SpeedLimitBytesPerSec)
	effURL := item.EffectiveURL()
	itemMu.Unlock()
	emit()

	yt := FindYtDlp(s)
	if yt == "" {
		itemMu.Lock()
		item.TransientStatusDetail = ""
		item.Status = models.StatusError
		item.ErrorMessage = "yt-dlp bulunamadı. Lütfen sisteme yt-dlp (ve tercihen ffmpeg) kurun."
		itemMu.Unlock()
		emit()
		return
	}
	ffmpeg := FindFfmpeg(s)

	workDir := filepath.Join(s.TempDirectory, "yt_"+item.ID)
	_ = os.MkdirAll(workDir, 0o755)
	_ = os.MkdirAll(item.SaveDirectory, 0o755)

	isMp3 := item.SelectedFormatSelector == "__AUDIO_MP3__" ||
		(item.AudioOnly && strings.EqualFold(filepath.Ext(item.FileName), ".mp3"))

	generic := IsGenericVideoName(item.FileName)
	outTpl := filepath.Join(workDir, strings.TrimSuffix(util.SanitizeFileName(item.FileName), filepath.Ext(item.FileName))+".%(ext)s")
	if generic {
		outTpl = filepath.Join(workDir, "%(title).120B.%(ext)s")
	}

	itemMu.Lock()
	item.TransientStatusDetail = ""
	item.IsResumable = true
	item.Status = models.StatusDownloading
	item.Segments = []models.SegmentInfo{{Index: 0, StartByte: 0, EndByte: 999, Status: models.SegDownloading}}
	itemMu.Unlock()
	emit()

	args := []string{"--newline", "--no-playlist", "--no-part", "-o", outTpl}
	if ffmpeg != "" {
		args = append(args, "--ffmpeg-location", ffmpeg)
	}
	fmtSel := AdaptFormatSelector(item.SelectedFormatSelector, item.AudioOnly, ffmpeg != "")
	if isMp3 && ffmpeg != "" {
		args = append(args, "-x", "--audio-format", "mp3", "--audio-quality", "0")
	} else {
		args = append(args, "-f", fmtSel)
		if !item.AudioOnly && ffmpeg != "" {
			args = append(args, "--merge-output-format", "mp4")
		}
	}

	gLim := globalThr.GetBytesPerSecond()
	iLim := itemThr.GetBytesPerSecond()
	effLim := max(gLim, iLim)
	if gLim > 0 && iLim > 0 {
		effLim = min(gLim, iLim)
	}
	if effLim > 0 {
		args = append(args, "-r", strconv.FormatInt(effLim, 10))
	}
	if item.UserAgent != "" {
		args = append(args, "--user-agent", item.UserAgent)
	} else if s.CustomUserAgent != "" {
		args = append(args, "--user-agent", s.CustomUserAgent)
	}
	if item.Referer != "" {
		args = append(args, "--add-header", "Referer:"+item.Referer)
	}
	if item.CookieHeader != "" {
		args = append(args, "--add-header", "Cookie:"+item.CookieHeader)
	}
	args = append(args, effURL)

	cmd := exec.CommandContext(ctx, yt, args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		itemMu.Lock()
		item.Status = models.StatusError
		item.ErrorMessage = err.Error()
		itemMu.Unlock()
		emit()
		return
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		itemMu.Lock()
		item.Status = models.StatusError
		item.ErrorMessage = err.Error()
		itemMu.Unlock()
		emit()
		return
	}

	sc := bufio.NewScanner(stdout)
	var lastLine string
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		lastLine = line
		if parsed := ParseYtDlpProgressLine(line); parsed.Valid {
			itemMu.Lock()
			if parsed.TotalBytes > 0 {
				item.TotalBytes = parsed.TotalBytes
			}
			if item.TotalBytes > 0 {
				item.DownloadedBytes = int64(parsed.Percent / 100.0 * float64(item.TotalBytes))
			}
			item.SpeedBps = parsed.SpeedBps
			if len(item.Segments) > 0 {
				item.Segments[0].DownloadedBytes = int64(parsed.Percent * 10)
				item.Segments[0].SpeedBps = parsed.SpeedBps
			}
			itemMu.Unlock()
			emit()
		} else if strings.HasPrefix(line, "[Merger]") || strings.Contains(line, "Merging formats") {
			itemMu.Lock()
			item.Status = models.StatusMerging
			item.TransientStatusDetail = "Ses ve video birleştiriliyor..."
			itemMu.Unlock()
			emit()
		}
	}

	waitErr := cmd.Wait()
	if ctx.Err() != nil {
		itemMu.Lock()
		item.Status = models.StatusPaused
		item.SpeedBps = 0
		item.TransientStatusDetail = ""
		itemMu.Unlock()
		emit()
		return
	}
	if waitErr != nil {
		itemMu.Lock()
		item.Status = models.StatusError
		item.SpeedBps = 0
		item.TransientStatusDetail = ""
		if lastLine != "" {
			item.ErrorMessage = lastLine
		} else {
			item.ErrorMessage = waitErr.Error()
		}
		itemMu.Unlock()
		emit()
		return
	}

	entries, _ := os.ReadDir(workDir)
	var produced string
	var bestSz int64 = -1
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		n := e.Name()
		if strings.HasSuffix(n, ".part") || strings.HasSuffix(n, ".ytdl") {
			continue
		}
		if info, err := e.Info(); err == nil && info.Size() > bestSz {
			bestSz = info.Size()
			produced = filepath.Join(workDir, n)
		}
	}
	if produced == "" {
		itemMu.Lock()
		item.Status = models.StatusError
		item.ErrorMessage = "İndirilen video dosyası bulunamadı."
		itemMu.Unlock()
		emit()
		return
	}

	finalName := util.SanitizeFileName(filepath.Base(produced))
	if !generic {
		stem := strings.TrimSuffix(util.SanitizeFileName(item.FileName), filepath.Ext(item.FileName))
		finalName = stem + strings.ToLower(filepath.Ext(produced))
	}
	destPath := filepath.Join(item.SaveDirectory, finalName)
	if _, err := os.Stat(destPath); err == nil && s.DuplicateRule != "overwrite" {
		destPath = util.MakeUniqueFilePath(item.SaveDirectory, finalName)
		finalName = filepath.Base(destPath)
	}
	if err := util.MoveFileRobust(produced, destPath); err != nil {
		itemMu.Lock()
		item.Status = models.StatusError
		item.ErrorMessage = err.Error()
		itemMu.Unlock()
		emit()
		return
	}
	_ = os.RemoveAll(workDir)

	md5Hex, shaHex, _ := util.ComputeFileChecksums(destPath)
	itemMu.Lock()
	item.FileName = finalName
	item.Category = util.ClassifyCategory(finalName, "")
	item.TotalBytes = bestSz
	item.DownloadedBytes = bestSz
	item.SpeedBps = 0
	item.TransientStatusDetail = ""
	if len(item.Segments) > 0 {
		item.Segments[0].DownloadedBytes = 999
		item.Segments[0].Status = models.SegCompleted
		item.Segments[0].SpeedBps = 0
	}
	item.MD5 = md5Hex
	item.SHA256 = shaHex
	item.Status = models.StatusCompleted
	itemMu.Unlock()
	emit()
}
