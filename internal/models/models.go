package models

import (
	"path/filepath"
	"time"
)

type DownloadStatus int

const (
	StatusQueued DownloadStatus = iota
	StatusProbing
	StatusDownloading
	StatusMerging
	StatusPaused
	StatusCompleted
	StatusError
)

func (s DownloadStatus) String() string {
	switch s {
	case StatusQueued:
		return "queued"
	case StatusProbing:
		return "probing"
	case StatusDownloading:
		return "downloading"
	case StatusMerging:
		return "merging"
	case StatusPaused:
		return "paused"
	case StatusCompleted:
		return "completed"
	case StatusError:
		return "error"
	default:
		return "unknown"
	}
}

func StatusLabel(s DownloadStatus, lang string) string {
	tr := lang != "en"
	switch s {
	case StatusQueued:
		if tr {
			return "Kuyrukta"
		}
		return "Queued"
	case StatusProbing:
		if tr {
			return "Bağlanıyor"
		}
		return "Connecting"
	case StatusDownloading:
		if tr {
			return "İndiriliyor"
		}
		return "Downloading"
	case StatusMerging:
		if tr {
			return "Birleştiriliyor"
		}
		return "Merging"
	case StatusPaused:
		if tr {
			return "Duraklatıldı"
		}
		return "Paused"
	case StatusCompleted:
		if tr {
			return "Tamamlandı"
		}
		return "Completed"
	case StatusError:
		if tr {
			return "Hata"
		}
		return "Error"
	default:
		return "-"
	}
}

type DownloadCategory int

const (
	CatAll DownloadCategory = iota
	CatCompressed
	CatDocuments
	CatMusic
	CatPrograms
	CatVideo
	CatOther
)

type SegmentStatus int

const (
	SegPending SegmentStatus = iota
	SegConnecting
	SegDownloading
	SegCompleted
	SegPaused
	SegError
)

type SegmentInfo struct {
	Index           int           `json:"index"`
	StartByte       int64         `json:"startByte"`
	EndByte         int64         `json:"endByte"`
	DownloadedBytes int64         `json:"downloadedBytes"`
	Status          SegmentStatus `json:"status"`
	SpeedBps        float64       `json:"speedBytesPerSec"`
	LastError       string        `json:"lastError,omitempty"`
}

func (s SegmentInfo) TotalLength() int64 {
	if s.EndByte >= s.StartByte {
		return s.EndByte - s.StartByte + 1
	}
	return -1
}

func (s SegmentInfo) RemainingBytes() int64 {
	if s.EndByte >= s.StartByte {
		rem := s.TotalLength() - s.DownloadedBytes
		if rem > 0 {
			return rem
		}
		return 0
	}
	return 1<<62 - 1
}

type HlsVariantInfo struct {
	URL        string `json:"url"`
	Bandwidth  int64  `json:"bandwidth"`
	Resolution string `json:"resolution"`
	Codecs     string `json:"codecs,omitempty"`
}

type VideoFormatInfo struct {
	FormatSelector string `json:"formatSelector"`
	DirectURL      string `json:"directUrl,omitempty"`
	Extension      string `json:"extension"`
	Resolution     string `json:"resolution"`
	Height         int    `json:"height"`
	EstimatedBytes int64  `json:"estimatedBytes"`
	IsAudioOnly    bool   `json:"isAudioOnly"`
	RequiresFfmpeg bool   `json:"requiresFfmpeg"`
	DisplayName    string `json:"displayName"`
}

type UrlProbeResult struct {
	Success           bool              `json:"success"`
	RequestedURL      string            `json:"requestedUrl"`
	FinalURL          string            `json:"finalUrl"`
	FileName          string            `json:"fileName"`
	TotalBytes        int64             `json:"totalBytes"`
	IsResumable       bool              `json:"isResumable"`
	ContentType       string            `json:"contentType"`
	ETag              string            `json:"etag,omitempty"`
	LastModified      string            `json:"lastModified,omitempty"`
	IsHlsPlaylist     bool              `json:"isHlsPlaylist"`
	HlsVariants       []HlsVariantInfo  `json:"hlsVariants,omitempty"`
	IsVideoPage       bool              `json:"isVideoPage"`
	VideoTitle        string            `json:"videoTitle,omitempty"`
	VideoFormats      []VideoFormatInfo `json:"videoFormats,omitempty"`
	VideoToolsMissing bool              `json:"videoToolsMissing"`
	ErrorMessage      string            `json:"errorMessage,omitempty"`
	HttpStatusCode    int               `json:"httpStatusCode"`
}

