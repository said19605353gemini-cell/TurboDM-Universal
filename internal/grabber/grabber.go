package grabber

import (
	"context"
	"html"
	"io"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"
	"turbodm/internal/httpclient"
	"turbodm/internal/models"
	"turbodm/internal/util"
)

type FilterPreset int

const (
	PresetAll FilterPreset = iota
	PresetVideo
	PresetAudio
	PresetImages
	PresetArchives
	PresetDocuments
	PresetPrograms
)

var (
	attrRe     = regexp.MustCompile(`(?is)<\s*([a-z0-9-]+)[^>]*?\s(?:href|src|data-src|poster)\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>]+))`)
	srcsetRe   = regexp.MustCompile(`(?is)\ssrcset\s*=\s*(?:"([^"]*)"|'([^']*)')`)
	rawMediaRe = regexp.MustCompile(`(?i)https?://[^\s"'<>\\)\]]+\.(?:mp4|m3u8|mp3|mkv|webm|zip|pdf)(?:\?[^\s"'<>\\)\]]*)?`)
)

func ExtractURLsFromHTML(rawHTML, baseURL string) [][2]string {
	var out [][2]string
	seen := make(map[string]struct{})
	base, _ := url.Parse(baseURL)

	add := func(raw, tag string) {
		raw = strings.TrimSpace(html.UnescapeString(raw))
		if raw == "" || strings.HasPrefix(raw, "#") {
			return
		}
		lower := strings.ToLower(raw)
		if strings.HasPrefix(lower, "javascript:") || strings.HasPrefix(lower, "mailto:") || strings.HasPrefix(lower, "data:") {
			return
		}
		ref, err := url.Parse(raw)
		if err != nil {
			return
		}
		if base != nil {
			ref = base.ResolveReference(ref)
		}
		ref.Fragment = ""
		resolved := ref.String()
		if !util.IsHTTPURL(resolved) {
			return
		}
		key := strings.ToLower(resolved)
		if _, ok := seen[key]; !ok {
			seen[key] = struct{}{}
			out = append(out, [2]string{resolved, strings.ToLower(tag)})
		}
	}

	for _, m := range attrRe.FindAllStringSubmatch(rawHTML, -1) {
		val := m[2]
		if val == "" {
			val = m[3]
		}
		if val == "" {
			val = m[4]
		}
		add(val, m[1])
	}

	for _, m := range srcsetRe.FindAllStringSubmatch(rawHTML, -1) {
		block := m[1]
		if block == "" {
			block = m[2]
		}
		for _, entry := range strings.Split(block, ",") {
			toks := strings.Fields(strings.TrimSpace(entry))
			if len(toks) > 0 {
				add(toks[0], "img")
			}
		}
	}

	for _, u := range rawMediaRe.FindAllString(rawHTML, -1) {
		add(u, "media")
	}
	return out
}

var presetExts = map[FilterPreset]map[string]bool{
	PresetVideo:     {".mp4": true, ".mkv": true, ".webm": true, ".avi": true, ".mov": true, ".flv": true, ".wmv": true, ".m3u8": true, ".ts": true},
	PresetAudio:     {".mp3": true, ".flac": true, ".wav": true, ".aac": true, ".ogg": true, ".m4a": true, ".opus": true},
	PresetImages:    {".jpg": true, ".jpeg": true, ".png": true, ".webp": true, ".gif": true, ".bmp": true, ".svg": true},
	PresetArchives:  {".zip": true, ".rar": true, ".7z": true, ".tar": true, ".gz": true, ".xz": true, ".iso": true},
	PresetDocuments: {".pdf": true, ".doc": true, ".docx": true, ".xls": true, ".xlsx": true, ".ppt": true, ".pptx": true, ".txt": true, ".epub": true, ".csv": true},
	PresetPrograms:  {".exe": true, ".msi": true, ".apk": true, ".appimage": true, ".deb": true, ".rpm": true, ".dmg": true, ".pkg": true},
}

func matchesPreset(ext, tag string, preset FilterPreset) bool {
	if preset == PresetAll {
		return true
	}
	if preset == PresetVideo && ext == "" && (tag == "video" || tag == "source" || tag == "media") {
		return true
	}
	if preset == PresetAudio && ext == "" && tag == "audio" {
		return true
	}
	m, ok := presetExts[preset]
	return ok && ext != "" && m[ext]
}

