package probe

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"
	"turbodm/internal/engine"
	"turbodm/internal/httpclient"
	"turbodm/internal/models"
	"turbodm/internal/util"
)

func parseContentRangeTotal(cr string) int64 {
	idx := strings.LastIndexByte(cr, '/')
	if idx < 0 || idx+1 >= len(cr) {
		return -1
	}
	totStr := strings.TrimSpace(cr[idx+1:])
	if totStr == "" || totStr == "*" {
		return -1
	}
	v, err := strconv.ParseInt(totStr, 10, 64)
	if err != nil {
		return -1
	}
	return v
}

func parseFilenameFromDisposition(cd string) string {
	if cd == "" {
		return ""
	}
	lower := strings.ToLower(cd)
	if idx := strings.Index(lower, "filename*="); idx >= 0 {
		tail := cd[idx+10:]
		if semi := strings.IndexByte(tail, ';'); semi >= 0 {
			tail = tail[:semi]
		}
		tail = strings.TrimSpace(tail)
		if q1 := strings.IndexByte(tail, '\''); q1 >= 0 {
			if q2 := strings.IndexByte(tail[q1+1:], '\''); q2 >= 0 {
				tail = tail[q1+1+q2+1:]
			}
		}
		tail = strings.Trim(tail, `"'`)
		if dec, err := url.PathUnescape(tail); err == nil && dec != "" {
			return util.SanitizeFileName(dec)
		}
		if tail != "" {
			return util.SanitizeFileName(tail)
		}
	}
	if idx := strings.Index(lower, "filename="); idx >= 0 {
		tail := cd[idx+9:]
		if semi := strings.IndexByte(tail, ';'); semi >= 0 {
			tail = tail[:semi]
		}
		tail = strings.Trim(strings.TrimSpace(tail), `"'`)
		if dec, err := url.PathUnescape(tail); err == nil && dec != "" {
			return util.SanitizeFileName(dec)
		}
		if tail != "" {
			return util.SanitizeFileName(tail)
		}
	}
	return ""
}

func resolveFileName(cd, finalURL, contentType string) string {
	if name := parseFilenameFromDisposition(cd); name != "" {
		return name
	}
	if u, err := url.Parse(finalURL); err == nil {
		base := path.Base(u.Path)
		if base != "" && base != "/" && base != "." {
			if dec, err := url.PathUnescape(base); err == nil {
				base = dec
			}
			clean := util.SanitizeFileName(base)
			if clean != "" {
				if !strings.Contains(clean, ".") {
					if ext := util.ExtensionForMime(contentType); ext != "" {
						clean += ext
					}
				}
				return clean
			}
		}
	}
	ext := util.ExtensionForMime(contentType)
	if ext == "" {
		ext = ".bin"
	}
	return "download_" + time.Now().Format("20060102_150405") + ext
}

func populateFromResp(resp *http.Response, finalURL string, res *models.UrlProbeResult) {
	res.Success = true
	res.HttpStatusCode = resp.StatusCode
	res.FinalURL = finalURL
	res.ContentType = strings.TrimSpace(strings.Split(resp.Header.Get("Content-Type"), ";")[0])
	res.ETag = resp.Header.Get("ETag")
	res.LastModified = resp.Header.Get("Last-Modified")

	if resp.ContentLength >= 0 && res.TotalBytes < 0 && resp.StatusCode != http.StatusPartialContent {
		res.TotalBytes = resp.ContentLength
	}
	if crLen := parseContentRangeTotal(resp.Header.Get("Content-Range")); crLen > 0 {
		res.TotalBytes = crLen
	}
	if strings.Contains(strings.ToLower(resp.Header.Get("Accept-Ranges")), "bytes") || resp.StatusCode == http.StatusPartialContent {
		res.IsResumable = true
	}
	res.FileName = resolveFileName(resp.Header.Get("Content-Disposition"), finalURL, res.ContentType)
}

func isM3U8(targetURL, ct string) bool {
	if u, err := url.Parse(targetURL); err == nil {
		if strings.HasSuffix(strings.ToLower(u.Path), ".m3u8") {
			return true
		}
	}
	return strings.Contains(strings.ToLower(ct), "mpegurl")
}

