package api

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"magnetbox/internal/apperr"
	"magnetbox/internal/logging"
	"magnetbox/internal/netx"
)

const (
	// defaultProbeTarget is a tiny 204 endpoint that is reachable world-wide
	// through the proxy and does not depend on application-specific content.
	defaultProbeTarget = "https://www.gstatic.com/generate_204"
	probeTimeout       = 12 * time.Second
	probeDialTimeout   = 5 * time.Second
)

type proxyTestRequest struct {
	ProxyURL string `json:"proxyUrl"`
	Target   string `json:"target"`
}

// proxyTestResult is returned for every completed probe, including failures, so
// the UI can show a precise stage instead of a generic "unreachable" message.
type proxyTestResult struct {
	OK        bool      `json:"ok"`
	Stage     string    `json:"stage"`
	Code      string    `json:"code"`
	Message   string    `json:"message"`
	LatencyMs int64     `json:"latencyMs"`
	Proxy     string    `json:"proxy"`
	Target    string    `json:"target"`
	CheckedAt time.Time `json:"checkedAt"`
}

// proxyProbeError carries the stage and machine-readable code of a failure.
type proxyProbeError struct {
	stage string
	code  string
	msg   string
	err   error
}

func (e *proxyProbeError) Error() string {
	if e.err != nil {
		return e.msg + ": " + e.err.Error()
	}
	return e.msg
}

// handleProxyTest validates the proxy end-to-end: TCP reachability, protocol
// negotiation (SOCKS5 auth or HTTP CONNECT), then an actual HTTPS request
// through the tunnel. It never changes or enables the saved proxy setting.
func (s *Server) handleProxyTest(w http.ResponseWriter, r *http.Request) {
	defer drainAndClose(r)
	var req proxyTestRequest
	if err := decodeJSON(w, r, &req); err != nil {
		s.respondError(w, r, err)
		return
	}
	pu, err := netx.NormalizeProxyURL(req.ProxyURL)
	if err != nil {
		s.respondError(w, r, apperr.BadRequest("invalid_proxy", err.Error()))
		return
	}

	select {
	case s.proxyTestSem <- struct{}{}:
		defer func() { <-s.proxyTestSem }()
	default:
		s.respondError(w, r, apperr.RateLimited("proxy_test_busy", "已有代理测试正在进行，请稍后再试"))
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), probeTimeout)
	defer cancel()
	result := probeProxy(ctx, pu, req.Target)
	s.log.Info("proxy connectivity test",
		"requestId", logging.RequestID(r.Context()),
		"proxy", pu.Redacted(),
		"target", result.Target,
		"ok", result.OK,
		"stage", result.Stage,
		"code", result.Code,
		"latencyMs", result.LatencyMs,
	)
	writeJSON(w, http.StatusOK, result)
}

