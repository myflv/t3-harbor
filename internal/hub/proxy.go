package hub

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"time"
)

type ctxKey string

const ctxKeyEnv ctxKey = "t3harbor.env"

// EnvProxy forwards requests for <env>.<domain> to the t3code instance running
// on the environment's host, through the host's yamux tunnel.
//
// Each virtual host maps to one http.Transport connection pool keyed by the
// synthetic address "<env>:80"; the Transport's DialContext opens a fresh
// yamux stream and hands it back as a net.Conn. Standard net/http semantics
// (keep-alive, chunked bodies, 101 Switching Protocols for WebSockets) then
// work unchanged.
type EnvProxy struct {
	s         *Server
	transport *http.Transport
	rp        *httputil.ReverseProxy
}

func newEnvProxy(s *Server) *EnvProxy {
	p := &EnvProxy{s: s}
	p.transport = &http.Transport{
		Proxy:                 nil,
		DialContext:           p.dialContext,
		MaxIdleConns:          512,
		MaxIdleConnsPerHost:   32,
		IdleConnTimeout:       90 * time.Second,
		DisableCompression:    true, // pass Content-Encoding through untouched
		ExpectContinueTimeout: 2 * time.Second,
		ResponseHeaderTimeout: 120 * time.Second,
		ForceAttemptHTTP2:     false,
	}
	p.rp = &httputil.ReverseProxy{
		Director:       p.director,
		Transport:      p.transport,
		FlushInterval:  -1, // stream responses (AI tokens, SSE) immediately
		ModifyResponse: p.modifyResponse,
		ErrorHandler:   p.handleProxyError,
	}
	return p
}

func (p *EnvProxy) dialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	env, err := p.s.store.GetEnvByName(strings.ToLower(host))
	if err != nil {
		return nil, fmt.Errorf("proxy: unknown environment %q", host)
	}
	return p.s.tunnels.OpenDataStream(ctx, env.HostID, env.Name)
}

func (p *EnvProxy) director(req *http.Request) {
	envName, _ := req.Context().Value(ctxKeyEnv).(string)
	origHost := req.Host
	if origHost == "" {
		origHost = req.URL.Host
	}
	// Never let clients spoof forwarding metadata we set ourselves. Setting the
	// header to nil tells httputil.ReverseProxy to omit X-Forwarded-For instead
	// of appending the peer address after Director returns.
	req.Header.Del("X-Forwarded-For")
	req.Header["X-Forwarded-For"] = nil
	req.Header.Set("X-Forwarded-Host", origHost)
	if req.TLS != nil {
		req.Header.Set("X-Forwarded-Proto", "https")
	} else {
		req.Header.Set("X-Forwarded-Proto", "http")
	}
	req.URL.Scheme = "http"
	req.URL.Host = envName + ":80" // synthetic; resolved by dialContext
	req.Host = origHost
}

func (p *EnvProxy) modifyResponse(resp *http.Response) error {
	// Rewrite absolute redirects that point at the agent-local address.
	if loc := resp.Header.Get("Location"); loc != "" {
		if u, err := url.Parse(loc); err == nil && u.IsAbs() {
			h := strings.ToLower(u.Hostname())
			if h == "127.0.0.1" || h == "localhost" || h == "::1" {
				u.Scheme = "https"
				if resp.Request.TLS == nil && resp.Request.Header.Get("X-Forwarded-Proto") == "http" {
					u.Scheme = "http"
				}
				u.Host = resp.Request.Host
				resp.Header.Set("Location", u.String())
			}
		}
	}
	return nil
}

func (p *EnvProxy) handleProxyError(w http.ResponseWriter, r *http.Request, err error) {
	envName, _ := r.Context().Value(ctxKeyEnv).(string)
	if r.Context().Err() != nil {
		return // client went away
	}
	p.s.logf("proxy error env=%s: %v", envName, err)
	status := http.StatusBadGateway
	title := "环境暂时无法访问"
	message := "主机上的 t3code 没有响应。请确认环境正在运行；主机重新连接后会自动恢复。"
	if errors.Is(err, ErrHostOffline) {
		status = http.StatusServiceUnavailable
		title = "主机当前离线"
		message = "这台主机还没有连接到 Hub。主机端会自动重连，连接恢复后刷新页面即可。"
	}
	writeProxyErrorPage(w, r, status, title, message)
}

func (p *EnvProxy) handleProxyErrorPage(w http.ResponseWriter, r *http.Request, status int, title, message string) {
	writeProxyErrorPage(w, r, status, title, message)
}

// ServeEnv proxies a request for envName (called by the host router).
func (p *EnvProxy) ServeEnv(w http.ResponseWriter, r *http.Request, envName string) {
	env, err := p.s.store.GetEnvByName(envName)
	if err != nil {
		writeProxyErrorPage(w, r, http.StatusNotFound, "环境不存在",
			fmt.Sprintf("没有名为 %s 的环境。请检查子域名，或联系管理员在控制台确认。", html.EscapeString(envName)))
		return
	}
	if !p.s.tunnels.Online(env.HostID) {
		writeProxyErrorPage(w, r, http.StatusServiceUnavailable, "主机当前离线",
			"这台主机还没有连接到 Hub。主机端会自动重连，连接恢复后刷新页面即可。")
		return
	}
	ctx := context.WithValue(r.Context(), ctxKeyEnv, env.Name)
	p.rp.ServeHTTP(w, r.WithContext(ctx))
}

// writeProxyErrorPage renders a small standalone page for browsers and JSON
// for programmatic clients.
func writeProxyErrorPage(w http.ResponseWriter, r *http.Request, status int, title, message string) {
	accept := r.Header.Get("Accept")
	if !strings.Contains(accept, "text/html") {
		writeError(w, status, title+"："+message)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	refresh := ""
	if status == http.StatusServiceUnavailable || status == http.StatusBadGateway {
		w.Header().Set("Retry-After", "5")
		refresh = `<meta http-equiv="refresh" content="5">`
	}
	w.WriteHeader(status)
	fmt.Fprintf(w, `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">%s<title>%s · T3 Harbor</title>
<style>html,body{height:100%%;margin:0}body{display:flex;align-items:center;justify-content:center;background:#f6f8fa;color:#1a1f36;font:15px/1.6 -apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,"PingFang SC","Microsoft YaHei",sans-serif}
.box{max-width:440px;padding:36px 40px;background:#fff;border:1px solid #e3e8ee;border-radius:12px;box-shadow:0 1px 2px rgba(16,24,40,.04),0 8px 24px rgba(16,24,40,.06);text-align:center}
.mark{width:40px;height:40px;margin:0 auto 16px;border-radius:10px;background:#635bff;color:#fff;display:flex;align-items:center;justify-content:center;font-weight:700;font-size:15px;letter-spacing:.5px}
h1{margin:0 0 8px;font-size:19px;font-weight:600}p{margin:0;color:#596171}h1+p{margin-top:4px}small{display:block;margin-top:18px;color:#8792a2;font-size:12px}</style></head>
<body><div class="box"><div class="mark">T3</div><h1>%s</h1><p>%s</p><small>T3 Harbor · 页面会自动重试</small></div></body></html>`,
		refresh, html.EscapeString(title), html.EscapeString(title), html.EscapeString(message))
}