func parseHlsMaster(ctx context.Context, client *http.Client, item *models.DownloadItem, s models.AppSettings, res *models.UrlProbeResult) {
	resp, _, err := httpclient.DoWithRedirects(ctx, client, http.MethodGet, res.FinalURL, item, s, nil)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return
	}
	bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if err != nil {
		return
	}
	base, _ := url.Parse(res.FinalURL)
	sc := bufio.NewScanner(strings.NewReader(string(bodyBytes)))
	var pendingInf string
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		if strings.HasPrefix(strings.ToUpper(line), "#EXT-X-STREAM-INF:") {
			pendingInf = line[18:]
			continue
		}
		if pendingInf != "" && !strings.HasPrefix(line, "#") {
			var v models.HlsVariantInfo
			lower := strings.ToLower(pendingInf)
			if bp := strings.Index(lower, "bandwidth="); bp >= 0 {
				tail := pendingInf[bp+10:]
				if c := strings.IndexByte(tail, ','); c >= 0 {
					tail = tail[:c]
				}
				v.Bandwidth, _ = strconv.ParseInt(strings.TrimSpace(tail), 10, 64)
			}
			if rp := strings.Index(lower, "resolution="); rp >= 0 {
				tail := pendingInf[rp+11:]
				if c := strings.IndexByte(tail, ','); c >= 0 {
					tail = tail[:c]
				}
				v.Resolution = strings.TrimSpace(tail)
			}
			if ref, err := url.Parse(line); err == nil && base != nil {
				v.URL = base.ResolveReference(ref).String()
			} else {
				v.URL = line
			}
			res.HlsVariants = append(res.HlsVariants, v)
			pendingInf = ""
		}
	}
}

func Probe(ctx context.Context, targetURL string, s models.AppSettings, tpl *models.DownloadItem) models.UrlProbeResult {
	res := models.UrlProbeResult{
		RequestedURL: targetURL,
		FinalURL:     targetURL,
		FileName:     "download.bin",
		TotalBytes:   -1,
	}
	if !util.IsHTTPURL(targetURL) {
		res.ErrorMessage = "Geçersiz HTTP/HTTPS bağlantısı."
		return res
	}
	if (tpl != nil && tpl.IsVideoPage) || engine.IsKnownVideoSiteURL(targetURL) {
		return engine.ProbeVideoPage(ctx, targetURL, s, tpl)
	}

	client := httpclient.NewHTTPClient(s, false)
	headResp, headFinal, err := httpclient.DoWithRedirects(ctx, client, http.MethodHead, targetURL, tpl, s, nil)
	if err == nil {
		headResp.Body.Close()
		res.HttpStatusCode = headResp.StatusCode
		if headResp.StatusCode >= 200 && headResp.StatusCode < 300 {
			populateFromResp(headResp, headFinal, &res)
			if !res.IsResumable && res.TotalBytes > 0 {
				rResp, rFinal, rErr := httpclient.DoWithRedirects(ctx, client, http.MethodGet, res.FinalURL, tpl, s, map[string]string{"Range": "bytes=0-0"})
				if rErr == nil {
					rResp.Body.Close() // immediately close body so non-range 200 responses do not download full payload
					if rResp.StatusCode == http.StatusPartialContent {
						populateFromResp(rResp, rFinal, &res)
						res.IsResumable = true
					}
				}
			}
		} else {
			err = fmt.Errorf("HTTP %d", headResp.StatusCode)
		}
	}

	if !res.Success {
		rResp, rFinal, rErr := httpclient.DoWithRedirects(ctx, client, http.MethodGet, res.FinalURL, tpl, s, map[string]string{"Range": "bytes=0-0"})
		if rErr != nil {
			res.ErrorMessage = rErr.Error()
			return res
		}
		rResp.Body.Close() // immediately close without streaming body
		res.HttpStatusCode = rResp.StatusCode
		if (rResp.StatusCode >= 200 && rResp.StatusCode < 300) || rResp.StatusCode == http.StatusPartialContent {
			populateFromResp(rResp, rFinal, &res)
			if rResp.StatusCode == http.StatusPartialContent {
				res.IsResumable = true
			}
		} else {
			if err != nil {
				res.ErrorMessage = err.Error()
			} else {
				res.ErrorMessage = fmt.Sprintf("HTTP %d", rResp.StatusCode)
			}
			return res
		}
	}

	if isM3U8(res.FinalURL, res.ContentType) {
		res.IsHlsPlaylist = true
		ext := strings.ToLower(path.Ext(res.FileName))
		if ext == "" || ext == ".m3u8" {
			stem := strings.TrimSuffix(res.FileName, path.Ext(res.FileName))
			if stem == "" {
				stem = "stream"
			}
			res.FileName = stem + ".ts"
		}
		parseHlsMaster(ctx, client, tpl, s, &res)
	}
	return res
}