func probeProxy(ctx context.Context, pu *url.URL, targetRaw string) proxyTestResult {
	started := time.Now()
	res := proxyTestResult{Proxy: pu.Redacted()}
	finish := func(ok bool, stage, code, message string) proxyTestResult {
		res.OK = ok
		res.Stage = stage
		res.Code = code
		res.Message = message
		res.LatencyMs = time.Since(started).Milliseconds()
		res.CheckedAt = time.Now().UTC()
		return res
	}

	target, err := parseProbeTarget(targetRaw)
	if err != nil {
		return finish(false, "target", "invalid_target", err.Error())
	}
	res.Target = target.Redacted()
	authority := target.Host
	if target.Port() == "" {
		port := "80"
		if strings.EqualFold(target.Scheme, "https") {
			port = "443"
		}
		authority = net.JoinHostPort(target.Hostname(), port)
	}

	dialer := &net.Dialer{Timeout: probeDialTimeout}
	conn, err := dialer.DialContext(ctx, "tcp", pu.Host)
	if err != nil {
		code, message := classifyProbeError(err)
		return finish(false, "tcp", code, "无法连接代理端口 "+pu.Host+"："+message)
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(probeTimeout))

	switch strings.ToLower(pu.Scheme) {
	case "http", "https":
		if strings.EqualFold(pu.Scheme, "https") {
			tlsConn := tls.Client(conn, &tls.Config{ServerName: pu.Hostname(), MinVersion: tls.VersionTLS12})
			if err := tlsConn.HandshakeContext(ctx); err != nil {
				return finish(false, "tls", "proxy_tls_failed", "与代理建立 TLS 连接失败："+err.Error())
			}
			conn = tlsConn
		}
		if err := httpProxyConnect(conn, authority, pu); err != nil {
			stage, code, message := probeParts(err)
			return finish(false, stage, code, message)
		}
	case "socks5", "socks5h":
		if err := socks5Connect(conn, authority, pu); err != nil {
			stage, code, message := probeParts(err)
			return finish(false, stage, code, message)
		}
	default:
		return finish(false, "proxy", "unsupported_scheme", "不支持的代理协议 "+pu.Scheme)
	}

	if strings.EqualFold(target.Scheme, "https") {
		tlsConn := tls.Client(conn, &tls.Config{ServerName: target.Hostname(), MinVersion: tls.VersionTLS12})
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			code, message := classifyProbeError(err)
			return finish(false, "egress", code, "代理已连通，但访问目标地址的 TLS 握手失败："+message)
		}
		conn = tlsConn
	}

	path := target.RequestURI()
	if path == "" {
		path = "/"
	}
	request := fmt.Sprintf("GET %s HTTP/1.1\r\nHost: %s\r\nUser-Agent: MagnetBox-ProxyTest/1.0\r\nAccept: */*\r\nConnection: close\r\n\r\n", path, authority)
	if _, err := io.WriteString(conn, request); err != nil {
		code, message := classifyProbeError(err)
		return finish(false, "egress", code, "通过代理发送请求失败："+message)
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: http.MethodGet})
	if err != nil {
		code, message := classifyProbeError(err)
		return finish(false, "egress", code, "通过代理读取目标响应失败："+message)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.CopyN(io.Discard, resp.Body, 4<<10)

	if resp.StatusCode >= 200 && resp.StatusCode < 400 {
		return finish(true, "egress", "ok", "代理可用：已成功通过代理访问 "+res.Target)
	}
	return finish(false, "egress", "http_status", fmt.Sprintf("代理已连通，但目标返回 HTTP %d", resp.StatusCode))
}

func probeParts(err error) (string, string, string) {
	var pe *proxyProbeError
	if errors.As(err, &pe) {
		return pe.stage, pe.code, pe.Error()
	}
	code, message := classifyProbeError(err)
	return "proxy", code, message
}

func parseProbeTarget(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		raw = defaultProbeTarget
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, errors.New("测试目标地址无效")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, errors.New("测试目标仅支持 http:// 或 https://")
	}
	if u.Hostname() == "" {
		return nil, errors.New("测试目标缺少主机名")
	}
	if u.User != nil {
		return nil, errors.New("测试目标不能包含用户名或密码")
	}
	if u.Port() == "" {
		port := "80"
		if u.Scheme == "https" {
			port = "443"
		}
		u.Host = net.JoinHostPort(u.Hostname(), port)
	}
	if u.Path == "" {
		u.Path = "/"
	}
	return u, nil
}