func FilterLinks(rawURLs []string, preset FilterPreset) []models.GrabbedLinkItem {
	seen := make(map[string]struct{})
	var out []models.GrabbedLinkItem
	for _, raw := range rawURLs {
		addCandidate(raw, "browser", preset, seen, &out)
	}
	return out
}

func addCandidate(rawURL, tag string, preset FilterPreset, seen map[string]struct{}, out *[]models.GrabbedLinkItem) {
	lower := strings.ToLower(rawURL)
	if _, ok := seen[lower]; ok {
		return
	}
	u, err := url.Parse(rawURL)
	if err != nil || !util.IsHTTPURL(rawURL) {
		return
	}
	seg := path.Base(u.Path)
	if seg == "/" || seg == "." {
		seg = ""
	} else if dec, err := url.PathUnescape(seg); err == nil {
		seg = dec
	}
	ext := strings.ToLower(path.Ext(seg))
	if !matchesPreset(ext, tag, preset) {
		return
	}
	seen[lower] = struct{}{}
	name := "index.html"
	if seg != "" {
		name = util.SanitizeFileName(seg)
	}
	*out = append(*out, models.GrabbedLinkItem{
		URL:        rawURL,
		FileName:   name,
		Extension:  ext,
		Category:   util.ClassifyCategory(name, ""),
		SourceTag:  tag,
		SizeBytes:  -1,
		IsSelected: ext != "" || tag == "video" || tag == "audio" || tag == "source" || tag == "media",
	})
}

func looksLikeHTML(rawURL string) bool {
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	ext := strings.ToLower(path.Ext(u.Path))
	return ext == "" || ext == ".html" || ext == ".htm" || ext == ".php" || ext == ".asp" || ext == ".aspx"
}

func Grab(ctx context.Context, startURL string, s models.AppSettings, preset FilterPreset, maxDepth int, sameDomainOnly bool) []models.GrabbedLinkItem {
	rootU, err := url.Parse(startURL)
	if err != nil || !util.IsHTTPURL(startURL) {
		return nil
	}
	if maxDepth < 0 {
		maxDepth = 0
	} else if maxDepth > 2 {
		maxDepth = 2
	}

	type qNode struct {
		u     string
		depth int
	}
	queue := []qNode{{startURL, 0}}
	visited := make(map[string]bool)
	seen := make(map[string]struct{})
	var discovered []models.GrabbedLinkItem

	client := httpclient.NewHTTPClient(s, true)
	for len(queue) > 0 && ctx.Err() == nil && len(visited) < 25 {
		cur := queue[0]
		queue = queue[1:]
		key := strings.ToLower(cur.u)
		if visited[key] {
			continue
		}
		visited[key] = true

		req, err := http.NewRequestWithContext(ctx, http.MethodGet, cur.u, nil)
		if err != nil {
			continue
		}
		httpclient.ApplyItemHeaders(req, nil, s)
		resp, err := client.Do(req)
		if err != nil {
			continue
		}
		ct := strings.ToLower(resp.Header.Get("Content-Type"))
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			resp.Body.Close()
			continue
		}
		if !strings.Contains(ct, "html") && !strings.Contains(ct, "xml") && !strings.Contains(ct, "text") {
			resp.Body.Close()
			addCandidate(cur.u, "direct", preset, seen, &discovered)
			continue
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 8*1024*1024))
		finalURL := resp.Request.URL.String()
		resp.Body.Close()

		for _, pair := range ExtractURLsFromHTML(string(body), finalURL) {
			tu, err := url.Parse(pair[0])
			if err != nil {
				continue
			}
			if sameDomainOnly && !strings.EqualFold(tu.Hostname(), rootU.Hostname()) {
				continue
			}
			addCandidate(pair[0], pair[1], preset, seen, &discovered)
			if cur.depth < maxDepth && pair[1] == "a" && looksLikeHTML(pair[0]) && strings.EqualFold(tu.Hostname(), rootU.Hostname()) {
				queue = append(queue, qNode{pair[0], cur.depth + 1})
			}
		}
	}
	return discovered
}
