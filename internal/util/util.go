package util

import (
	"crypto/md5"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"turbodm/internal/models"
)

const DefaultUserAgent = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/134.0.0.0 Safari/537.36"

func NewUUIDHex() string {
	var b [16]byte
	_, err := rand.Read(b[:])
	if err != nil {
		return fmt.Sprintf("%016x", os.Getpid())
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return hex.EncodeToString(b[:])
}

func DefaultDataDir() string {
	if xdg := strings.TrimSpace(os.Getenv("XDG_DATA_HOME")); xdg != "" {
		return filepath.Join(xdg, "TurboDM")
	}
	home, _ := os.UserHomeDir()
	if home == "" {
		home = "."
	}
	if runtime.GOOS == "darwin" {
		return filepath.Join(home, "Library", "Application Support", "TurboDM")
	}
	return filepath.Join(home, ".local", "share", "TurboDM")
}

func DefaultDownloadDir() string {
	if xdg := strings.TrimSpace(os.Getenv("XDG_DOWNLOAD_DIR")); xdg != "" {
		return xdg
	}
	home, _ := os.UserHomeDir()
	if home == "" {
		return filepath.Join(".", "Downloads")
	}
	return filepath.Join(home, "Downloads")
}

func DefaultSettings(dataDir, dlDir string) models.AppSettings {
	if dataDir == "" {
		dataDir = DefaultDataDir()
	}
	if dlDir == "" {
		dlDir = DefaultDownloadDir()
	}
	return models.AppSettings{
		Language:                  "tr",
		Theme:                     "dark",
		DefaultSaveDirectory:      dlDir,
		TempDirectory:             filepath.Join(dataDir, "temp"),
		MaxConnectionsPerDownload: 8,
		GlobalSpeedLimitKBps:      0,
		ConnectTimeoutSeconds:     25,
		MaxRetries:                5,
		DuplicateRule:             "autorename",
		CustomUserAgent:           DefaultUserAgent,
		UseCategorySubfolders:     true,
		BrowserBridgePort:         49271,
	}
}

func TargetDirectoryForCategory(s models.AppSettings, cat models.DownloadCategory) string {
	base := s.DefaultSaveDirectory
	if base == "" {
		base = DefaultDownloadDir()
	}
	if !s.UseCategorySubfolders {
		return base
	}
	switch cat {
	case models.CatCompressed:
		return filepath.Join(base, "Compressed")
	case models.CatDocuments:
		return filepath.Join(base, "Documents")
	case models.CatMusic:
		return filepath.Join(base, "Music")
	case models.CatPrograms:
		return filepath.Join(base, "Programs")
	case models.CatVideo:
		return filepath.Join(base, "Video")
	default:
		return base
	}
}

func IsHTTPURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return false
	}
	s := strings.ToLower(u.Scheme)
	return s == "http" || s == "https"
}

func SanitizeFileName(name string) string {
	s := strings.TrimSpace(name)
	if s == "" {
		return "download.bin"
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r < 32 || strings.ContainsRune(`<>:"/\|?*`, r) {
			b.WriteByte('_')
		} else {
			b.WriteRune(r)
		}
	}
	cleaned := strings.Trim(b.String(), ". ")
	if cleaned == "" {
		return "download.bin"
	}
	return cleaned
}

func MakeUniqueFilePath(dir, fileName string) string {
	clean := SanitizeFileName(fileName)
	cand := filepath.Join(dir, clean)
	if _, err := os.Stat(cand); os.IsNotExist(err) {
		return cand
	}
	ext := filepath.Ext(clean)
	stem := strings.TrimSuffix(clean, ext)
	for i := 1; i < 10000; i++ {
		next := filepath.Join(dir, fmt.Sprintf("%s (%d)%s", stem, i, ext))
		if _, err := os.Stat(next); os.IsNotExist(err) {
			return next
		}
	}
	return cand
}

var extCategoryMap = map[string]models.DownloadCategory{
	".zip": models.CatCompressed, ".rar": models.CatCompressed, ".7z": models.CatCompressed,
	".tar": models.CatCompressed, ".gz": models.CatCompressed, ".bz2": models.CatCompressed,
	".xz": models.CatCompressed, ".zst": models.CatCompressed, ".iso": models.CatCompressed,
	".cab": models.CatCompressed,

	".pdf": models.CatDocuments, ".doc": models.CatDocuments, ".docx": models.CatDocuments,
	".xls": models.CatDocuments, ".xlsx": models.CatDocuments, ".ppt": models.CatDocuments,
	".pptx": models.CatDocuments, ".txt": models.CatDocuments, ".rtf": models.CatDocuments,
	".csv": models.CatDocuments, ".epub": models.CatDocuments, ".md": models.CatDocuments,
	".odt": models.CatDocuments,

	".mp3": models.CatMusic, ".flac": models.CatMusic, ".wav": models.CatMusic,
	".aac": models.CatMusic, ".ogg": models.CatMusic, ".m4a": models.CatMusic,
	".wma": models.CatMusic, ".opus": models.CatMusic,

	".exe": models.CatPrograms, ".msi": models.CatPrograms, ".apk": models.CatPrograms,
	".appimage": models.CatPrograms, ".deb": models.CatPrograms, ".rpm": models.CatPrograms,
	".dmg": models.CatPrograms, ".pkg": models.CatPrograms, ".sh": models.CatPrograms,

	".mp4": models.CatVideo, ".mkv": models.CatVideo, ".avi": models.CatVideo,
	".webm": models.CatVideo, ".mov": models.CatVideo, ".flv": models.CatVideo,
	".wmv": models.CatVideo, ".m4v": models.CatVideo, ".m3u8": models.CatVideo,
	".ts": models.CatVideo,
}

