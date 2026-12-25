package echox

import (
	"bufio"
	"encoding/json"
	"io"
	"mime"
	"net"
	"net/http"
	"strconv"
	"strings"

	"github.com/labstack/echo/v5"
)

const defaultBodyLogMaxBytes = 4 << 10

func bodyLogOptions(conf Config, key string) BodyLogOptions {
	options, exists := conf.BodyLoggingPaths[key]
	if !exists && conf.FallbackBodyLogging {
		options.Request = true
		options.Response = true
	}
	if _, blocked := conf.BlacklistRouteLogResponse[key]; blocked {
		options.Response = false
	}
	if options.MaxBytes <= 0 {
		options.MaxBytes = defaultBodyLogMaxBytes
	}
	return options
}

func captureRequestBody(req *http.Request, options BodyLogOptions) *bodyLogReader {
	if !options.Request || req.Body == nil || req.Body == http.NoBody ||
		req.ContentLength > int64(options.MaxBytes) || !canLogJSONBody(req.Header) {
		return nil
	}

	reader := &bodyLogReader{
		ReadCloser:    req.Body,
		contentLength: req.ContentLength,
		body:          bodyLogCapture{maxBytes: options.MaxBytes},
	}
	req.Body = reader
	return reader
}

func captureResponseBody(c *echo.Context, options BodyLogOptions) *bodyLogWriter {
	if !options.Response || c.Request().Method == http.MethodHead {
		return nil
	}
	response, err := echo.UnwrapResponse(c.Response())
	if err != nil || response.Committed {
		return nil
	}

	writer := &bodyLogWriter{
		ResponseWriter: response.ResponseWriter,
		response:       response,
		body:           bodyLogCapture{maxBytes: options.MaxBytes},
	}
	response.ResponseWriter = writer
	return writer
}

func canLogJSONBody(header http.Header) bool {
	if encoding := header.Get("Content-Encoding"); encoding != "" && !strings.EqualFold(encoding, "identity") {
		return false
	}
	mediaType, _, err := mime.ParseMediaType(header.Get(echo.HeaderContentType))
	return err == nil && (mediaType == echo.MIMEApplicationJSON || strings.HasSuffix(mediaType, "+json"))
}

type bodyLogCapture struct {
	data      []byte
	maxBytes  int
	discarded bool
}

func (c *bodyLogCapture) append(data []byte) {
	if c.discarded {
		return
	}
	if len(data) > c.maxBytes-len(c.data) {
		c.discard()
		return
	}
	c.data = append(c.data, data...)
}

func (c *bodyLogCapture) discard() {
	c.discarded = true
	c.data = nil
}

func (c *bodyLogCapture) json(sensitiveFields map[string]struct{}) any {
	if c.discarded || len(c.data) == 0 {
		return nil
	}
	var body any
	if err := json.Unmarshal(c.data, &body); err != nil {
		return nil
	}
	redactSensitiveFields(body, sensitiveFields)
	return body
}

func redactSensitiveFields(data any, sensitiveFields map[string]struct{}) {
	switch value := data.(type) {
	case map[string]any:
		for key, field := range value {
			if _, sensitive := sensitiveFields[strings.ToLower(key)]; sensitive {
				value[key] = "[REDACTED]"
				continue
			}
			redactSensitiveFields(field, sensitiveFields)
		}
	case []any:
		for _, field := range value {
			redactSensitiveFields(field, sensitiveFields)
		}
	}
}

type bodyLogReader struct {
	io.ReadCloser
	contentLength int64
	body          bodyLogCapture
	eof           bool
}

func (r *bodyLogReader) Read(p []byte) (int, error) {
	n, err := r.ReadCloser.Read(p)
	r.body.append(p[:n])
	if err == io.EOF {
		r.eof = true
	} else if err != nil {
		r.body.discard()
	}
	return n, err
}

func (r *bodyLogReader) json(sensitiveFields map[string]struct{}) any {
	if !r.eof && int64(len(r.body.data)) != r.contentLength {
		return nil
	}
	return r.body.json(sensitiveFields)
}

type bodyLogWriter struct {
	http.ResponseWriter
	response      *echo.Response
	contentLength int64
	body          bodyLogCapture
	started       bool
}

func (w *bodyLogWriter) prepareCapture() {
	if w.started {
		return
	}
	w.started = true

	header := w.Header()
	w.contentLength, _ = strconv.ParseInt(header.Get(echo.HeaderContentLength), 10, 64)
	if w.contentLength > int64(w.body.maxBytes) || !canLogJSONBody(header) {
		w.body.discard()
	}
}

func (w *bodyLogWriter) WriteHeader(statusCode int) {
	if statusCode >= http.StatusOK {
		w.prepareCapture()
	}
	w.ResponseWriter.WriteHeader(statusCode)
}

func (w *bodyLogWriter) Write(p []byte) (int, error) {
	w.prepareCapture()
	n, err := w.ResponseWriter.Write(p)
	if err != nil || n != len(p) {
		w.body.discard()
	} else {
		w.body.append(p)
	}
	return n, err
}

func (w *bodyLogWriter) Flush() {
	_ = w.FlushError()
}

func (w *bodyLogWriter) FlushError() error {
	return http.NewResponseController(w.ResponseWriter).Flush()
}

func (w *bodyLogWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	w.body.discard()
	return http.NewResponseController(w.ResponseWriter).Hijack()
}

func (w *bodyLogWriter) Push(target string, opts *http.PushOptions) error {
	if pusher, ok := w.ResponseWriter.(http.Pusher); ok {
		return pusher.Push(target, opts)
	}
	return http.ErrNotSupported
}

func (w *bodyLogWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func (w *bodyLogWriter) json(sensitiveFields map[string]struct{}) any {
	if w.contentLength > 0 && int64(len(w.body.data)) != w.contentLength {
		return nil
	}
	return w.body.json(sensitiveFields)
}

func (w *bodyLogWriter) restore() {
	if w.response.ResponseWriter == w {
		w.response.ResponseWriter = w.ResponseWriter
	}
}