// httpProxyConnect opens a CONNECT tunnel through an HTTP(S) proxy.
func httpProxyConnect(conn net.Conn, authority string, pu *url.URL) error {
	var b strings.Builder
	fmt.Fprintf(&b, "CONNECT %s HTTP/1.1\r\nHost: %s\r\nProxy-Connection: keep-alive\r\n", authority, authority)
	if pu.User != nil {
		password, _ := pu.User.Password()
		token := base64.StdEncoding.EncodeToString([]byte(pu.User.Username() + ":" + password))
		fmt.Fprintf(&b, "Proxy-Authorization: Basic %s\r\n", token)
	}
	b.WriteString("\r\n")
	if _, err := io.WriteString(conn, b.String()); err != nil {
		return &proxyProbeError{stage: "proxy", code: "write_failed", msg: "向代理发送握手请求失败", err: err}
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: http.MethodConnect})
	if err != nil {
		return &proxyProbeError{stage: "proxy", code: "bad_handshake", msg: "代理返回了无法解析的握手响应", err: err}
	}
	defer func() { _ = resp.Body.Close() }()
	switch {
	case resp.StatusCode == http.StatusProxyAuthRequired:
		return &proxyProbeError{stage: "auth", code: "auth_required", msg: "代理要求认证，请检查代理地址中的用户名与密码"}
	case resp.StatusCode < 200 || resp.StatusCode >= 300:
		return &proxyProbeError{stage: "connect", code: "connect_rejected", msg: fmt.Sprintf("代理拒绝建立 CONNECT 隧道（HTTP %d）", resp.StatusCode)}
	}
	return nil
}