var mimeExtMap = map[string]string{
	"application/zip":                                                              ".zip",
	"application/x-zip-compressed":                                                 ".zip",
	"application/x-rar-compressed":                                                 ".rar",
	"application/vnd.rar":                                                          ".rar",
	"application/x-7z-compressed":                                                  ".7z",
	"application/gzip":                                                             ".gz",
	"application/x-tar":                                                            ".tar",
	"application/pdf":                                                              ".pdf",
	"application/vnd.android.package-archive":                                      ".apk",
	"application/x-msdownload":                                                     ".exe",
	"application/octet-stream":                                                     ".bin",
	"video/mp4":                                                                    ".mp4",
	"video/x-matroska":                                                             ".mkv",
	"video/webm":                                                                   ".webm",
	"video/quicktime":                                                              ".mov",
	"video/x-msvideo":                                                              ".avi",
	"application/vnd.apple.mpegurl":                                                ".m3u8",
	"application/x-mpegurl":                                                        ".m3u8",
	"audio/mpeg":                                                                   ".mp3",
	"audio/flac":                                                                   ".flac",
	"audio/wav":                                                                    ".wav",
	"audio/aac":                                                                    ".aac",
	"audio/ogg":                                                                    ".ogg",
	"image/jpeg":                                                                   ".jpg",
	"image/png":                                                                    ".png",
	"image/webp":                                                                   ".webp",
	"image/gif":                                                                    ".gif",
	"text/plain":                                                                   ".txt",
	"text/html":                                                                    ".html",
	"application/json":                                                             ".json",
	"application/vnd.openxmlformats-officedocument.wordprocessingml.document":      ".docx",
	"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet":            ".xlsx",
	"application/vnd.openxmlformats-officedocument.presentationml.presentation":  ".pptx",
}

func ExtensionForMime(contentType string) string {
	mime := strings.ToLower(strings.TrimSpace(strings.Split(contentType, ";")[0]))
	return mimeExtMap[mime]
}

func ClassifyCategory(fileName, contentType string) models.DownloadCategory {
	ext := strings.ToLower(filepath.Ext(fileName))
	if cat, ok := extCategoryMap[ext]; ok {
		return cat
	}
	mime := strings.ToLower(strings.TrimSpace(strings.Split(contentType, ";")[0]))
	if strings.HasPrefix(mime, "video/") || mime == "application/vnd.apple.mpegurl" || mime == "application/x-mpegurl" {
		return models.CatVideo
	}
	if strings.HasPrefix(mime, "audio/") {
		return models.CatMusic
	}
	if mapped := ExtensionForMime(mime); mapped != "" {
		if cat, ok := extCategoryMap[mapped]; ok {
			return cat
		}
	}
	return models.CatOther
}

func FormatBytes(b int64) string {
	if b < 0 {
		return "--"
	}
	units := []string{"B", "KB", "MB", "GB", "TB"}
	val := float64(b)
	idx := 0
	for val >= 1024.0 && idx < len(units)-1 {
		val /= 1024.0
		idx++
	}
	if idx == 0 {
		return fmt.Sprintf("%d B", b)
	}
	if idx == 1 {
		return fmt.Sprintf("%.1f KB", val)
	}
	return fmt.Sprintf("%.2f %s", val, units[idx])
}

func FormatSpeed(bps float64) string {
	if bps < 1.0 {
		return "0 B/s"
	}
	return FormatBytes(int64(bps)) + "/s"
}

func ComputeFileChecksums(path string) (md5Hex, sha256Hex string, err error) {
	f, err := os.Open(path)
	if err != nil {
		return "", "", err
	}
	defer f.Close()

	hMD5 := md5.New()
	hSHA := sha256.New()
	if _, err := io.Copy(io.MultiWriter(hMD5, hSHA), f); err != nil {
		return "", "", err
	}
	return hex.EncodeToString(hMD5.Sum(nil)), hex.EncodeToString(hSHA.Sum(nil)), nil
}

func MoveFileRobust(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	tmpDst := dst + ".partmove"
	out, err := os.OpenFile(tmpDst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		in.Close()
		return err
	}
	_, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	in.Close()
	if copyErr != nil {
		_ = os.Remove(tmpDst)
		return copyErr
	}
	if closeErr != nil {
		_ = os.Remove(tmpDst)
		return closeErr
	}
	if err := os.Rename(tmpDst, dst); err != nil {
		_ = os.Remove(tmpDst)
		return err
	}
	_ = os.Remove(src)
	return nil
}

func WriteFileAtomic(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func OpenBrowserApp(targetURL string) {
	switch runtime.GOOS {
	case "darwin":
		_ = exec.Command("open", targetURL).Start()
	case "windows":
		_ = exec.Command("rundll32", "url.dll,FileProtocolHandler", targetURL).Start()
	default:
		// Try app-mode Chromium/Chrome/Edge for a native desktop window feel, else xdg-open
		for _, bin := range []string{"google-chrome", "chromium", "chromium-browser", "microsoft-edge", "brave-browser"} {
			if p, err := exec.LookPath(bin); err == nil {
				if err := exec.Command(p, "--app="+targetURL).Start(); err == nil {
					return
				}
			}
		}
		if p, err := exec.LookPath("xdg-open"); err == nil {
			_ = exec.Command(p, targetURL).Start()
		}
	}
}

func OpenFolder(path string) {
	dir := path
	if st, err := os.Stat(path); err == nil && !st.IsDir() {
		dir = filepath.Dir(path)
	}
	switch runtime.GOOS {
	case "darwin":
		_ = exec.Command("open", dir).Start()
	case "windows":
		_ = exec.Command("explorer", dir).Start()
	default:
		if p, err := exec.LookPath("xdg-open"); err == nil {
			_ = exec.Command(p, dir).Start()
		}
	}
}
