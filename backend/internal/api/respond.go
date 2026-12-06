// Package api exposes the download manager over REST + WebSocket and serves the
// embedded web frontend. Handlers only parse input, call the service layer and
// serialise the result; every error leaves through one uniform JSON shape.
package api

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"

	"magnetbox/internal/apperr"
	"magnetbox/internal/logging"
)

// errorBody is the only error shape clients ever see.
type errorBody struct {
	Error errorDetail `json:"error"`
}

type errorDetail struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	RequestID string `json:"requestId,omitempty"`
}

// writeJSON serialises v with the given status code.
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if v == nil {
		return
	}
	_ = json.NewEncoder(w).Encode(v)
}

// respondError maps any error to the uniform error body. Internal causes are logged
// with the request ID and never sent to the client.
func (s *Server) respondError(w http.ResponseWriter, r *http.Request, err error) {
	e := apperr.From(err)
	if e.Kind == apperr.KindInternal {
		s.log.Error("request failed", "requestId", logging.RequestID(r.Context()), "method", r.Method,
			"path", r.URL.Path, "code", e.Code, "err", e.Cause)
	} else {
		s.log.Debug("request rejected", "requestId", logging.RequestID(r.Context()), "code", e.Code, "err", e.Cause)
	}
	writeJSON(w, e.HTTPStatus(), errorBody{Error: errorDetail{
		Code: e.Code, Message: e.Message, RequestID: logging.RequestID(r.Context()),
	}})
}

// decodeJSON reads a size-limited JSON body into dst.
func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	ct := r.Header.Get("Content-Type")
	if mt, _, err := mime.ParseMediaType(ct); err != nil || mt != "application/json" {
		return apperr.BadRequest("invalid_content_type", "请求必须使用 application/json")
	}
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(dst); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			return apperr.BadRequest("body_too_large", "请求体过大")
		}
		return apperr.BadRequest("invalid_json", "请求体不是合法的 JSON")
	}
	return nil
}

// drainAndClose releases the remaining body so the connection can be reused.
func drainAndClose(r *http.Request) {
	_, _ = io.Copy(io.Discard, io.LimitReader(r.Body, 1<<20))
	_ = r.Body.Close()
}

type statusWriter struct {
	http.ResponseWriter
	status int
	bytes  int64
}

func (w *statusWriter) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	n, err := w.ResponseWriter.Write(b)
	w.bytes += int64(n)
	return n, err
}

// Flush lets streaming handlers flush through the wrapper.
func (w *statusWriter) Flush() {
	_ = http.NewResponseController(w.ResponseWriter).Flush()
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// Hijack lets the WebSocket upgrader take over the connection through the wrapper.
func (w *statusWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	h, ok := w.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, errors.New("response does not support hijacking")
	}
	w.status = http.StatusSwitchingProtocols
	return h.Hijack()
}
