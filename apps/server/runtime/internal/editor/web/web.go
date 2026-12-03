// Package web 执行 WebFetch 的 HTTP 抓取, 在工作空间对应侧 (宿主机或沙箱容器) 运行以沿用该侧网络与代理.
package web

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	Timeout      = 30 * time.Second
	MaxBytes     = 10 << 20
	maxRedirects = 5
)

type Page struct {
	URL         string `json:"url"`
	Status      string `json:"status"`
	Code        int    `json:"code"`
	MediaType   string `json:"mediaType"`
	ContentType string `json:"contentType"`
	Redirected  bool   `json:"redirected"`
	Body        []byte `json:"body"`
}

var client = &http.Client{
	Transport: &http.Transport{Proxy: http.ProxyFromEnvironment, TLSHandshakeTimeout: 10 * time.Second,
		ResponseHeaderTimeout: 20 * time.Second, DisableKeepAlives: true},
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= maxRedirects {
			return fmt.Errorf("more than %d redirects", maxRedirects)
		}
		return checkURL(req.URL)
	},
}

func checkURL(u *url.URL) error {
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("only http and https URLs are supported: %s", u.Redacted())
	}
	if u.Hostname() == "" {
		return errors.New("the URL has no host name")
	}
	return nil
}

// Get 抓取 http/https 网址, 最多跟随 5 次跳转, 响应体上限 MaxBytes.
func Get(ctx context.Context, raw string) (*Page, error) {
	return GetWithDial(ctx, raw, nil)
}

// GetWithDial 使用自定义 DialContext 抓取网址 (供宿主机模式经默认网桥出网), dial 为 nil 时走环境代理与直连.
func GetWithDial(ctx context.Context, raw string, dial func(ctx context.Context, network, addr string) (net.Conn, error)) (*Page, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return nil, fmt.Errorf("invalid URL: %w", err)
	}
	if err := checkURL(u); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; ocellus-web-fetch/1.0)")
	req.Header.Set("Accept", "text/html,application/xhtml+xml,text/markdown;q=0.9,text/plain;q=0.9,*/*;q=0.5")
	httpClient := client
	if dial != nil {
		httpClient = &http.Client{
			Transport: &http.Transport{
				DialContext:           dial,
				TLSHandshakeTimeout:   10 * time.Second,
				ResponseHeaderTimeout: 20 * time.Second,
				DisableKeepAlives:     true,
			},
			CheckRedirect: client.CheckRedirect,
		}
	}
	res, err := httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}
	defer res.Body.Close()
	if res.ContentLength > MaxBytes {
		return nil, fmt.Errorf("the content is %s, over the %s limit; it was not downloaded", Size(res.ContentLength), Size(MaxBytes))
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, MaxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("reading the content failed: %w", err)
	}
	if len(body) > MaxBytes {
		return nil, fmt.Errorf("the content is over %s; the download was stopped", Size(MaxBytes))
	}
	ctype := res.Header.Get("Content-Type")
	mt, _, _ := mime.ParseMediaType(ctype)
	if mt == "" {
		mt, _, _ = mime.ParseMediaType(http.DetectContentType(body))
	}
	final := res.Request.URL.String()
	return &Page{URL: final, Status: res.Status, Code: res.StatusCode, MediaType: mt, ContentType: ctype, Redirected: final != u.String(), Body: body}, nil
}

func Size(n int64) string {
	if n >= 1<<20 {
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	}
	return fmt.Sprintf("%.1f KB", float64(n)/1024)
}