type DownloadItem struct {
	ID                     string            `json:"id"`
	URL                    string            `json:"url"`
	FinalURL               string            `json:"finalUrl,omitempty"`
	FileName               string            `json:"fileName"`
	SaveDirectory          string            `json:"saveDirectory"`
	TempPartPath           string            `json:"tempPartPath"`
	Category               DownloadCategory  `json:"category"`
	TotalBytes             int64             `json:"totalBytes"`
	DownloadedBytes        int64             `json:"downloadedBytes"`
	Status                 DownloadStatus    `json:"status"`
	IsResumable            bool              `json:"isResumable"`
	MaxConnections         int               `json:"maxConnections"`
	SpeedLimitBytesPerSec  int64             `json:"speedLimitBytesPerSec"`
	Referer                string            `json:"referer,omitempty"`
	UserAgent              string            `json:"userAgent,omitempty"`
	CookieHeader           string            `json:"cookieHeader,omitempty"`
	CustomHeaders          map[string]string `json:"customHeaders,omitempty"`
	QueueID                string            `json:"queueId"`
	CreatedAt              string            `json:"createdAt"`
	CompletedAt            string            `json:"completedAt,omitempty"`
	ContentType            string            `json:"contentType,omitempty"`
	ETag                   string            `json:"etag,omitempty"`
	LastModified           string            `json:"lastModified,omitempty"`
	ErrorMessage           string            `json:"errorMessage,omitempty"`
	Description            string            `json:"description,omitempty"`
	SHA256                 string            `json:"sha256,omitempty"`
	MD5                    string            `json:"md5,omitempty"`
	IsHlsStream            bool              `json:"isHlsStream"`
	HlsTotalSegments       int               `json:"hlsTotalSegments"`
	HlsCompletedSegments   int               `json:"hlsCompletedSegments"`
	IsVideoPage            bool              `json:"isVideoPage"`
	SelectedFormatSelector string            `json:"selectedFormatSelector,omitempty"`
	AudioOnly              bool              `json:"audioOnly"`
	Segments               []SegmentInfo     `json:"segments,omitempty"`
	SpeedBps               float64           `json:"speedBytesPerSec"`
	TransientStatusDetail  string            `json:"transientStatusDetail,omitempty"`
	DiagnosticTrace        []string          `json:"diagnosticTrace,omitempty"`
}

func (d *DownloadItem) EffectiveURL() string {
	if d.FinalURL != "" {
		return d.FinalURL
	}
	return d.URL
}

func (d *DownloadItem) DestinationPath() string {
	return filepath.Join(d.SaveDirectory, d.FileName)
}

func (d *DownloadItem) ProgressPercent() float64 {
	if d.IsHlsStream && d.HlsTotalSegments > 0 {
		pct := float64(d.HlsCompletedSegments) / float64(d.HlsTotalSegments) * 100.0
		if pct < 0 {
			return 0
		}
		if pct > 100 {
			return 100
		}
		return pct
	}
	if d.TotalBytes <= 0 {
		if d.Status == StatusCompleted {
			return 100.0
		}
		return 0.0
	}
	pct := float64(d.DownloadedBytes) / float64(d.TotalBytes) * 100.0
	if pct < 0 {
		return 0
	}
	if pct > 100 {
		return 100
	}
	return pct
}

func (d *DownloadItem) AppendDiagnostic(line string) {
	ts := time.Now().Format("15:04:05")
	d.DiagnosticTrace = append(d.DiagnosticTrace, "["+ts+"] "+line)
	if len(d.DiagnosticTrace) > 300 {
		d.DiagnosticTrace = d.DiagnosticTrace[len(d.DiagnosticTrace)-300:]
	}
}

type DownloadQueue struct {
	ID              string   `json:"id"`
	Name            string   `json:"name"`
	MaxConcurrent   int      `json:"maxConcurrent"`
	ScheduleEnabled bool     `json:"scheduleEnabled"`
	StartHour       int      `json:"startHour"`
	StartMinute     int      `json:"startMinute"`
	StopHour        int      `json:"stopHour"`
	StopMinute      int      `json:"stopMinute"`
	UseStopTime     bool     `json:"useStopTime"`
	ActiveDays      [7]bool  `json:"activeDays"`
	ItemIDs         []string `json:"itemIds"`
	IsRunning       bool     `json:"isRunning"`
}

type AppSettings struct {
	Language                  string `json:"language"` // "tr" or "en"
	Theme                     string `json:"theme"`    // "dark" or "light"
	DefaultSaveDirectory      string `json:"defaultSaveDirectory"`
	TempDirectory             string `json:"tempDirectory"`
	MaxConnectionsPerDownload int    `json:"maxConnectionsPerDownload"`
	GlobalSpeedLimitKBps      int64  `json:"globalSpeedLimitKBps"`
	ConnectTimeoutSeconds     int    `json:"connectTimeoutSeconds"`
	MaxRetries                int    `json:"maxRetries"`
	DuplicateRule             string `json:"duplicateRule"` // "autorename" or "overwrite"
	ProxyURL                  string `json:"proxyUrl"`
	CustomUserAgent           string `json:"customUserAgent"`
	UseCategorySubfolders     bool   `json:"useCategorySubfolders"`
	BrowserBridgePort         int    `json:"browserBridgePort"`
	CustomYtDlpPath           string `json:"customYtDlpPath"`
	CustomFfmpegPath          string `json:"customFfmpegPath"`
}

type GrabbedLinkItem struct {
	URL        string           `json:"url"`
	FileName   string           `json:"fileName"`
	Extension  string           `json:"extension"`
	Category   DownloadCategory `json:"category"`
	SourceTag  string           `json:"sourceTag"`
	SizeBytes  int64            `json:"sizeBytes"`
	IsSelected bool             `json:"isSelected"`
}

type ExternalDownloadRequest struct {
	URL              string            `json:"url"`
	FileName         string            `json:"fileName,omitempty"`
	Referer          string            `json:"referer,omitempty"`
	UserAgent        string            `json:"userAgent,omitempty"`
	Cookie           string            `json:"cookie,omitempty"`
	Headers          map[string]string `json:"headers,omitempty"`
	AutoStart        bool              `json:"autoStart"`
	SourceTitle      string            `json:"sourceTitle,omitempty"`
	IsVideoPage      bool              `json:"isVideoPage"`
	AudioOnly        bool              `json:"audioOnly"`
	PreferredQuality string            `json:"preferredQuality,omitempty"`
}

type ExternalGrabRequest struct {
	PageURL string   `json:"pageUrl"`
	Links   []string `json:"links"`
}

type LiveStats struct {
	ActiveCount int     `json:"activeCount"`
	TotalSpeed  float64 `json:"totalSpeedBps"`
}
