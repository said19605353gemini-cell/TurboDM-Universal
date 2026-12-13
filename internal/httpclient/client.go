package httpclient

import (
	"context"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
	"turbodm/internal/models"
	"turbodm/internal/util"
)

func NewHTTPClient(s models.AppSettings, followRedirects bool) *http.Client {
	timeout := s.ConnectTimeoutSeconds
	if timeout < 5 {
		timeout = 25
	}
	tr := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   time.Duration(timeout) * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		MaxIdleConns:          64,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   time.Duration(timeout) * time.Second,
		ResponseHeaderTimeout: time.Duration(timeout) * time.Second,
	}
	if strings.TrimSpace(s.ProxyURL) != "" {
		if pu, err := url.Parse(strings.TrimSpace(s.ProxyURL)); err == nil {
			tr.Proxy = http.ProxyURL(pu)
		}
	}
	client := &http.Client{Transport: tr}
	if !followRedirects {
		client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		}
	}
	return client
}

func ApplyItemHeaders(req *http.Request, item *models.DownloadItem, s models.AppSettings) {
	ua := s.CustomUserAgent
	if item != nil && strings.TrimSpace(item.UserAgent) != "" {
		ua = item.UserAgent
	}
	if ua == "" {
		ua = util.DefaultUserAgent
	}
	req.Header.Set("User-Agent", ua)
	req.Header.Set("Accept-Encoding", "identity")

	if item != nil {
		if item.Referer != "" {
			req.Header.Set("Referer", item.Referer)
		}
		if item.CookieHeader != "" {
			req.Header.Set("Cookie", item.CookieHeader)
		}
		for k, v := range item.CustomHeaders {
			if strings.EqualFold(k, "Accept-Encoding") || strings.EqualFold(k, "Range") {
				continue
			}
			req.Header.Set(k, v)
		}
	}
}

func DoWithRedirects(ctx context.Context, client *http.Client, method, targetURL string, item *models.DownloadItem, s models.AppSettings, extraHeaders map[string]string) (*http.Response, string, error) {
	cur := targetURL
	curMethod := method
	for hop := 0; hop < 10; hop++ {
		req, err := http.NewRequestWithContext(ctx, curMethod, cur, nil)
		if err != nil {
			return nil, cur, err
		}
		ApplyItemHeaders(req, item, s)
		for k, v := range extraHeaders {
			req.Header.Set(k, v)
		}
		resp, err := client.Do(req)
		if err != nil {
			return nil, cur, err
		}
		if resp.StatusCode == 301 || resp.StatusCode == 302 || resp.StatusCode == 303 || resp.StatusCode == 307 || resp.StatusCode == 308 {
			loc := strings.TrimSpace(resp.Header.Get("Location"))
			resp.Body.Close()
			if loc == "" {
				return resp, cur, nil
			}
			base, err1 := url.Parse(cur)
			ref, err2 := url.Parse(loc)
			if err1 == nil && err2 == nil {
				cur = base.ResolveReference(ref).String()
			} else {
				cur = loc
			}
			if resp.StatusCode == 303 {
				curMethod = http.MethodGet
			}
			continue
		}
		return resp, cur, nil
	}
	return nil, cur, http.ErrHandlerTimeout
}