// socks5Connect performs the SOCKS5 method negotiation, optional username /
// password authentication, and CONNECT handshake.
func socks5Connect(conn net.Conn, authority string, pu *url.URL) error {
	host, portText, err := net.SplitHostPort(authority)
	if err != nil {
		return &proxyProbeError{stage: "target", code: "invalid_target", msg: "测试目标地址无效", err: err}
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 {
		return &proxyProbeError{stage: "target", code: "invalid_target", msg: "测试目标端口无效"}
	}

	methods := []byte{0x00} // no authentication
	if pu.User != nil {
		methods = append(methods, 0x02) // username / password
	}
	greeting := append([]byte{0x05, byte(len(methods))}, methods...)
	if _, err := conn.Write(greeting); err != nil {
		return &proxyProbeError{stage: "proxy", code: "write_failed", msg: "向 SOCKS5 代理发送握手请求失败", err: err}
	}
	var choice [2]byte
	if _, err := io.ReadFull(conn, choice[:]); err != nil {
		return &proxyProbeError{stage: "proxy", code: "closed", msg: "SOCKS5 代理提前关闭了连接", err: err}
	}
	if choice[0] != 0x05 {
		return &proxyProbeError{stage: "proxy", code: "not_socks5", msg: "目标端口不是 SOCKS5 服务"}
	}
	switch choice[1] {
	case 0x00:
		// No authentication required.
	case 0x02:
		if pu.User == nil {
			return &proxyProbeError{stage: "auth", code: "auth_required", msg: "SOCKS5 代理要求认证，请在代理地址中填写用户名与密码"}
		}
		user := pu.User.Username()
		password, _ := pu.User.Password()
		if len(user) > 255 || len(password) > 255 {
			return &proxyProbeError{stage: "auth", code: "invalid_credentials", msg: "SOCKS5 用户名或密码过长"}
		}
		auth := []byte{0x01, byte(len(user))}
		auth = append(auth, user...)
		auth = append(auth, byte(len(password)))
		auth = append(auth, password...)
		if _, err := conn.Write(auth); err != nil {
			return &proxyProbeError{stage: "auth", code: "write_failed", msg: "向 SOCKS5 代理发送认证信息失败", err: err}
		}
		var status [2]byte
		if _, err := io.ReadFull(conn, status[:]); err != nil {
			return &proxyProbeError{stage: "auth", code: "closed", msg: "SOCKS5 认证期间连接被关闭", err: err}
		}
		if status[1] != 0x00 {
			return &proxyProbeError{stage: "auth", code: "auth_failed", msg: "SOCKS5 用户名或密码错误"}
		}
	case 0xFF:
		return &proxyProbeError{stage: "auth", code: "auth_unsupported", msg: "SOCKS5 代理不接受当前可用的认证方式"}
	default:
		return &proxyProbeError{stage: "proxy", code: "bad_method", msg: fmt.Sprintf("SOCKS5 代理选择了未知认证方式 0x%02x", choice[1])}
	}

	request := []byte{0x05, 0x01, 0x00}
	if ip := net.ParseIP(host); ip != nil {
		if v4 := ip.To4(); v4 != nil {
			request = append(request, 0x01)
			request = append(request, v4...)
		} else {
			request = append(request, 0x04)
			request = append(request, ip.To16()...)
		}
	} else {
		if len(host) > 255 {
			return &proxyProbeError{stage: "target", code: "invalid_target", msg: "测试目标主机名过长"}
		}
		request = append(request, 0x03, byte(len(host)))
		request = append(request, host...)
	}
	var portBytes [2]byte
	binary.BigEndian.PutUint16(portBytes[:], uint16(port))
	request = append(request, portBytes[:]...)
	if _, err := conn.Write(request); err != nil {
		return &proxyProbeError{stage: "proxy", code: "write_failed", msg: "向 SOCKS5 代理发送 CONNECT 请求失败", err: err}
	}

	var head [4]byte
	if _, err := io.ReadFull(conn, head[:]); err != nil {
		return &proxyProbeError{stage: "proxy", code: "closed", msg: "SOCKS5 CONNECT 期间连接被关闭", err: err}
	}
	if head[0] != 0x05 {
		return &proxyProbeError{stage: "proxy", code: "bad_reply", msg: "SOCKS5 代理返回了无效的响应版本"}
	}
	if head[1] != 0x00 {
		code, message := socksReply(head[1])
		return &proxyProbeError{stage: "connect", code: code, msg: message}
	}

	var addrLen int
	switch head[3] {
	case 0x01:
		addrLen = 4
	case 0x04:
		addrLen = 16
	case 0x03:
		var l [1]byte
		if _, err := io.ReadFull(conn, l[:]); err != nil {
			return &proxyProbeError{stage: "proxy", code: "closed", msg: "SOCKS5 响应被截断", err: err}
		}
		addrLen = int(l[0])
	default:
		return &proxyProbeError{stage: "proxy", code: "bad_reply", msg: "SOCKS5 代理返回了未知地址类型"}
	}
	if _, err := io.CopyN(io.Discard, conn, int64(addrLen+2)); err != nil {
		return &proxyProbeError{stage: "proxy", code: "closed", msg: "SOCKS5 响应被截断", err: err}
	}
	return nil
}

func socksReply(code byte) (string, string) {
	switch code {
	case 0x01:
		return "general_failure", "SOCKS5 代理报告一般性失败"
	case 0x02:
		return "not_allowed", "SOCKS5 代理不允许该连接"
	case 0x03:
		return "network_unreachable", "SOCKS5 代理报告网络不可达"
	case 0x04:
		return "host_unreachable", "SOCKS5 代理报告目标主机不可达"
	case 0x05:
		return "connection_refused", "SOCKS5 代理报告目标端口拒绝连接"
	case 0x06:
		return "ttl_expired", "SOCKS5 代理报告 TTL 超时"
	case 0x07:
		return "command_unsupported", "SOCKS5 代理不支持 CONNECT 命令"
	case 0x08:
		return "address_unsupported", "SOCKS5 代理不支持该地址类型"
	default:
		return "connect_rejected", fmt.Sprintf("SOCKS5 代理拒绝了连接（代码 0x%02x）", code)
	}
}

// classifyProbeError turns network errors into stable machine-readable codes.
func classifyProbeError(err error) (string, string) {
	if err == nil {
		return "ok", ""
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return "dns", "无法解析主机名：" + dnsErr.Name
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return "timeout", "连接超时"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout", "连接超时"
	}
	text := strings.ToLower(err.Error())
	switch {
	case strings.Contains(text, "refused"):
		return "refused", "目标端口拒绝连接"
	case strings.Contains(text, "unreachable"), strings.Contains(text, "no route to host"):
		return "unreachable", "网络不可达"
	case strings.Contains(text, "certificate"), strings.Contains(text, "x509"):
		return "certificate", "TLS 证书校验失败"
	case strings.Contains(text, "eof"), strings.Contains(text, "reset by peer"):
		return "closed", "连接被对端关闭"
	}
	return "network_error", err.Error()
}
